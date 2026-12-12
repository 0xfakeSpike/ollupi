package prompt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

var localWindow = NewWindow("local", llm.Limits{Context: 65_536, Output: 16_384})

// Apply real coverage boundaries, then ask the normal request builder whether
// another chunk is needed. The fake summarizer can only retain what it sees.
func compactUntilReady(t *testing.T, in Context, summarize func(Request) string) Request {
	t.Helper()
	maxChunks := len(in.Items)
	for i := 0; i <= maxChunks; i++ {
		r, err := localWindow.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if !r.NeedsCompaction {
			if i == 0 || r.Stats.CalibratedTokens > r.Stats.BudgetTokens {
				t.Fatalf("no usable checkpoint: %d compactions, stats %+v", i, r.Stats)
			}
			return r
		}
		c, err := localWindow.Compaction(in)
		if err != nil {
			t.Fatal(err)
		}
		if c.Stats.CalibratedTokens > 19_660 || c.Stats.EstimatedTokens > 19_660 {
			t.Fatalf("summary too large: %+v", c.Stats)
		}
		_, prior := historyStart(in.Items)
		if prior >= 0 && c.ThroughSeq == in.Items[prior].ThroughSeq {
			t.Fatal("checkpoint did not advance")
		}
		last := in.Items[len(in.Items)-1]
		in.Items = append(in.Items, conversation.Item{Kind: conversation.ItemCompaction, Seq: last.Seq + 1, Turn: last.Turn, ThroughSeq: c.ThroughSeq, Text: summarize(c)})
	}
	t.Fatal("no normal request")
	return Request{}
}

func TestCheckpointsCoverOnlyHistoryReadByTheSummarizer(t *testing.T) {
	var in Context
	var facts []string
	for i := range 19 {
		turn := fmt.Sprintf("turn-%d", i)
		fact := fmt.Sprintf("fact-%02d!", i)
		facts = append(facts, fact)
		in.Items = append(in.Items,
			conversation.Item{Seq: int64(2*i + 1), Turn: turn, Kind: conversation.ItemUserMessage, Text: "proceed"},
			conversation.Item{Seq: int64(2*i + 2), Turn: turn, Kind: conversation.ItemAgentMessage, Response: turn, Text: fact + strings.Repeat("乙", 3500)})
	}
	checkpoints := 0
	remember := func(r Request) string {
		var seen []string
		for _, f := range facts {
			for _, m := range r.Messages {
				if strings.Contains(m.Content, f) {
					seen = append(seen, f)
					break
				}
			}
		}
		return strings.Join(seen, " ")
	}
	final := compactUntilReady(t, in, func(r Request) string {
		checkpoints++
		seen := remember(r)
		for i, f := range facts {
			if int64(2*i+2) <= r.ThroughSeq && !strings.Contains(seen, f) {
				t.Fatalf("covered unseen %s at %d", f, r.ThroughSeq)
			}
		}
		return seen
	})
	if checkpoints < 2 || remember(final) != strings.Join(facts, " ") {
		t.Fatalf("lost context after %d checkpoints: %s", checkpoints, remember(final))
	}
}

func TestLargeWriteArgumentsRespectTheSummaryBudget(t *testing.T) {
	for _, total := range []int{40_000, 54_000, 100_000} {
		t.Run(fmt.Sprint(total), func(t *testing.T) {
			in := Context{Items: []conversation.Item{{Seq: 1, Turn: "t", Kind: conversation.ItemUserMessage, Text: "write files"}}}
			for i := range 5 {
				id := fmt.Sprint(i)
				in.Items = append(in.Items, conversation.Item{ID: id, Seq: int64(i + 2), Turn: "t", Kind: conversation.ItemToolCall, Response: id, Call: &conversation.ToolCall{Tool: "write_file", Call: id, Arguments: fmt.Sprintf(`{"path":"/a","content":"%s"}`, strings.Repeat("字", total/5))}, Result: &conversation.Result{Output: []byte(`"ok"`)}, Status: conversation.Done})
			}
			compactUntilReady(t, in, func(c Request) string {
				for _, m := range c.Messages {
					if strings.Contains(m.Content, "Tool call write_file") && !strings.Contains(m.Content, `"path":"/a"`) {
						t.Fatal("lost write destination")
					}
				}
				return "wrote /a"
			})
		})
	}
}

func TestAttachmentsAreChargedToKeptTurnsAndExcerptedOnDemand(t *testing.T) {
	in := Context{Parts: []string{strings.Repeat("乙", 3500)}, Items: []conversation.Item{
		{Seq: 1, Turn: "old", Kind: conversation.ItemUserMessage, Text: "analyze"},
		{Seq: 2, Turn: "old", Kind: conversation.ItemAgentMessage, Response: "r", Text: strings.Repeat("甲", 13000)},
		{Seq: 3, Turn: "later", Kind: conversation.ItemUserMessage, Text: "read first", Attachments: []conversation.Attachment{{Name: "first.txt", Tokens: 23500}}},
		{Seq: 4, Turn: "later", Kind: conversation.ItemAgentMessage, Response: "r2", Text: "read"},
		{Seq: 5, Turn: "current", Kind: conversation.ItemUserMessage, Text: "read second", Attachments: []conversation.Attachment{{Name: "second.txt", Tokens: 23500}}},
	}}
	excerpted := false
	final := compactUntilReady(t, in, func(c Request) string {
		for _, m := range c.Messages {
			for _, p := range m.Parts {
				if p.Name != "first.txt" || p.TextBudget <= 0 || p.Tokens != p.TextBudget {
					t.Fatalf("unexpected summary attachment: %+v", p)
				}
				actual := AttachmentText(p.Name, strings.Repeat("a", 20000)+strings.Repeat("文", 20000), p.TextBudget)
				if llm.EstimateTokens(actual) > p.Tokens || !strings.Contains(actual, "omitted") {
					t.Fatal("attachment bytes exceed excerpt budget")
				}
				excerpted = true
			}
		}
		return "analyzed first.txt"
	})
	var full bool
	for _, m := range final.Messages {
		for _, p := range m.Parts {
			if p.Name == "second.txt" && p.TextBudget == 0 && p.Tokens == 23500 {
				full = true
			}
		}
	}
	if !excerpted || !full {
		t.Fatalf("excerpted old file %v, kept latest file %v", excerpted, full)
	}
}

func TestCheckpointBoundaryUsesTranscriptOrder(t *testing.T) {
	items := []conversation.Item{{Turn: "first", Seq: 1, Kind: conversation.ItemUserMessage, Text: "start"}, {Turn: "first", Seq: 6, Kind: conversation.ItemAgentMessage, Response: "r", Text: "old answer"}, {Turn: "queued", Seq: 4, Kind: conversation.ItemUserMessage, Text: "next message"}, {Turn: "queued", Seq: 10, Kind: conversation.ItemCompaction, ThroughSeq: 4, Text: "checkpoint"}}
	r, err := localWindow.Build(Context{Items: items})
	if err != nil || len(r.Messages) != 1 || strings.Contains(r.Messages[0].Content, "old answer") {
		t.Fatalf("replayed covered history: %v, %v", r.Messages, err)
	}
}

func TestFreshAttachmentGoesToTheAgentIntact(t *testing.T) {
	fresh := conversation.Item{Seq: 3, Turn: "now", Kind: conversation.ItemUserMessage, Text: "read this", Attachments: []conversation.Attachment{{Name: "data.txt", Tokens: 41_000}}}
	in := Context{Items: []conversation.Item{fresh}}
	r, err := localWindow.Build(in)
	if err != nil || r.NeedsCompaction || r.Stats.CalibratedTokens <= r.Stats.CompactAtTokens || len(r.Messages) != 1 || len(r.Messages[0].Parts) != 1 || r.Messages[0].Parts[0].TextBudget != 0 {
		t.Fatalf("fresh input was not sent intact: %+v, compact=%v, %v", r.Stats, r.NeedsCompaction, err)
	}
	in.Items = []conversation.Item{
		{Seq: 1, Turn: "old", Kind: conversation.ItemUserMessage, Text: "start"},
		{Seq: 2, Turn: "old", Kind: conversation.ItemAgentMessage, Response: "old", Text: strings.Repeat("甲", 16_000)},
		fresh,
	}
	final := compactUntilReady(t, in, func(c Request) string {
		if c.ThroughSeq >= fresh.Seq {
			t.Fatal("summarizer consumed an unseen attachment")
		}
		return "earlier work"
	})
	if last := final.Messages[len(final.Messages)-1]; len(last.Parts) != 1 || last.Parts[0].Tokens != 41_000 || last.Parts[0].TextBudget != 0 {
		t.Fatal("missing original attachment after compaction")
	}
}

func TestOnlyTheCurrentSkillVersionSurvivesACheckpoint(t *testing.T) {
	load := func(seq int64, id, content string) conversation.Item {
		return conversation.Item{ID: id, Seq: seq, Turn: "t", Kind: conversation.ItemToolCall, Response: id, Call: &conversation.ToolCall{Call: id, Tool: "load_skill"}, Status: conversation.Done,
			Result: &conversation.Result{Artifacts: []conversation.Artifact{{Kind: SkillArtifact, Name: "build", Content: content}}}}
	}
	r, err := localWindow.Build(Context{Items: []conversation.Item{
		load(1, "old", "STALE RULE"),
		{Seq: 2, Turn: "t", Kind: conversation.ItemCompaction, ThroughSeq: 1, Text: "checkpoint"},
		load(3, "new", "NEW RULE"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if text := prettyJSON(r.Messages); strings.Contains(text, "STALE RULE") || strings.Count(text, "NEW RULE") != 1 {
		t.Fatal(text)
	}
}

func TestSummaryOmitsPrivateReasoningAndKeepsToolResults(t *testing.T) {
	in := Context{Items: []conversation.Item{
		{Seq: 1, Turn: "t", Response: "r", Kind: conversation.ItemReasoning, Text: strings.Repeat("draft plan ", 2000)},
		{Seq: 2, Turn: "t", Response: "r", Kind: conversation.ItemToolCall, Call: &conversation.ToolCall{Tool: "read_file", Call: "read"}, Result: &conversation.Result{Output: []byte(`"result text"`)}},
		{Seq: 3, Turn: "t", Kind: conversation.ItemUserMessage, Text: "continue"},
	}}
	r, err := localWindow.Compaction(in)
	if err != nil {
		t.Fatal(err)
	}
	if text := prettyJSON(r.Messages); strings.Contains(text, "draft plan") || !strings.Contains(text, "result text") || r.ThroughSeq != 2 {
		t.Fatalf("summary lost tool result or included prior reasoning, through %d", r.ThroughSeq)
	}
}

func TestCalibrationOnlyUsesComparableRequests(t *testing.T) {
	in := Context{Connection: "local/qwen", Items: []conversation.Item{{Seq: 1, Kind: conversation.ItemUserMessage, Text: strings.Repeat("甲", 2_000)}}}
	sample := func(connection string, summary bool, actual int64) conversation.Response {
		return conversation.Response{Compaction: summary, Stats: conversation.ContextStats{Model: "local", Connection: connection, EstimatedTokens: 1_000}, Usage: conversation.Usage{InputTokens: actual}}
	}
	in.Responses = []conversation.Response{sample(in.Connection, false, 1_200), sample(in.Connection, true, 1_500), sample("other/qwen", false, 50_000)}
	r, err := localWindow.Next(in)
	if err != nil || r.NeedsCompaction || r.Stats.Connection != in.Connection || r.Stats.CalibratedTokens != r.Stats.EstimatedTokens+200 {
		t.Fatalf("agent calibration: %+v, %v", r.Stats, err)
	}
	c, err := localWindow.Compaction(in)
	if err != nil || c.Stats.CalibratedTokens != c.Stats.EstimatedTokens*3/2 {
		t.Fatalf("summary calibration: %+v, %v", c.Stats, err)
	}
	in.Items[0].Text = "next"
	in.Responses = []conversation.Response{sample(in.Connection, false, 10)}
	r, err = localWindow.Next(in)
	if err != nil || r.Stats.CalibratedTokens < r.Stats.EstimatedTokens {
		t.Fatalf("old overestimate erased the new prompt: %+v, %v", r.Stats, err)
	}
}

func TestLatestParallelResultsRemainAnExchange(t *testing.T) {
	in := Context{Items: []conversation.Item{
		{Seq: 1, Turn: "t", Kind: conversation.ItemUserMessage, Text: "work"},
		{Seq: 2, Turn: "t", Kind: conversation.ItemAgentMessage, Response: "old", Text: strings.Repeat("甲", 18_000)},
		{Seq: 3, Turn: "t", Kind: conversation.ItemReasoning, Response: "pair", Text: strings.Repeat("乙", 12_000)},
	}}
	for i, id := range []string{"a", "b"} {
		in.Items = append(in.Items, conversation.Item{ID: id, Seq: int64(4 + i), Turn: "t", Response: "pair", Kind: conversation.ItemToolCall, Call: &conversation.ToolCall{Tool: "read_file", Call: id}, Result: &conversation.Result{Output: []byte(`"` + strings.Repeat("数", 5_500) + id + `"`)}})
	}
	c, err := localWindow.Next(in)
	if err != nil || !c.NeedsCompaction || c.ThroughSeq != 2 || c.Stats.CalibratedTokens > 19_660 {
		t.Fatalf("wrong checkpoint: %d, %+v, %v", c.ThroughSeq, c.Stats, err)
	}
	in.Items = append(in.Items, conversation.Item{Seq: 6, Turn: "t", Kind: conversation.ItemCompaction, ThroughSeq: c.ThroughSeq, Text: "progress"})
	r, err := localWindow.Next(in)
	if err != nil || r.NeedsCompaction || roles(r.Messages) != "user,assistant,tool,tool" ||
		len(r.Messages[1].ToolCalls) != 2 || r.Messages[1].ReasoningContent == "" || r.Messages[2].ToolCallID != "a" || r.Messages[3].ToolCallID != "b" {
		t.Fatalf("split parallel call: %s, %v", roles(r.Messages), err)
	}
}

func TestOversizedPriorDoesNotBlockTheNextCheckpoint(t *testing.T) {
	in := Context{Items: []conversation.Item{
		{Seq: 1, Turn: "t", Kind: conversation.ItemCompaction, Text: strings.Repeat("早", 28_000)},
		{Seq: 2, Turn: "t", Kind: conversation.ItemAgentMessage, Response: "a", Text: "fact " + strings.Repeat("甲", 14_000)},
		{Seq: 3, Turn: "t", Kind: conversation.ItemUserMessage, Text: "continue"},
	}}
	c, err := localWindow.Next(in)
	if err != nil || !c.NeedsCompaction || c.ThroughSeq != 2 || c.Stats.CalibratedTokens > 19_660 || !strings.Contains(c.Messages[0].Content, "omitted") || !strings.Contains(c.Messages[1].Content, "fact") {
		t.Fatalf("failed to advance past oversized checkpoint: %d, %+v, %v", c.ThroughSeq, c.Stats, err)
	}
}

func TestDisabledMemoryIsNotReplayed(t *testing.T) {
	r, err := localWindow.Next(Context{OmitMemory: true, Items: []conversation.Item{
		{Seq: 1, Kind: conversation.ItemMemory, Text: "old memory"},
		{Seq: 2, Kind: conversation.ItemUserMessage, Text: "new input"},
	}})
	if err != nil || r.Stats.MemoryTokens != 0 || len(r.Messages) != 1 || !strings.Contains(r.Messages[0].Content, "new input") {
		t.Fatalf("replayed memory: %+v, %v", r, err)
	}
}

func TestFollowUpAndAnOldCheckpointDoNotDisplaceAFreshFile(t *testing.T) {
	in := Context{Items: []conversation.Item{
		{Seq: 1, Turn: "old", Kind: conversation.ItemCompaction, Text: strings.Repeat("旧", 17_000)},
		{Seq: 2, Turn: "now", Kind: conversation.ItemUserMessage, Text: "read", Attachments: []conversation.Attachment{{Name: "new.txt", Tokens: 35_000}}},
		{Seq: 3, Turn: "now", Kind: conversation.ItemUserMessage, Text: "also verify the numbers"},
	}}
	r, err := localWindow.Next(in)
	if err != nil || r.NeedsCompaction || r.Stats.CalibratedTokens > 49_152 || len(r.Messages) != 3 ||
		!strings.Contains(r.Messages[0].Content, "omitted") || len(r.Messages[1].Parts) != 1 || r.Messages[1].Parts[0].TextBudget != 0 ||
		!strings.Contains(r.Messages[2].Content, "verify the numbers") {
		t.Fatalf("fresh input displaced: %+v, %v", r.Stats, err)
	}
	if llm.EstimateTokens(in.Items[0].Text) != 17_000 {
		t.Fatal("modified stored checkpoint")
	}
	in.Items[1].Attachments[0].Tokens = 55_000
	if _, err := localWindow.Next(in); err == nil || !strings.Contains(err.Error(), "49152") {
		t.Fatalf("irreducible input: %v", err)
	}
}

func TestFreshReportCanShrinkWithoutBeingSummarized(t *testing.T) {
	in := Context{Parts: []string{strings.Repeat("指", 45_000)}, Items: []conversation.Item{{
		Seq: 1, ID: "report", Kind: conversation.ItemReport, Task: "task", Status: conversation.Done,
		Result: &conversation.Result{Output: []byte(`"` + strings.Repeat("行", 6_000) + `"`)},
	}}}
	r, err := localWindow.Next(in)
	if err != nil || r.NeedsCompaction || r.Stats.CalibratedTokens > 49_152 || len(r.Messages) != 1 ||
		!strings.Contains(r.Messages[0].Content, "omitted") || !strings.Contains(r.Messages[0].Content, "report") {
		t.Fatalf("unexpected request: %+v, %v", r.Stats, err)
	}
}
