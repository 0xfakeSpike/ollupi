package prompt

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

type log struct {
	t *testing.T
	v conversation.View
}

func (l *log) add(turn, item string, b conversation.Body) {
	l.t.Helper()
	e := conversation.Entry{Seq: l.v.Head + 1, Turn: turn, Item: item, At: time.Unix(1_700_000_000+l.v.Head, 0), Body: b}
	if err := conversation.Check(l.v, e); err != nil {
		l.t.Fatal(err)
	}
	l.v.Apply(e)
}

var wide = NewWindow("m", llm.Limits{Context: 200_000, Output: 8_000})

func build(t *testing.T, w Window, v conversation.View) Request {
	t.Helper()
	r, err := w.Build(Context{Items: Transcript(v), Responses: v.Responses, Parts: []string{"sys"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func roles(messages []llm.ChatMessage) string {
	var out []string
	for _, m := range messages {
		out = append(out, string(m.Role))
	}
	return strings.Join(out, ",")
}

func TestATurnReadsAsMessagesCallsAndResults(t *testing.T) {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "list"})
	l.add("t", "", conversation.ModelResponded{Response: "r1", Native: []byte("native")})
	l.add("t", "c", conversation.ToolCall{Call: "call_1", Tool: "run_command", Arguments: `{"command":"ls"}`, Response: "r1"})
	l.add("t", "c", conversation.ToolStarted{})
	l.add("t", "c", conversation.ToolResult{Output: json.RawMessage(`"a.go"`)})
	l.add("t", "", conversation.ModelResponded{Response: "r2"})
	l.add("t", "a", conversation.AgentMessage{Text: "a.go", Response: "r2"})
	r := build(t, wide, l.v)
	if got := roles(r.Messages); got != "user,assistant,tool,assistant" {
		t.Fatalf("roles %s", got)
	}
	if !strings.HasPrefix(r.Messages[0].Content, "[sent ") || !strings.HasSuffix(r.Messages[0].Content, "\nlist") {
		t.Errorf("the message: %q", r.Messages[0].Content)
	}
	if call := r.Messages[1]; len(call.ToolCalls) != 1 || call.ToolCalls[0].ID != "call_1" || string(call.Native) != "native" {
		t.Errorf("the call: %+v", call)
	}
	if r.Messages[2].Content != "a.go" || r.Messages[2].ToolCallID != "call_1" || r.Messages[3].Content != "a.go" {
		t.Errorf("the result and the answer: %+v", r.Messages[2:])
	}
	if r.NeedsCompaction || r.Stats.EstimatedTokens == 0 || r.Stats.Model != "m" {
		t.Errorf("stats %+v", r.Stats)
	}
}

func TestForwardedMessageNamesTheSendingConversation(t *testing.T) {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "write the release notes", From: &conversation.Sender{Thread: "h", Title: "plan"}})
	l.add("t", "s", conversation.UserMessage{Text: "and the changelog"})
	r := build(t, wide, l.v)
	forwarded, user := r.Messages[0].Content, r.Messages[1].Content
	if !strings.HasPrefix(forwarded, "[sent ") || !strings.HasSuffix(forwarded, ` by the conversation "plan" on the user's behalf]`+"\nwrite the release notes") {
		t.Errorf("the forwarded message: %q", forwarded)
	}
	if strings.Contains(user, "on the user's behalf") {
		t.Errorf("the user's message: %q", user)
	}
}

func TestATurnFromBehindReadsAfterTheOneBeforeIt(t *testing.T) {
	l := &log{t: t}
	l.add("t1", "", conversation.TurnQueued{})
	l.add("t1", "m1", conversation.UserMessage{Text: "first"})
	l.add("t2", "", conversation.TurnQueued{})
	l.add("t2", "m2", conversation.UserMessage{Text: "second"})
	l.add("t1", "", conversation.ModelResponded{Response: "r1"})
	l.add("t1", "a1", conversation.AgentMessage{Text: "one", Response: "r1"})
	if items := Transcript(l.v); len(items) != 2 {
		t.Fatalf("the turn behind is shown: %d items", len(items))
	}
	l.add("t1", "", conversation.TurnEnded{Status: conversation.Completed})
	r := build(t, wide, l.v)
	if len(r.Messages) != 3 || !strings.HasSuffix(r.Messages[2].Content, "second") {
		t.Errorf("messages %+v", r.Messages)
	}
}

func TestALongOutputIsClippedWithHowToReadTheRest(t *testing.T) {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "", conversation.ModelResponded{Response: "r1"})
	l.add("t", "c", conversation.ToolCall{Call: "call_1", Tool: "read_file", Response: "r1"})
	l.add("t", "c", conversation.ToolStarted{})
	long, _ := json.Marshal(strings.Repeat("line of output\n", 20_000))
	l.add("t", "c", conversation.ToolResult{Output: long})
	r := build(t, wide, l.v)
	result := r.Messages[1].Content
	if !strings.Contains(result, agent.ReadOutputTool) || !strings.Contains(result, `output_id "c"`) || llm.EstimateTokens(result) > maxObservationTokens+100 {
		t.Errorf("the clipped output: %d tokens, %q", llm.EstimateTokens(result), result[:200])
	}
}

func TestAnEndedTurnKeepsLessOfItsOutputsWhenThatSavesEnough(t *testing.T) {
	l := &log{t: t}
	long, _ := json.Marshal(strings.Repeat("line of output\n", 20_000))
	for _, turn := range []string{"t1", "t2"} {
		l.add(turn, "", conversation.TurnQueued{})
		l.add(turn, "m"+turn, conversation.UserMessage{Text: "read it"})
		l.add(turn, "", conversation.ModelResponded{Response: "r1" + turn})
		l.add(turn, "c"+turn, conversation.ToolCall{Call: "call_" + turn, Tool: "read_file", Response: "r1" + turn})
		l.add(turn, "c"+turn, conversation.ToolStarted{})
		l.add(turn, "c"+turn, conversation.ToolResult{Output: long})
		l.add(turn, "", conversation.ModelResponded{Response: "r2" + turn})
		l.add(turn, "a"+turn, conversation.AgentMessage{Text: "read", Response: "r2" + turn})
		if turn == "t1" {
			l.add(turn, "", conversation.TurnEnded{Status: conversation.Completed})
		}
	}
	outputs := func(w Window) (ended, current string) {
		for _, m := range build(t, w, l.v).Messages {
			switch m.ToolCallID {
			case "call_t1":
				ended = m.Content
			case "call_t2":
				current = m.Content
			}
		}
		return ended, current
	}
	ended, current := outputs(NewWindow("m", llm.Limits{Context: 40_000, Output: 8_000}))
	if !strings.Contains(ended, `output_id "ct1"`) || llm.EstimateTokens(ended) > endedObservationTokens+100 {
		t.Errorf("the ended turn's output: %d tokens", llm.EstimateTokens(ended))
	}
	if llm.EstimateTokens(current) <= endedObservationTokens+100 {
		t.Errorf("the current turn's output: %d tokens", llm.EstimateTokens(current))
	}
	if ended, _ := outputs(wide); llm.EstimateTokens(ended) <= endedObservationTokens+100 {
		t.Errorf("clipped though it saves under a tenth of a wide window: %d tokens", llm.EstimateTokens(ended))
	}
}

func TestAnOutputKeepsItsSeparatorLines(t *testing.T) {
	file := "---\ntitle: a\n---\n| a | b |\n|---|---|\n| 1 | 2 |\n***"
	raw, _ := json.Marshal(map[string]any{"content": file})
	if got := OutputText(raw); !strings.Contains(got, `"---\ntitle: a\n---\n| a | b |\n|---|---|\n| 1 | 2 |\n***"`) {
		t.Errorf("the output: %s", got)
	}
}

// The newest turns are what the work in hand rests on, so a summary covers only
// the history before them: they stay in the transcript as they were.
func TestASummaryKeepsTheNewestTurnsVerbatim(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 6_000, Output: 1_000})
	l := &log{t: t}
	for i := range 12 {
		turn := fmt.Sprint("t", i)
		l.add(turn, "", conversation.TurnQueued{})
		l.add(turn, fmt.Sprint("m", i), conversation.UserMessage{Text: strings.Repeat("words of the user ", 80)})
		resp := fmt.Sprint("r", i)
		l.add(turn, "", conversation.ModelResponded{Response: resp})
		l.add(turn, fmt.Sprint("a", i), conversation.AgentMessage{Text: fmt.Sprintf("answer %d ", i) + strings.Repeat("words of the agent ", 80), Response: resp})
		l.add(turn, "", conversation.TurnEnded{Status: conversation.Completed})
	}
	l.add("t-next", "", conversation.TurnQueued{})
	l.add("t-next", "m-next", conversation.UserMessage{Text: "go on"})
	in := Context{Items: Transcript(l.v), Responses: l.v.Responses, Parts: []string{"sys"}}
	c, err := w.Compaction(in)
	if err != nil {
		t.Fatal(err)
	}
	if c.ThroughSeq <= 0 || c.ThroughSeq >= in.Items[len(in.Items)-1].Seq {
		t.Fatalf("the summary reaches %d of %d items", c.ThroughSeq, in.Items[len(in.Items)-1].Seq)
	}
	for _, m := range c.Messages {
		if strings.Contains(m.Content, "answer 11") {
			t.Error("the newest turn was summarized instead of kept as it was")
		}
	}
	l.add("t-next", "", conversation.ModelResponded{Response: "rc", Compaction: true})
	l.add("t-next", "s", conversation.Compacted{Summary: "the gist", ThroughSeq: c.ThroughSeq, Response: "rc"})
	r := build(t, w, l.v)
	if len(r.Messages) < 3 || !strings.Contains(r.Messages[0].Content, "the gist") {
		t.Fatalf("the transcript after the summary: %d messages, first %q", len(r.Messages), r.Messages[0].Content)
	}
	kept := slices.ContainsFunc(r.Messages[1:], func(m llm.ChatMessage) bool { return strings.Contains(m.Content, "answer 11") })
	if !kept {
		t.Error("the newest turn did not survive the summary")
	}
}

// A turn after the last summary can be one long stretch of tool calls: nothing
// in it is a user message, so nothing can be dropped whole, and the summary
// request has to pay for itself by clipping the results it carries.
func TestASummaryOfOneLongTurnClipsItsResultsToItsOwnBudget(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 65_536, Output: 8_000})
	target := percentOf(w.inputTokens, compactionPercent)
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "go on"})
	l.add("t", "c", conversation.Compacted{Summary: "the work so far", Through: l.v.Head})
	output, _ := json.Marshal(map[string]any{"stdout": strings.Repeat("a line of the log ", 1500)})
	for i := range 12 {
		resp := fmt.Sprint("r", i)
		l.add("t", "", conversation.ModelResponded{Response: resp})
		call := fmt.Sprint("call_", i)
		l.add("t", call, conversation.ToolCall{Call: call, Tool: "run_command", Arguments: `{"program":"sh"}`, Response: resp})
		l.add("t", call, conversation.ToolResult{Output: output})
	}
	in := Context{Items: Transcript(l.v), Responses: l.v.Responses, Parts: []string{"sys"}}
	if r, err := w.Build(in); err != nil || !r.NeedsCompaction {
		t.Fatalf("the history does not ask for a summary: %v, %v", r.NeedsCompaction, err)
	}
	r, err := w.Compaction(in)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stats.CalibratedTokens > target {
		t.Errorf("the summary request carries %d tokens, over the %d it allows itself", r.Stats.CalibratedTokens, target)
	}
	t.Logf("the summary request carries %d tokens of the %d it allows itself: %d of system prompt, %d of history",
		r.Stats.CalibratedTokens, target, r.Stats.SystemTokens, r.Stats.MessagesTokens)
	if len(r.Messages) < 2 || r.Messages[len(r.Messages)-1].Role != llm.RoleUser {
		t.Errorf("the summary request ends with %d messages", len(r.Messages))
	}
}

func TestALongHistoryAsksForCompaction(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 6_000, Output: 1_000})
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	for i := range 12 {
		l.add("t", fmt.Sprint("m", i), conversation.UserMessage{Text: strings.Repeat("words of the user ", 80)})
		resp := fmt.Sprint("r", i)
		l.add("t", "", conversation.ModelResponded{Response: resp})
		l.add("t", fmt.Sprint("a", i), conversation.AgentMessage{Text: strings.Repeat("words of the agent ", 80), Response: resp})
	}
	in := Context{Items: Transcript(l.v), Responses: l.v.Responses}
	r, err := w.Build(in)
	if err != nil || !r.NeedsCompaction {
		t.Fatalf("a history over the window: needs compaction %v, %v", r.NeedsCompaction, err)
	}
	c, err := w.Compaction(in)
	if err != nil || c.Stats.CalibratedTokens > percentOf(w.inputTokens, compactionPercent) || !strings.Contains(c.Messages[len(c.Messages)-1].Content, "CONTEXT CHECKPOINT COMPACTION") {
		t.Fatalf("the compaction request: %d tokens of the %d a summary may take, %v", c.Stats.CalibratedTokens, percentOf(w.inputTokens, compactionPercent), err)
	}
	l.add("t", "", conversation.ModelResponded{Response: "rc", Compaction: true})
	l.add("t", "s", conversation.Compacted{Summary: "the gist", Through: l.v.Head, Response: "rc"})
	l.add("t", "m-last", conversation.UserMessage{Text: "go on"})
	r = build(t, w, l.v)
	if r.NeedsCompaction || len(r.Messages) != 2 || !strings.Contains(r.Messages[0].Content, "the gist") {
		t.Errorf("after compaction: %d messages, needs %v", len(r.Messages), r.NeedsCompaction)
	}
}

func TestToolsThatDoNotFitAreNamedAndLoadedOnes(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 20_000, Output: 2_000})
	schema := map[string]any{"type": "object", "description": strings.Repeat("a long schema ", 40)}
	var visible []Tool
	visible = append(visible, Tool{Name: agent.LoadToolsTool, Provider: "tools", Schema: schema}, Tool{Name: "read_file", Provider: agent.WorkspaceProvider, Schema: schema})
	for i := range 30 {
		visible = append(visible, Tool{Name: fmt.Sprint("github__tool", i), Provider: "github", Schema: schema})
	}
	sent, deferred := w.Offer(visible, []string{"read_file"}, nil)
	if len(sent) != 2 || len(deferred) != 30 {
		t.Fatalf("sent %d, deferred %d", len(sent), len(deferred))
	}
	load := []conversation.Item{{Kind: conversation.ItemToolCall, Status: conversation.Done,
		Call: &conversation.ToolCall{Tool: agent.LoadToolsTool}, Result: &conversation.Result{Output: json.RawMessage(`{"loaded":["github__tool3"]}`)}}}
	if sent, remaining := w.Offer(visible, []string{"read_file"}, load); len(sent) != 3 || sent[2].Name != "github__tool3" || slices.ContainsFunc(remaining, func(t Tool) bool { return t.Name == "github__tool3" }) {
		t.Errorf("after loading: %d sent", len(sent))
	}
	system := w.System(System{Role: mustRole(agent.FullMain), Agent: "Ollupi", Project: "/p"}, deferred)
	for _, want := range []string{"You are Ollupi", "# DEFERRED TOOLS", "- github__tool0,", "# PROJECT\nThis conversation works in the project at /p"} {
		if !strings.Contains(system, want) {
			t.Errorf("the system prompt lacks %q", want)
		}
	}
}

// The default persona is a general assistant's, so only the general main
// roles get it: custom roles say who they are in their own rules.
func TestOnlyTheGeneralMainRolesGetTheDefaultPersona(t *testing.T) {
	for _, name := range agent.Names {
		got := strings.Contains(wide.System(System{Role: mustRole(name), Agent: "Ollupi"}, nil), "a personal assistant")
		if want := name == agent.FullMain || name == agent.CompactMain; got != want {
			t.Errorf("%s: default persona %v, want %v", name, got, want)
		}
	}
	if text := wide.System(System{Role: agent.Role{Name: "custom", Kind: agent.MainKind}, Prompt: "Be terse."}, nil); !strings.HasPrefix(text, "Be terse.") {
		t.Errorf("the custom role lost its own prompt: %.40q", text)
	}
}

func mustRole(name agent.Name) agent.Role {
	r, _ := agent.RoleOf(name)
	return r
}

// The tools a role cannot start without stay, and the rest wait behind
// load_tools: a long tail of tools then costs their names, not their schemas.
func TestCoreToolsStayAndTheRestWaitBehindTheLoader(t *testing.T) {
	schema := map[string]any{"type": "object", "description": strings.Repeat("a long schema ", 40)}
	core := []string{agent.RunCommandTool, agent.ReadFileTool, agent.PlanTool}
	var visible []Tool
	visible = append(visible, Tool{Name: agent.LoadToolsTool, Provider: "tools", Schema: schema})
	for _, name := range core {
		visible = append(visible, Tool{Name: name, Provider: "builtin", Schema: schema})
	}
	for i := range 20 {
		visible = append(visible, Tool{Name: fmt.Sprint("github__tool", i), Provider: "github", Schema: schema})
	}
	tight := NewWindow("m", llm.Limits{Context: 20_000, Output: 2_000})
	sent, deferred := tight.Offer(visible, core, nil)
	if len(sent) != 4 || len(deferred) != 20 {
		t.Fatalf("over the budget: sent %d, deferred %d", len(sent), len(deferred))
	}
	for _, name := range core {
		if !slices.ContainsFunc(sent, func(t Tool) bool { return t.Name == name }) {
			t.Errorf("a core tool was deferred: %s", name)
		}
	}
	roomy := NewWindow("m", llm.Limits{Context: 200_000, Output: 8_000})
	if sent, deferred := roomy.Offer(visible, core, nil); len(deferred) != 20 || len(sent) != 4 {
		t.Errorf("large window: sent %d, deferred %d", len(sent), len(deferred))
	}
	if sent, deferred := tight.Offer(visible[1:], core, nil); len(deferred) != 0 || len(sent) != len(visible)-1 {
		t.Errorf("without a loader: sent %d, deferred %d", len(sent), len(deferred))
	}
	if sent, deferred := tight.Offer(visible, nil, nil); len(deferred) != 0 || len(sent) != len(visible)-1 {
		t.Errorf("without a core: sent %d, deferred %d", len(sent), len(deferred))
	}
}

func TestTheSummarizerIsGivenNoTools(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 6_000, Output: 1_000})
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m1", conversation.UserMessage{Text: strings.Repeat("words of the user ", 600)})
	tools := []llm.ToolSpec{{Name: "run_command", Description: "Runs a command.", Parameters: map[string]any{"type": "object"}}}
	in := Context{Items: Transcript(l.v), Responses: l.v.Responses, Tools: tools}
	c, err := w.Compaction(in)
	if err != nil {
		t.Fatal(err)
	}
	if c.Stats.ToolsTokens != w.stats("", nil, nil).ToolsTokens {
		t.Errorf("the compaction request counts %d tokens of tools the server is never given, want the %d an empty list costs",
			c.Stats.ToolsTokens, w.stats("", nil, nil).ToolsTokens)
	}
	if withoutTools := w.stats("", nil, tools).ToolsTokens; c.Stats.ToolsTokens >= withoutTools {
		t.Errorf("the compaction request counts %d tokens of tools, as if it were given the %d", c.Stats.ToolsTokens, withoutTools)
	}
}

func TestCompactionThresholdUsesCalibratedInputBudget(t *testing.T) {
	cases := []struct {
		name   string
		limits llm.Limits
		at     int
	}{
		{"small", llm.Limits{Context: 8192, Output: 2048}, 4915},
		{"64k", llm.Limits{Context: 65536, Output: 16384}, 39321},
		{"large", llm.Limits{Context: 200000, Output: 8000}, 153600},
		{"input cap", llm.Limits{Context: 200000, Output: 8000, MaxInput: 32000}, 25600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWindow("m", tc.limits)
			in := Context{Items: []conversation.Item{{Turn: "prior", Kind: conversation.ItemUserMessage, Text: strings.Repeat("text", tc.limits.Input()*7/10)}, {Turn: "current", Kind: conversation.ItemUserMessage, Text: "next"}}}
			r, err := w.Build(in)
			if err != nil || r.NeedsCompaction || r.Stats.CompactAtTokens != tc.at {
				t.Fatalf("70%% should fit: %+v, %v", r.Stats, err)
			}
			// The previous actual usage corrects the estimate without
			// changing the text. Only crossing the threshold triggers a summary.
			in.Responses = []conversation.Response{{Seq: 1, Stats: r.Stats}}
			for _, used := range []int{tc.at, tc.at + 1} {
				in.Responses[0].Usage.InputTokens = int64(used)
				got, err := w.Build(in)
				if err != nil || got.Stats.CalibratedTokens != used || got.NeedsCompaction != (used > tc.at) {
					t.Fatalf("used %d: needs compaction %v, %+v, %v", used, got.NeedsCompaction, got.Stats, err)
				}
			}
		})
	}
}

func TestPressureShortensOldResultsBeforeSummarizing(t *testing.T) {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "compare the logs"})
	addResult := func(i int) {
		output, _ := json.Marshal(strings.Repeat("log ", 5600))
		id := fmt.Sprint("call", i)
		resp := fmt.Sprint("r", i)
		l.add("t", "", conversation.ModelResponded{Response: resp})
		l.add("t", id, conversation.ToolCall{Call: id, Tool: "read_file", Response: resp})
		l.add("t", id, conversation.ToolResult{Output: output})
	}
	for i := range 5 {
		addResult(i)
	}
	in := Context{Items: Transcript(l.v), Parts: []string{strings.Repeat("rules ", 4000)}}
	w := NewWindow("m", llm.Limits{Context: 65536, Output: 16384})
	roomy, err := w.Build(in)
	if err != nil || roomy.NeedsCompaction || len(roomy.Messages) != 11 || strings.Contains(roomy.Messages[2].Content, agent.ReadOutputTool) {
		t.Fatalf("shortened current-turn results with room to spare: %+v, %v", roomy.Stats, err)
	}
	addResult(5)
	in.Items = Transcript(l.v)
	r, err := w.Build(in)
	if err != nil || r.NeedsCompaction || r.Stats.CalibratedTokens > r.Stats.CompactAtTokens {
		t.Fatalf("expected to fit without a summary: %+v, %v", r.Stats, err)
	}
	full, err := wide.Build(in)
	if err != nil || len(r.Messages) != 13 || len(full.Messages) != 13 || full.Stats.CalibratedTokens <= r.Stats.CompactAtTokens {
		t.Fatalf("expected the same messages over the smaller threshold: %+v, %v", full.Stats, err)
	}
	if !strings.Contains(r.Messages[2].Content, `output_id "call0"`) || r.Messages[12].Content != full.Messages[12].Content {
		t.Error("expected a readable older result and the latest result in full")
	}
	if strings.Contains(full.Messages[2].Content, agent.ReadOutputTool) {
		t.Error("shortened a result with room to spare")
	}
	t.Logf("same history: %d tokens with room, %d under pressure", full.Stats.CalibratedTokens, r.Stats.CalibratedTokens)
}

func TestSummaryShortensReportsBeforeDroppingTheUserRequest(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 8192, Output: 2048})
	output, _ := json.Marshal(strings.Repeat("log ", 2000))
	items := []conversation.Item{{ID: "m", Turn: "t", Kind: conversation.ItemUserMessage, Text: "keep this requirement"}}
	for i := range 4 {
		items = append(items, conversation.Item{ID: fmt.Sprint("report", i), Turn: "t", Kind: conversation.ItemReport,
			Task: "build", Status: conversation.Done, Result: &conversation.Result{Output: output}})
	}
	r, err := w.Compaction(Context{Items: items})
	if err != nil || len(r.Messages) != 5 || !strings.Contains(r.Messages[0].Content, "keep this requirement") {
		t.Fatalf("lost the user request or reports: %d messages, %v", len(r.Messages), err)
	}
	if !strings.Contains(r.Messages[1].Content, `output_id "report0"`) || r.Stats.CalibratedTokens > percentOf(w.inputTokens, compactionPercent) {
		t.Errorf("reports weren't shortened to fit: %+v", r.Stats)
	}
}

func TestLongTurnKeepsTheLastBatchTogether(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 8192, Output: 2048})
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "compare the logs"})
	l.add("t", "", conversation.ModelResponded{Response: "before"})
	l.add("t", "a", conversation.AgentMessage{Response: "before", Text: strings.Repeat("old ", 1600)})
	through := l.v.Head
	l.add("t", "", conversation.ModelResponded{Response: "latest"})
	l.add("t", "a2", conversation.AgentMessage{Response: "latest", Text: "reading both"})
	for _, id := range []string{"left", "right"} {
		l.add("t", id, conversation.ToolCall{Call: id, Tool: "read_file", Response: "latest"})
		l.add("t", id, conversation.ToolResult{Output: json.RawMessage(`"data"`)})
	}
	c, err := w.Compaction(Context{Items: Transcript(l.v)})
	if err != nil || c.ThroughSeq != through {
		t.Fatalf("cut at %d, wanted %d: %v", c.ThroughSeq, through, err)
	}
	l.add("t", "", conversation.ModelResponded{Response: "rc", Compaction: true})
	l.add("t", "s", conversation.Compacted{Summary: "progress", ThroughSeq: c.ThroughSeq, Response: "rc"})
	r := build(t, w, l.v)
	if roles(r.Messages) != "user,assistant,tool,tool" || len(r.Messages[1].ToolCalls) != 2 || r.Messages[1].Content != "reading both" {
		t.Fatalf("incomplete response after summary: %s", roles(r.Messages))
	}
}

func TestSummaryCalibrationIsIndependentOfAgentCalls(t *testing.T) {
	previous := conversation.Response{Seq: 1, Usage: conversation.Usage{InputTokens: 9000},
		Stats: conversation.ContextStats{Model: "m", EstimatedTokens: 18000}}
	r, err := wide.Compaction(Context{Items: []conversation.Item{{Kind: conversation.ItemUserMessage, Text: "hello"}}, Responses: []conversation.Response{previous}})
	if err != nil || r.Stats.CalibratedTokens != r.Stats.EstimatedTokens || r.Stats.CalibratedTokens <= 0 {
		t.Fatalf("inherited a correction from the agent: %+v, %v", r.Stats, err)
	}
}

func TestCompactionRetiresIdleToolsAndKeepsRecentOnes(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 8192, Output: 2048})
	core := []string{agent.ReadFileTool}
	tools := []Tool{{Name: agent.LoadToolsTool}, {Name: agent.ReadFileTool}}
	for _, name := range []string{"idle", "recent", "fresh"} {
		tools = append(tools, Tool{Name: name, Description: strings.Repeat("description ", 90)})
	}
	load := func(seq int64, turn, names string) conversation.Item {
		return conversation.Item{Seq: seq, Turn: turn, Kind: conversation.ItemToolCall, Status: conversation.Done,
			Call: &conversation.ToolCall{Tool: agent.LoadToolsTool}, Result: &conversation.Result{Output: json.RawMessage(`{"loaded":` + names + `}`)}}
	}
	items := []conversation.Item{
		load(1, "old", `["idle","recent"]`),
		{Seq: 2, Turn: "kept", Kind: conversation.ItemToolCall, Status: conversation.Done,
			Call: &conversation.ToolCall{Tool: "recent"}, Result: &conversation.Result{}},
		load(3, "now", `["fresh"]`),
		{Seq: 4, Turn: "now", Kind: conversation.ItemCompaction, ThroughSeq: 1},
	}
	sent, deferred := w.Offer(tools, core, items)
	if len(sent) != 4 || len(deferred) != 1 || deferred[0].Name != "idle" {
		t.Fatalf("after compaction: sent %d, deferred %v", len(sent), deferred)
	}
	items = append(items, load(5, "now", `["idle","idle"]`))
	sent, deferred = w.Offer(tools, core, items)
	if len(deferred) != 0 || len(sent) != 4 || slices.ContainsFunc(sent, func(t Tool) bool { return t.Name == agent.LoadToolsTool }) {
		t.Fatalf("after reloading the last tool: sent %v, deferred %v", sent, deferred)
	}
	// The next checkpoint covers the new load before its first use.
	items = append(items, conversation.Item{Seq: 6, Turn: "now", Kind: conversation.ItemCompaction, ThroughSeq: 5})
	sent, deferred = w.Offer(tools, core, items)
	if len(sent) != 3 || sent[2].Name != "idle" || len(deferred) != 2 {
		t.Fatalf("lost a fresh load or kept stale tools: %v", sent)
	}
	// A legacy summary covers the whole preceding history.
	items = append(items, conversation.Item{Seq: 7, Turn: "next", Kind: conversation.ItemCompaction})
	if sent, deferred = w.Offer(tools, core, items); len(sent) != 2 || len(deferred) != 3 {
		t.Fatalf("after a legacy summary: sent %d, deferred %d", len(sent), len(deferred))
	}
}

func TestBrowserInstructionsFollowCallableTools(t *testing.T) {
	browser := []Tool{{Name: "browser_tabs", Provider: agent.BrowserProvider}}
	s := System{Role: mustRole(agent.FullMain)}
	if directory := listDeferred(browser, false); !strings.HasSuffix(directory, "\n- browser_tabs") {
		t.Errorf("the directory should list only loadable tool names: %q", directory)
	}
	if text := wide.System(s, browser); strings.Contains(text, agent.BrowserRules) || !strings.Contains(text, "# Safety") {
		t.Error("expected the general safety rules while the browser is deferred")
	}
	s.Tools = browser
	if strings.Count(wide.System(s, nil), agent.BrowserRules) != 1 {
		t.Error("expected one set of browser instructions when the browser is callable")
	}
}

func TestSkillDirectoryUsesShortDescriptionsAndLegacyFallback(t *testing.T) {
	catalog := []Skill{
		{Name: "first", ShortDescription: "  审查\n指标  ", Description: "Full details. With another sentence."},
		{Name: "last", Description: "Review code. Include tests."},
	}
	search := []Tool{{Name: agent.ListSkillsTool}}
	for _, tc := range []struct {
		name           string
		sent, deferred []Tool
	}{
		{"offered", search, nil},
		{"deferred", nil, search},
		{"unavailable", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := System{Role: mustRole(agent.FullMain), Skills: catalog, Tools: tc.sent}
			got := wide.System(s, tc.deferred)
			if !strings.Contains(got, "# AVAILABLE SKILLS\n- first: 审查 指标\n- last: Review code. Include tests.") || strings.Contains(got, catalog[0].Description) {
				t.Fatalf("unexpected directory: %s", got)
			}
			if strings.Contains(got, "Search "+agent.ListSkillsTool+" for details.") != (tc.sent != nil || tc.deferred != nil) {
				t.Fatal("search hint does not match tool availability")
			}
		})
	}
}

func TestSkillDirectoryDropsWholeDescriptionsUnderPressure(t *testing.T) {
	w := Window{inputTokens: 4096}
	long := strings.Repeat("资料", 200)
	catalog := []Skill{{Name: "legacy", Description: long}, {Name: "new", ShortDescription: "Review code", Description: "Full details"}}
	for _, search := range []bool{false, true} {
		got := w.listSkills(catalog, search)
		if !strings.Contains(got, "- legacy\n- new: Review code") || strings.Contains(got, "资料") || strings.Contains(got, "Full details") {
			t.Fatalf("expected intact short description and legacy name: %q", got)
		}
	}
	catalog[1].ShortDescription = long
	if got := w.listSkills(catalog, true); got != "# AVAILABLE SKILLS\nlegacy new\nSearch "+agent.ListSkillsTool+" for details." {
		t.Fatalf("expected names and search hint: %q", got)
	}
}

func TestOnlyAModelWithSmallResponsesIsToldToSplitItsWork(t *testing.T) {
	const split = "one section per call"
	for output, want := range map[int]bool{2_000: true, 8_192: true, 32_768: false} {
		system := NewWindow("m", llm.Limits{Context: 200_000, Output: output}).System(System{Role: mustRole(agent.FullMain)}, nil)
		if strings.Contains(system, split) != want {
			t.Errorf("with %d output tokens the prompt says %q: %v, want %v", output, split, !want, want)
		}
	}
}

func TestSkillCatalogPrefersAllNamesAndCountsOverflow(t *testing.T) {
	w := Window{inputTokens: 4096}
	var skills []Skill
	for i := range 500 {
		skills = append(skills, Skill{Name: fmt.Sprintf("skill-%03d", i), Description: strings.Repeat("查找资料", 30)})
	}
	for _, count := range []int{62, 500} {
		for _, canList := range []bool{false, true} {
			got := w.listSkills(skills[:count], canList)
			visible := strings.Count(got, "skill-")
			if llm.EstimateTokens(got) > percentOf(w.inputTokens, skillPercent) || strings.Contains(got, agent.ListSkillsTool) != canList {
				t.Fatalf("catalog %q", got)
			}
			if count == 62 && visible != count || count == 500 && !strings.Contains(got, fmt.Sprintf("[%d more skills]", count-visible)) {
				t.Fatalf("visible %d/%d: %s", visible, count, got)
			}
		}
	}
}

func TestActiveSkillsFollowTheInstructionBudget(t *testing.T) {
	w := Window{inputTokens: 4096}
	load := func(id, name string) conversation.Item {
		return conversation.Item{ID: id, Kind: conversation.ItemToolCall, Status: conversation.Done, Result: &conversation.Result{Artifacts: []conversation.Artifact{
			{Kind: SkillArtifact, Name: name, Content: strings.Repeat("文", 400)},
		}}}
	}
	items := []conversation.Item{load("old", "word"), load("new", "slides")}
	if got := w.ActiveSkills(items); !slices.Equal(got, []string{"slides"}) {
		t.Fatal(got)
	}
	items = append(items, load("reload", "word"))
	if got := w.ActiveSkills(items); !slices.Equal(got, []string{"word"}) {
		t.Fatal(got)
	}
}

func TestToolsFollowTheTaskAcrossAllWindows(t *testing.T) {
	core := []string{agent.ReadFileTool}
	list := []Tool{{Name: agent.ReadFileTool}, {Name: agent.LoadToolsTool}, {Name: "web_search"}, {Name: "web_fetch"}, {Name: agent.PlanTool}, {Name: agent.ReadSkillResourceTool}, {Name: string(agent.GeneralSub), Provider: agent.SubagentsProvider}, {Name: agent.ReadOutputTool}}
	msg := func(id, text string) conversation.Item {
		return conversation.Item{Kind: conversation.ItemUserMessage, Turn: id, Text: text}
	}
	call := func(name, output string) conversation.Item {
		return conversation.Item{Kind: conversation.ItemToolCall, Turn: "t", Status: conversation.Done, Call: &conversation.ToolCall{Tool: name}, Result: &conversation.Result{Output: json.RawMessage(output)}}
	}
	for _, n := range []int{32768, 131072, 1_000_000} {
		w := NewWindow("m", llm.Limits{Context: n, Output: 1024})
		items := []conversation.Item{msg("t", "请联网调查")}
		check := func(names ...string) {
			t.Helper()
			sent, _ := w.Offer(list, core, items)
			var got []string
			for _, s := range sent {
				got = append(got, s.Name)
			}
			if !slices.Equal(got, names) {
				t.Errorf("%d: got %v, want %v", n, got, names)
			}
		}
		check("read_file", "load_tools", "web_search")
		items = append(items, call("web_search", "{}"), call("activate_skill", "{}"), call("load_tools", `{"loaded":["general-sub-agent","hidden"]}`))
		check("read_file", "load_tools", "web_search", "web_fetch", "read_skill_resource", "general-sub-agent")
		items = append(items, call("read_file", `{"truncated":true}`))
		check("read_file", "load_tools", "web_search", "web_fetch", "read_skill_resource", "general-sub-agent", "read_tool_output")
		items = append(items, msg("next", "hello"))
		check("read_file", "load_tools")
	}
}

func TestIndependentVerificationOffer(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 32768, Output: 1024})
	visible := []Tool{
		{Name: agent.LoadToolsTool}, {Name: agent.ReadFileTool}, {Name: agent.PlanTool},
		{Name: string(agent.GeneralSub), Provider: agent.SubagentsProvider},
		{Name: string(agent.VerifySub), Provider: agent.SubagentsProvider},
	}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"请让验收子代理检查这次改动", true}, {"请独立复核结果", true},
		{"Use independent verification for the release", true}, {"Verify subagent please", true}, {"verify sub-agent", true},
		{"跑测试并修复", false}, {"Run tests locally", false}, {"请写一份验收标准", false}, {"Use a subagent", false},
	} {
		sent, _ := w.Offer(visible, []string{agent.ReadFileTool}, []conversation.Item{{Kind: conversation.ItemUserMessage, Turn: "t", Text: tc.text}})
		var found bool
		for _, s := range sent {
			if s.Name == agent.PlanTool || s.Name == string(agent.GeneralSub) {
				t.Errorf("%q: unnecessary %s", tc.text, s.Name)
			}
			found = found || s.Name == string(agent.VerifySub)
		}
		if found != tc.want {
			t.Errorf("%q: got verifier %v", tc.text, found)
		}
	}
}
