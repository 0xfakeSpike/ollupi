package run

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/skill"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/skills"
	"github.com/ollupi/ollupi/tool/kit"
)

type model struct {
	mu     sync.Mutex
	answer func(req llm.ChatRequest) llm.ChatResponse
	stream []llm.Delta
}

func (m *model) Chat(_ context.Context, req llm.ChatRequest, onDelta func(llm.Delta)) (llm.ChatResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	resp := m.answer(req)
	if m.stream != nil {
		for _, d := range m.stream {
			onDelta(d)
		}
		return resp, nil
	}
	if resp.Message.ReasoningContent != "" {
		onDelta(llm.Delta{Reasoning: resp.Message.ReasoningContent})
		time.Sleep(20 * time.Millisecond)
	}
	if resp.Message.Content != "" {
		onDelta(llm.Delta{Content: resp.Message.Content})
	}
	return resp, nil
}

func (m *model) Limits(string) (llm.Limits, error) { return limits, nil }

var limits = llm.Limits{Context: 200_000, Output: 8_000}

type models struct{ m *model }

func (ms models) Limits(string, llm.Model) (llm.Limits, error) { return limits, nil }
func (ms models) Client(string, llm.Model) (llm.Client, error) { return ms.m, nil }
func (noFiles) Get(context.Context, string) ([]byte, error)    { return nil, errors.New("no files") }
func answer(text string) llm.ChatResponse                      { return reply(text) }
func reply(text string, calls ...llm.ToolCall) llm.ChatResponse {
	return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: text, ToolCalls: calls}, FinishReason: "stop"}
}

type noFiles struct{}

type set struct {
	invoke func(c tool.Call) tool.Result
}

var schema = map[string]any{"type": "object"}

func (set) Specs() []tool.Spec {
	return []tool.Spec{
		{Name: agent.ReadFileTool, Provider: agent.WorkspaceProvider, Schema: schema, Annotations: tool.Annotations{ReadOnlyHint: true},
			Background: tool.BackgroundOptional},
		{Name: agent.RunCommandTool, Provider: agent.WorkspaceProvider, Schema: schema, Content: true},
		{Name: agent.PlanTool, Provider: agent.PlanProvider, Schema: schema, Annotations: tool.Annotations{ReadOnlyHint: true}},
		{Name: string(agent.GeneralSub), Provider: agent.SubagentsProvider, Schema: schema, Annotations: tool.Annotations{ReadOnlyHint: true}},
	}
}
func (set) Unavailable() []string { return nil }
func (set) Content(_ context.Context, c tool.Call) (policy.Content, error) {
	command, _ := c.Arguments["command"].(string)
	return policy.Content{Text: command, Match: command}, nil
}
func (set) Prepare(context.Context, tool.Call) (tool.Plan, error) { return tool.Plan{}, nil }
func (s set) Invoke(_ context.Context, c tool.Call) tool.Result {
	if c.Tool == agent.PlanTool {
		return tool.Result{Output: json.RawMessage(`"Plan updated"`)}
	}
	return s.invoke(c)
}

type fixture struct {
	t  *testing.T
	st store.Store
	r  *Runner
	m  *model
}

func setup(t *testing.T, invoke func(tool.Call) tool.Result) *fixture {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := &model{}
	tools := func(context.Context, string) (tool.Set, error) { return set{invoke: invoke}, nil }
	r := New(st, models{m}, tools, noFiles{}, Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	return &fixture{t: t, st: st, r: r, m: m}
}

func (f *fixture) ask(thread, text string) {
	f.t.Helper()
	now := time.Now().UTC()
	f.update(func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		scratch, err := scratchOf(tx, "u")
		if err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: thread, Workspace: scratch, Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err = tx.Append(thread,
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: text}})
		return err
	})
}

func (f *fixture) update(fn func(store.Tx) error) {
	f.t.Helper()
	if err := f.st.Update(context.Background(), fn); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) run(thread string) {
	f.t.Helper()
	if err := f.r.Run(context.Background(), thread); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) view(thread string) conversation.View {
	f.t.Helper()
	var v conversation.View
	err := f.st.Read(context.Background(), func(r store.Reader) (err error) { v, err = r.View(thread); return err })
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func kinds(v conversation.View) string {
	var out []string
	for _, it := range v.Items {
		out = append(out, string(it.Kind)+":"+string(it.Status))
	}
	return strings.Join(out, ",")
}

func TestAnAnsweredTurnFinishesWithoutAModelOrTools(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "hi")
	f.update(func(tx store.Tx) error {
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: "t1", Item: "answer", Body: conversation.AgentMessage{Response: "r", Text: "hello"}})
		return err
	})
	f.r.models, f.r.tools = nil, nil
	f.run("th")
	if v := f.view("th"); v.Turns[0].Ended == nil || v.Turns[0].Ended.Status != conversation.Completed {
		t.Fatalf("answered turn was not completed: %+v", v.Turns[0])
	}
}

func TestATurnReadsAFileAndAnswers(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"hello"`)} })
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			return answer("it says hello")
		}
		return reply("", llm.ToolCall{ID: "call_1", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt"}`})
	}
	var deltas []string
	f.st.Feed().Subscribe("u", func(e store.Event) {
		if e.Delta != nil {
			deltas = append(deltas, e.Delta.Text)
		}
	})
	f.ask("th", "what does a.txt say?")
	f.run("th")
	v := f.view("th")
	if got := kinds(v); got != "userMessage:completed,toolCall:completed,agentMessage:completed" {
		t.Fatalf("items %s", got)
	}
	if ended := v.Turns[0].Ended; ended == nil || ended.Status != conversation.Completed {
		t.Errorf("the turn %+v", v.Turns[0])
	}
	if strings.Join(deltas, "") != "it says hello" {
		t.Errorf("deltas %q", deltas)
	}
}

func TestProgressReminderIsTransientAndCountsResponses(t *testing.T) {
	f := setup(t, func(tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"ok"`)} })
	f.ask("th", "inspect the files")
	f.append("th", conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "summary", Compaction: true}})
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		want := calls == 9 || calls == 21 || calls == 41
		found := false
		for i, m := range req.Messages {
			if strings.HasPrefix(m.Content, "[runtime]") {
				if i != len(req.Messages)-1 || m.Role != llm.RoleUser || req.ToolChoice != llm.ToolChoiceAuto {
					t.Fatalf("unexpected runtime guidance on call %d: %+v", calls, m)
				}
				found = true
			}
		}
		if found != want {
			t.Fatalf("call %d: reminder=%v, want %v", calls, found, want)
		}
		if calls == 42 {
			return answer("done")
		}
		read := llm.ToolCall{ID: strconv.Itoa(calls), Name: agent.ReadFileTool, Arguments: `{"path":"a"}`}
		if calls == 1 {
			return reply("", read, llm.ToolCall{ID: "extra", Name: agent.ReadFileTool, Arguments: `{"path":"b"}`})
		}
		return reply("", read)
	}
	f.run("th")
	if calls != 42 || len(f.view("th").Items) != 44 { // user, 42 reads, final answer
		t.Fatalf("unexpected calls or history: %d calls, %s", calls, kinds(f.view("th")))
	}
}

func TestProgressReminderYieldsToRecoveryAndToolStop(t *testing.T) {
	for _, recovering := range []bool{true, false} {
		f := setup(t, nil)
		f.ask("th", "finish")
		for i := range 8 {
			response := conversation.ModelResponded{Response: strconv.Itoa(i)}
			if recovering && i == 7 {
				response.Truncated = &conversation.Truncation{Kind: "empty", Item: "msg"}
			}
			f.append("th", conversation.Entry{Turn: "t1", Body: response})
		}
		if !recovering {
			f.append("th", conversation.Entry{Turn: "t1", Item: "stop", Body: conversation.Notice{Text: "Stop using tools."}})
		}
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			last := req.Messages[len(req.Messages)-1].Content
			if recovering && !strings.HasPrefix(last, "[runtime] Output limit reached.") ||
				!recovering && (last != "Stop using tools." || req.ToolChoice != llm.ToolChoiceNone) {
				t.Fatalf("recovering=%v: unexpected guidance %q", recovering, last)
			}
			return answer("done")
		}
		f.run("th")
	}
}

func TestProgressReminderStatesOnlyTheTurnsLengthToMainRoles(t *testing.T) {
	s := step{sent: []prompt.Tool{{Name: agent.PlanTool}}, deferred: []prompt.Tool{{Name: string(agent.VerifySub)}}}
	for _, name := range agent.Names {
		s.role.Name = name
		early, late, between := s.progressReminder(8), s.progressReminder(20), s.progressReminder(9)
		if between != "" {
			t.Errorf("%s reminded at 9 calls", name)
		}
		if name != agent.FullMain && name != agent.CompactMain {
			if early != "" || late != "" {
				t.Errorf("reminded %s", name)
			}
			continue
		}
		if !strings.Contains(early, "8 model calls") || !strings.Contains(late, "20 model calls") ||
			strings.Contains(early, "approach") || !strings.Contains(late, "approach") {
			t.Errorf("%s: early=%q, late=%q", name, early, late)
		}
		for _, hint := range []string{early, late} {
			if strings.Contains(hint, agent.PlanTool) || strings.Contains(hint, string(agent.VerifySub)) {
				t.Errorf("%s: the reminder repeats tool advice the rules give: %q", name, hint)
			}
		}
	}
}

type lazyProfile struct{}

func (lazyProfile) Resolve(name agent.Name) (agent.Role, bool) {
	role, ok := agent.RoleOf(name)
	role.LazyWorkspace = true
	return role, ok
}
func (lazyProfile) Configure(_ store.Thread, _ account.Workspace, _ conversation.View, _ conversation.Turn, r agent.Role, _ map[string]tool.Spec) agent.Role {
	return r
}
func (lazyProfile) Completed(store.Tx, store.Thread, conversation.View) error { return nil }

func TestLazyWorkspaceOnlyNeedsItsDirectoryWhenCallingAWorkspaceTool(t *testing.T) {
	root := t.TempDir()
	f := setup(t, func(c tool.Call) tool.Result {
		if c.Root != root {
			t.Errorf("file tool called with root %q", c.Root)
		}
		return tool.Result{Output: json.RawMessage(`"ok"`)}
	})
	f.r.profile = lazyProfile{}
	f.r.environment = func(context.Context, string, string, bool) (string, error) {
		return "", errors.New("the runner is unavailable while planning")
	}
	prepared := 0
	f.r.prepareWorkspace = func(ctx context.Context, th store.Thread, w account.Workspace) (account.Workspace, error) {
		prepared++
		w.Root = root
		return w, f.st.Update(ctx, func(tx store.Tx) error { return tx.PutWorkspace(th.User, w) })
	}
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if req.Messages[len(req.Messages)-1].Role == llm.RoleTool {
			return answer("read the note")
		}
		if prepared != 0 {
			t.Error("prepared a directory before the model requested a file")
		}
		return reply("", llm.ToolCall{ID: "read", Name: agent.ReadFileTool, Arguments: `{"path":"note"}`})
	}
	now := time.Now().UTC()
	f.update(func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.Environment{ID: "mac", Name: "Mac", Provider: "mac"}); err != nil {
			return err
		}
		if err := tx.PutWorkspace("u", account.Workspace{ID: "lazy", Name: "Lazy", Kind: account.ProjectWorkspace, Environment: "mac", Created: now, Updated: now}); err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "lazy", Environment: "mac", Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "read my note"}})
		return err
	})
	f.run("th")
	if prepared != 1 || kinds(f.view("th")) != "userMessage:completed,toolCall:completed,agentMessage:completed" {
		t.Fatalf("workspace prepared %d times, items %s", prepared, kinds(f.view("th")))
	}
}

// What a call was sent is kept, a segment at a time, and reads back as the
// model got it.
func TestARecordOfWhatTheModelWasSent(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"hello"`)} })
	var sent []llm.ChatRequest
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		sent = append(sent, req)
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			return answer("it says hello")
		}
		return reply("", llm.ToolCall{ID: "call_1", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt"}`})
	}
	f.ask("th", "what does a.txt say?")
	f.run("th")
	var prompts []store.Prompt
	err := f.st.Read(context.Background(), func(r store.Reader) (err error) { prompts, err = r.Prompts("th"); return err })
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 {
		t.Fatalf("the turn kept %d requests, want 2", len(prompts))
	}
	for i, p := range prompts {
		if got, want := strings.Join(p.System, "\n\n"), sent[i].Messages[0].Content; got != want {
			t.Errorf("call %d was sent the system prompt %q, kept %q", i+1, want, got)
		}
		if len(p.Messages) != len(sent[i].Messages)-1 {
			t.Fatalf("call %d kept %d messages, the model got %d", i+1, len(p.Messages), len(sent[i].Messages)-1)
		}
		for j, text := range p.Messages {
			var kept llm.ChatMessage
			if err := json.Unmarshal([]byte(text), &kept); err != nil {
				t.Fatalf("call %d message %d: %v", i+1, j, err)
			}
			if want := sent[i].Messages[j+1]; kept.Role != want.Role || kept.Content != want.Content {
				t.Errorf("call %d message %d kept as %+v, sent as %+v", i+1, j, kept, want)
			}
		}
		if p.Tools == "" {
			t.Errorf("call %d kept no tools", i+1)
		}
	}
	// The second step carries the first one's messages again, kept once.
	if !strings.Contains(prompts[1].Messages[0], "what does a.txt say?") {
		t.Errorf("the second step starts with %q", prompts[1].Messages[0])
	}
}

func TestAnAnswerToAMessageThatWasOvertakenIsDropped(t *testing.T) {
	f := setup(t, nil)
	var asked [][]llm.ChatMessage
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		asked = append(asked, req.Messages)
		if len(asked) == 1 {
			f.update(func(tx store.Tx) error {
				_, err := tx.Append("th", conversation.Entry{Turn: "t1", Item: "m2", Body: conversation.UserMessage{Text: "it is the one at github.com/a/b"}})
				return err
			})
			return answer("I could not tell which project you meant")
		}
		return answer("github.com/a/b is a desktop agent")
	}
	f.ask("th", "which project is agent-desktop?")
	f.run("th")
	v := f.view("th")
	var said []string
	for _, it := range v.Items {
		if it.Kind == conversation.ItemAgentMessage {
			said = append(said, it.Text)
		}
	}
	if len(asked) != 2 || !strings.Contains(asked[1][len(asked[1])-1].Content, "github.com/a/b") {
		t.Fatalf("the second call did not see the new message: %d calls", len(asked))
	}
	if strings.Join(said, " | ") != "github.com/a/b is a desktop agent" || len(v.Turns[0].Responses) != 1 {
		t.Errorf("the answers kept %q, responses %d", said, len(v.Turns[0].Responses))
	}
}

func TestAResponseKeepsWhatItUsedAndHowLongItThought(t *testing.T) {
	f := setup(t, nil)
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		resp := answer("Monday")
		resp.Message.ReasoningContent = "weighing the days"
		resp.Usage = llm.Usage{PromptTokens: 100, CompletionTokens: 7}
		return resp
	}
	f.ask("th", "which day?")
	f.run("th")
	v := f.view("th")
	var thought conversation.Item
	for _, it := range v.Items {
		if it.Kind == conversation.ItemReasoning {
			thought = it
		}
	}
	if thought.CompletedAt == nil || thought.CompletedAt.Sub(thought.StartedAt) < 20*time.Millisecond {
		t.Errorf("the thinking %+v", thought)
	}
	used := v.Turns[0].Responses
	if len(used) != 1 || used[0].Response != thought.Response || used[0].Usage.InputTokens != 100 || used[0].Stats.BudgetTokens == 0 {
		t.Errorf("the responses %+v", used)
	}
}

func TestACommandWaitsForApprovalAndRunsOnceAccepted(t *testing.T) {
	ran := 0
	f := setup(t, func(c tool.Call) tool.Result { ran++; return tool.Result{Output: json.RawMessage(`"done"`)} })
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			return answer("cleaned")
		}
		return reply("", llm.ToolCall{ID: "call_1", Name: agent.RunCommandTool, Arguments: `{"command":"rm -rf build"}`})
	}
	f.ask("th", "clean the build")
	f.run("th")
	v := f.view("th")
	if v.Status() != conversation.ThreadWaitingOnApproval || ran != 0 {
		t.Fatalf("status %s, ran %d", v.Status(), ran)
	}
	// A wake while the approval is still pending needs neither a model nor tools.
	models, tools := f.r.models, f.r.tools
	f.r.models, f.r.tools = nil, nil
	f.run("th")
	f.r.models, f.r.tools = models, tools
	call := v.Items[1]
	if call.Approval == nil || call.Approval.Content != "rm -rf build" {
		t.Fatalf("the approval %+v", call.Approval)
	}
	f.update(func(tx store.Tx) error {
		_, err := tx.Append("th", conversation.Entry{Turn: "t1", Item: call.ID, Body: conversation.Decided{Decision: conversation.Accept, By: "u"}})
		return err
	})
	f.run("th")
	if v := f.view("th"); v.Status() != conversation.ThreadIdle || ran != 1 {
		t.Errorf("after the approval: %s, ran %d, items %s", v.Status(), ran, kinds(v))
	}
}

func plannedLaunch() llm.ChatResponse {
	return reply("", llm.ToolCall{ID: "p", Name: agent.PlanTool, Arguments: `{"plan":[{"id":"work","owner":"general","step":"task","status":"pending"}]}`},
		llm.ToolCall{ID: "call_1", Name: string(agent.GeneralSub), Arguments: `{"step_id":"work","description":"task","prompt":"count the files"}`})
}

func TestASubagentReportsToTheTurnThatLaunchedIt(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result {
		return tool.Result{Launch: &tool.Launch{Role: string(agent.GeneralSub), Title: "count", Task: "count the files"}}
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		last := req.Messages[len(req.Messages)-1]
		switch {
		case !strings.Contains(req.Messages[0].Content, "You are Ollupi"):
			return answer("42 files")
		case strings.Contains(last.Content, "42 files"):
			return answer("there are 42 files")
		case last.Role == llm.RoleTool:
			return answer("a subagent is counting")
		}
		return plannedLaunch()
	}
	f.ask("th", "how many files?")
	f.run("th")
	v := f.view("th")
	child := v.Items[2].Child
	if child == "" || v.Waiting() != conversation.WaitReports {
		t.Fatalf("launched %q, waiting %q, items %s", child, v.Waiting(), kinds(v))
	}
	f.run(child)
	v = f.view("th")
	if len(v.Items) < 5 || v.Items[4].Kind != conversation.ItemReport || !strings.Contains(string(v.Items[4].Result.Output), "42 files") || !v.Runnable() {
		t.Fatalf("the report: %s", kinds(v))
	}
	f.run("th")
	if v := f.view("th"); v.Status() != conversation.ThreadIdle || v.Items[len(v.Items)-1].Text != "there are 42 files" {
		t.Errorf("after the report: %s %s", v.Status(), kinds(v))
	}
}

func TestASubagentWorksAtThePermissionSettingsOfItsThread(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result {
		return tool.Result{Launch: &tool.Launch{Role: string(agent.GeneralSub), Title: "count", Task: "count the files"}}
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			return answer("a subagent is counting")
		}
		return plannedLaunch()
	}
	loose := policy.Settings{ApprovalPolicy: string(policy.Never), Rules: policy.Rules{Allow: []string{"run_command(make)"}}}
	f.update(func(tx store.Tx) error {
		now := time.Now().UTC()
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		scratch, err := scratchOf(tx, "u")
		if err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: scratch, Settings: loose, Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err = tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "how many files?"}})
		return err
	})
	f.run("th")
	child := f.view("th").Items[2].Child
	var th store.Thread
	if err := f.st.Read(context.Background(), func(r store.Reader) (err error) { th, err = r.Thread(child); return err }); err != nil {
		t.Fatal(err)
	}
	if th.Settings.ApprovalPolicy != loose.ApprovalPolicy || !slices.Equal(th.Settings.Rules.Allow, loose.Rules.Allow) {
		t.Errorf("the subagent's permission settings: %+v", th.Settings)
	}
}

func TestEndingATurnStopsItsSubagentsAndClosesItsCalls(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result {
		return tool.Result{Launch: &tool.Launch{Role: string(agent.GeneralSub), Task: "wait"}}
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if last := req.Messages[len(req.Messages)-1]; last.Role == llm.RoleTool {
			return reply("", llm.ToolCall{ID: "call_2", Name: agent.RunCommandTool, Arguments: `{"command":"make"}`})
		}
		return plannedLaunch()
	}
	f.ask("th", "go")
	f.run("th")
	v := f.view("th")
	child := v.Items[2].Child
	if child == "" || v.Waiting() != conversation.WaitApproval {
		t.Fatalf("launched %q, waiting %q, items %s", child, v.Waiting(), kinds(v))
	}
	f.update(func(tx store.Tx) error { return End(tx, "th", conversation.Interrupted, "interrupted by the user") })
	v = f.view("th")
	if ended := v.Turns[0].Ended; ended == nil || ended.Status != conversation.Interrupted {
		t.Fatalf("the turn %+v", v.Turns[0])
	}
	if got := kinds(v); got != "userMessage:completed,toolCall:completed,toolCall:completed,toolCall:declined,agentReport:failed" {
		t.Errorf("items %s", got)
	}
	if c := f.view(child); c.Turns[0].Ended == nil || c.Turns[0].Ended.Reason != stoppedWithParent {
		t.Errorf("the subagent's turn %+v", c.Turns[0])
	}
}

func TestASubagentReportsOnlyTheTurnItWasLaunchedFor(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result {
		return tool.Result{Launch: &tool.Launch{Role: string(agent.GeneralSub), Title: "count", Task: "count the files"}}
	})
	launched := false
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		switch {
		case !strings.Contains(req.Messages[0].Content, "You are Ollupi"):
			return answer("counted")
		case !launched:
			launched = true
			return plannedLaunch()
		}
		return answer("done")
	}
	f.ask("th", "how many files?")
	f.run("th")
	child := f.view("th").Items[2].Child
	f.run(child)
	f.run("th")
	before := kinds(f.view("th"))
	f.update(func(tx store.Tx) error {
		_, err := tx.Append(child,
			conversation.Entry{Turn: "t2", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.GeneralSub)}},
			conversation.Entry{Turn: "t2", Item: "m2", Body: conversation.UserMessage{Text: "count again"}})
		return err
	})
	f.run(child)
	if c := f.view(child); len(c.Turns) != 2 || c.Turns[1].Ended == nil || c.Turns[1].Ended.Status != conversation.Completed {
		t.Fatalf("the subagent's second turn %+v", c.Turns)
	}
	if after := kinds(f.view("th")); after != before {
		t.Errorf("the parent heard of the second turn: %s, was %s", after, before)
	}
}

func (f *fixture) tasks() []store.Runnable {
	f.t.Helper()
	var out []store.Runnable
	err := f.st.Read(context.Background(), func(r store.Reader) (err error) { out, err = r.Tasks(10, nil); return err })
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) background() string {
	f.t.Helper()
	f.ask("th", "what does a.txt say?")
	f.run("th")
	v := f.view("th")
	task := v.Items[1].Task
	queued := f.tasks()
	if task == "" || v.Items[1].Status != conversation.Done || len(queued) != 1 || queued[0].ID != task || queued[0].Thread != "th" {
		f.t.Fatalf("launched %q, queued %+v, items %s", task, queued, kinds(v))
	}
	return task
}

func backgroundRead(req llm.ChatRequest) llm.ChatResponse {
	last := req.Messages[len(req.Messages)-1]
	switch {
	case strings.Contains(last.Content, "run in the background: completed"):
		return answer("it says hello")
	case last.Role == llm.RoleTool:
		return answer("reading it in the background")
	}
	return reply("", llm.ToolCall{ID: "call_1", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt","background":true}`})
}

func TestABackgroundCallReportsToTheTurnThatLaunchedIt(t *testing.T) {
	var got tool.Call
	f := setup(t, func(c tool.Call) tool.Result { got = c; return tool.Result{Output: json.RawMessage(`"hello"`)} })
	f.m.answer = backgroundRead
	task := f.background()
	if v := f.view("th"); v.Waiting() != conversation.WaitReports || got.Tool != "" {
		t.Fatalf("waiting %q, ran %+v", v.Waiting(), got)
	}
	if err := f.r.Task(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	v := f.view("th")
	report := v.Items[len(v.Items)-1]
	if report.Kind != conversation.ItemReport || report.Task != task || string(report.Result.Output) != `"hello"` || !v.Runnable() || len(f.tasks()) != 0 {
		t.Fatalf("the report %+v, items %s", report, kinds(v))
	}
	if got.Tool != agent.ReadFileTool || got.Thread != "th" || got.Item != v.Items[1].ID || got.Arguments["path"] != "a.txt" {
		t.Errorf("the call %+v", got)
	}
	f.run("th")
	if v := f.view("th"); v.Status() != conversation.ThreadIdle || v.Items[len(v.Items)-1].Text != "it says hello" {
		t.Errorf("after the report: %s %s", v.Status(), kinds(v))
	}
}

func TestAReportDuringTheFinalAnswerIsHeardBeforeTheTurnEnds(t *testing.T) {
	f := setup(t, func(tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"stopped"`)} })
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		last := req.Messages[len(req.Messages)-1]
		switch {
		case strings.Contains(last.Content, "run in the background: completed"):
			return answer("the server stopped")
		case last.Role == llm.RoleTool:
			if err := f.r.Task(context.Background(), f.tasks()[0].ID); err != nil {
				t.Error(err)
			}
			return answer("the server is running")
		}
		return reply("", llm.ToolCall{ID: "call_1", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt","background":true}`})
	}
	f.ask("th", "start the server")
	f.run("th")
	v := f.view("th")
	if got := kinds(v); calls != 3 || got != "userMessage:completed,toolCall:completed,agentReport:completed,agentMessage:completed" ||
		v.Items[3].Text != "the server stopped" || v.Status() != conversation.ThreadIdle {
		t.Errorf("%d calls, %s, %s", calls, got, v.Status())
	}
}

// A response that calls tools goes on anyway, and the next request carries the
// report: dropping it would only pay for the same calls twice.
func TestAReportDuringAResponseWithToolCallsDropsNothing(t *testing.T) {
	f := setup(t, func(tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"hello"`)} })
	calls := 0
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		calls++
		switch calls {
		case 1:
			return reply("", llm.ToolCall{ID: "call_1", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt","background":true}`})
		case 2:
			if err := f.r.Task(context.Background(), f.tasks()[0].ID); err != nil {
				t.Error(err)
			}
			return reply("", llm.ToolCall{ID: "call_2", Name: agent.ReadFileTool, Arguments: `{"path":"b.txt"}`})
		}
		return answer("done")
	}
	f.ask("th", "read both")
	f.run("th")
	v := f.view("th")
	if got := kinds(v); calls != 3 || strings.Count(got, "toolCall:completed") != 2 || v.Status() != conversation.ThreadIdle {
		t.Errorf("%d calls, %s, %s", calls, got, v.Status())
	}
}

func TestATaskAnEarlierProcessStartedIsReportedCutOff(t *testing.T) {
	ran := false
	f := setup(t, func(c tool.Call) tool.Result { ran = true; return tool.Result{} })
	f.m.answer = backgroundRead
	task := f.background()
	f.update(func(tx store.Tx) error { return tx.StartTask(task, time.Now().UTC()) })
	if err := f.r.Task(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	v := f.view("th")
	if report := v.Items[len(v.Items)-1]; ran || report.Kind != conversation.ItemReport || report.Error != strandedTask {
		t.Errorf("ran %v, the report %+v", ran, report)
	}
}

func TestEndingATurnReportsItsTasks(t *testing.T) {
	f := setup(t, func(c tool.Call) tool.Result { return tool.Result{} })
	f.m.answer = backgroundRead
	task := f.background()
	f.update(func(tx store.Tx) error { return End(tx, "th", conversation.Interrupted, "interrupted by the user") })
	v := f.view("th")
	if got := kinds(v); got != "userMessage:completed,toolCall:completed,agentMessage:completed,agentReport:failed" || len(f.tasks()) != 0 {
		t.Fatalf("items %s, tasks %+v", got, f.tasks())
	}
	if report := v.Items[3]; report.Task != task || report.Error != stoppedWithParent || v.Turns[0].Ended == nil {
		t.Errorf("the report %+v, the turn %+v", report, v.Turns[0])
	}
}

func TestAWorkspaceGivesItsInstructionsAndHidesTheProvidersItTurnsOff(t *testing.T) {
	f := setup(t, nil)
	var system string
	var offered []string
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		system = req.Messages[0].Content
		for _, tl := range req.Tools {
			offered = append(offered, tl.Name)
		}
		return answer("noted")
	}
	now := time.Now().UTC()
	f.update(func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.Environment{ID: "here", Name: "This computer", Provider: "local"}); err != nil {
			return err
		}
		w := account.Workspace{ID: "w", Name: "plans", Environment: "here", Root: t.TempDir(), Instructions: "Answer in haiku.",
			Providers: account.Providers{Disabled: []string{agent.SubagentsProvider}}, Created: now, Updated: now}
		if err := tx.PutWorkspace("u", w); err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "w", Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "plan my week"}})
		return err
	})
	f.run("th")
	if !strings.Contains(system, "# WORKSPACE INSTRUCTIONS") || !strings.Contains(system, "Answer in haiku.") {
		t.Errorf("the system prompt %q", system)
	}
	if slices.Contains(offered, string(agent.GeneralSub)) || !slices.Contains(offered, agent.ReadFileTool) {
		t.Errorf("offered %q", offered)
	}
}

func TestDeltasSayWhereTheyGoInTheFinalText(t *testing.T) {
	f := setup(t, nil)
	f.m.stream = []llm.Delta{{Reasoning: "thinking "}, {Reasoning: "再想😀", Content: "Hi "}, {Content: "😀 there"}}
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		resp := answer("Hi 😀 there")
		resp.Message.ReasoningContent = "thinking 再想😀"
		return resp
	}
	built := map[string][]uint16{}
	f.st.Feed().Subscribe("u", func(e store.Event) {
		d := e.Delta
		if d == nil {
			return
		}
		if d.Offset != len(built[d.Item]) {
			t.Errorf("a delta of %s at %d, after %d units", d.Item, d.Offset, len(built[d.Item]))
		}
		built[d.Item] = append(built[d.Item], utf16.Encode([]rune(d.Text))...)
	})
	f.ask("th", "hi")
	f.run("th")
	for _, it := range f.view("th").Items {
		if it.Kind != conversation.ItemAgentMessage && it.Kind != conversation.ItemReasoning {
			continue
		}
		if got := string(utf16.Decode(built[it.ID])); got != it.Text {
			t.Errorf("the deltas of the %s build %q, not %q", it.Kind, got, it.Text)
		}
	}
}

// scratchOf is the scratch workspace of the user's first environment, where
// a conversation started in no workspace is.
func scratchOf(r store.Reader, user string) (string, error) {
	envs, err := r.Environments(user)
	if err != nil {
		return "", err
	}
	w, err := r.Scratch(user, envs[0].ID)
	return w.ID, err
}

type localWindowModels struct{ models }

func (localWindowModels) Limits(string, llm.Model) (llm.Limits, error) {
	return llm.Limits{Context: 65_536, Output: 16_384}, nil
}

func TestPartialCheckpointsResumeTheSameRunningTurn(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "summarize the notes")
	f.r.models = localWindowModels{models{f.m}}
	f.update(func(tx store.Tx) error {
		settings, err := tx.Settings("u")
		if err != nil {
			return err
		}
		settings.Memory = true
		if err := tx.SetSettings("u", settings); err != nil {
			return err
		}
		th, err := tx.Thread("th")
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := tx.PutMemory(memory.Memory{ID: "pref", User: "u", Place: memory.GlobalPlace, Origin: th.Workspace,
			Topic: "language", Kind: memory.Preference, Profile: true, Text: "Answers in Chinese.", Status: memory.Active, Created: now, Updated: now}); err != nil {
			return err
		}
		var entries []conversation.Entry
		for i := range 16 {
			id := strconv.Itoa(i)
			entries = append(entries, conversation.Entry{Turn: "t1", Item: "note-" + id, Body: conversation.UserMessage{Text: "note " + id + " " + strings.Repeat("乙", 3500)}})
		}
		_, err = tx.Append("th", entries...)
		return err
	})
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		if calls > 18 {
			t.Fatal("runner did not exit compaction")
		}
		if strings.Contains(req.Messages[0].Content, "handoff summaries") {
			if req.InputTokens > 19_660 {
				t.Fatalf("oversized summary: %d", req.InputTokens)
			}
			return answer("the earlier notes")
		}
		if req.InputTokens > 49_152 {
			t.Fatalf("oversized ordinary request: %d", req.InputTokens)
		}
		if !strings.Contains(req.Messages[1].Content, "Answers in Chinese.") {
			t.Fatal("lost memory after checkpoints")
		}
		return answer("done")
	}
	f.run("th")
	v := f.view("th")
	var last int64
	count, recalls := 0, 0
	for _, item := range v.Items {
		if item.Kind == conversation.ItemMemory {
			recalls++
		}
		if item.Kind == conversation.ItemCompaction {
			if item.ThroughSeq <= last {
				t.Fatalf("non-advancing persisted checkpoint %d after %d", item.ThroughSeq, last)
			}
			last = item.ThroughSeq
			count++
		}
	}
	if recalls != 1 {
		t.Fatalf("persisted the same memory %d times", recalls)
	}
	if count < 2 || len(v.Turns) != 1 || v.Turns[0].Ended == nil || v.Turns[0].Ended.Status != conversation.Completed {
		t.Fatalf("%d checkpoints, turns %+v", count, v.Turns)
	}
}

func TestInputArrivingDuringCompactionReachesAgent(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "initial request")
	f.r.models = localWindowModels{models{f.m}}
	f.update(func(tx store.Tx) error {
		var entries []conversation.Entry
		for i := range 12 {
			entries = append(entries, conversation.Entry{Turn: "t1", Item: "note-" + strconv.Itoa(i), Body: conversation.UserMessage{Text: strings.Repeat("乙", 3_500)}})
		}
		_, err := tx.Append("th", entries...)
		return err
	})
	var agentCalls, checkpoints int
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if strings.Contains(req.Messages[0].Content, "handoff summaries") {
			checkpoints++
			if checkpoints > 1 || len(req.Tools) != 0 || req.InputTokens > 19_660 {
				t.Fatalf("unexpected summary %d with %d tokens", checkpoints, req.InputTokens)
			}
			f.append("th", conversation.Entry{Turn: "t1", Item: "steer", Body: conversation.UserMessage{Text: "new instruction during compaction"}})
			return answer("progress so far")
		}
		agentCalls++
		if !strings.Contains(req.Messages[len(req.Messages)-1].Content, "new instruction during compaction") {
			t.Fatal("missed steering while summarizing")
		}
		return answer("done")
	}
	f.run("th")
	v := f.view("th")
	if checkpoints != 1 || agentCalls != 1 || v.Turns[0].Ended == nil || v.Turns[0].Ended.Status != conversation.Completed {
		t.Fatalf("checkpoints=%d agent calls=%d turns=%+v", checkpoints, agentCalls, v.Turns)
	}
}

func TestMemoryDoesNotLeakIntoANewRequestOrPastCompaction(t *testing.T) {
	for _, checkpoint := range []bool{false, true} {
		f := setup(t, nil)
		f.ask("th", "web")
		f.append("th", conversation.Entry{Turn: "t1", Item: "old", Body: conversation.Recalled{Text: "old preference", Memories: []conversation.MemoryRef{{ID: "old", Scope: "global", Text: "old preference"}}}})
		var body conversation.Body = conversation.UserMessage{Text: "SwiftUI"}
		if checkpoint {
			body = conversation.Compacted{Summary: "new checkpoint", ThroughSeq: 2}
		}
		f.append("th", conversation.Entry{Turn: "t1", Item: "next", Body: body})
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "old preference") {
					t.Fatalf("stale memory after checkpoint=%v", checkpoint)
				}
			}
			return answer("done")
		}
		f.run("th")
	}
}

func TestSkillDiscoveryActivationAndReadInOneTurn(t *testing.T) {
	f := setup(t, nil)
	box, err := harnessbox.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { box.Close() })
	provider := skills.New(f.st, func(context.Context, string, string) (sandbox.Box, error) { return box, nil })
	f.r.tools = func(ctx context.Context, _ string) (tool.Set, error) { return kit.New(ctx, nil, provider) }
	f.ask("th", "Check a document.")
	f.update(func(tx store.Tx) error {
		return tx.PutSkill("u", skill.Package{Name: "word", Roles: []string{string(agent.FullMain)}, ShortDescription: "Review Word files", Description: "Check documents.",
			Instructions: "Read the schema.", Files: []skill.File{{Path: "word.xsd", Body: []byte("示例数据")}}})
	})
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		switch calls {
		case 1:
			system := req.Messages[0].Content
			if !strings.Contains(system, "# AVAILABLE SKILLS\n- word: Review Word files\nSearch "+agent.ListSkillsTool) ||
				strings.Contains(system, "Check documents.") || strings.Contains(system, "word.xsd") || strings.Contains(system, "Read the schema.") {
				t.Error("expected the name, short description and search hint at discovery")
			}
			return reply("", llm.ToolCall{ID: "list", Name: agent.ListSkillsTool, Arguments: `{"query":"WORD","limit":1}`})
		case 2:
			return reply("", llm.ToolCall{ID: "activate", Name: "activate_skill", Arguments: `{"name":"word"}`},
				llm.ToolCall{ID: "read", Name: agent.ReadSkillResourceTool, Arguments: `{"skill":"word","path":"word.xsd","limit_runes":2}`})
		}
		return answer("done")
	}
	f.run("th")
	v := f.view("th")
	if len(v.Items) != 5 || calls != 3 {
		t.Fatalf("items %s calls %d", kinds(v), calls)
	}
	list, activate, read := v.Items[1].Result, v.Items[2].Result, v.Items[3].Result
	if list == nil || !strings.Contains(string(list.Output), "Check documents.") || strings.Contains(string(list.Output), "word.xsd") {
		t.Fatalf("list: %+v", list)
	}
	if activate == nil || len(activate.Artifacts) != 1 || !strings.Contains(string(activate.Output), "word.xsd") || strings.Contains(string(activate.Output), "示例数据") {
		t.Fatalf("activation: %+v", activate)
	}
	var page skill.ResourcePage
	if read == nil || json.Unmarshal(read.Output, &page) != nil || page.Text != "示例" || page.NextOffsetRunes != 2 || page.EOF {
		t.Fatalf("read: %+v", read)
	}
}
