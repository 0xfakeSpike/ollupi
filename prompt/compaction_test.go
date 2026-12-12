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
	for i := range 16 {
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
