package prompt

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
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

func TestAMessageTheHubSentNamesTheHubConversation(t *testing.T) {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	l.add("t", "m", conversation.UserMessage{Text: "write the release notes", From: &conversation.Sender{Thread: "h", Title: "plan"}})
	l.add("t", "s", conversation.UserMessage{Text: "and the changelog"})
	r := build(t, wide, l.v)
	hub, user := r.Messages[0].Content, r.Messages[1].Content
	if !strings.HasPrefix(hub, "[sent ") || !strings.HasSuffix(hub, ` by the hub conversation "plan" on the user's behalf]`+"\nwrite the release notes") {
		t.Errorf("the hub's message: %q", hub)
	}
	if strings.Contains(user, "hub") {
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
	for _, want := range []string{"You are Ollupi", "# DEFERRED TOOLS", "- github: github__tool0,", "# PROJECT\nThis conversation works in the project at /p"} {
		if !strings.Contains(system, want) {
			t.Errorf("the system prompt lacks %q", want)
		}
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
	if sent, deferred := roomy.Offer(visible, core, nil); len(deferred) != 0 || len(sent) != len(visible)-1 {
		t.Errorf("within the budget: sent %d, deferred %d", len(sent), len(deferred))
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
