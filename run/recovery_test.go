package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/workspace"
	"github.com/ollupi/ollupi/tool/kit"
)

func limited(text string, calls ...llm.ToolCall) llm.ChatResponse {
	resp := reply(text, calls...)
	resp.FinishReason = "length"
	resp.Usage = llm.Usage{PromptTokens: 100, CompletionTokens: 7}
	return resp
}

type provider struct{ client llm.Client }

func (p provider) Client(string, llm.Model) (llm.Client, error)     { return p.client, nil }
func (p provider) Limits(_ string, m llm.Model) (llm.Limits, error) { return p.client.Limits(m.Name) }

func TestRecoveryStream(t *testing.T) {
	for _, reason := range []string{"stop", "length", "MAX_TOKENS", "max_output_tokens", "max_completion_tokens", ""} {
		t.Run("finish="+reason, func(t *testing.T) {
			f := setup(t, nil)
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					http.NotFound(w, r)
					return
				}
				n := calls.Add(1)
				var body struct {
					Messages []map[string]any `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				text, finish := "hello 🌎", reason
				if n > 1 {
					if len(body.Messages) != 4 || body.Messages[2]["content"] != text || body.Messages[3]["role"] != "user" {
						t.Errorf("bad continuation messages: %d", len(body.Messages))
					}
					text, finish = text+"!", "stop"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":%q}]}\n\n", text, finish)
				fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":19,\"completion_tokens\":3,\"completion_tokens_details\":{\"reasoning_tokens\":2}}}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()
			f.r.models = provider{llm.NewOpenAI(srv.URL, "test", 1, map[string]llm.Limits{"m": limits})}
			var deltas []store.Delta
			sub := f.st.Feed().Subscribe("u", func(e store.Event) {
				if e.Delta != nil {
					deltas = append(deltas, *e.Delta)
				}
			})
			defer sub.Close()
			f.ask("th", "greet")
			err := f.r.Run(t.Context(), "th")
			v := f.view("th")
			if reason == "" {
				if err == nil || !strings.Contains(err.Error(), "stream ended") || calls.Load() != 1 || v.Turns[0].Usage.OutputTokens != 3 || v.Items[1].Kind != conversation.ItemError {
					t.Fatalf("EOF: %v, %+v", err, v.Turns[0])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, n := "hello 🌎", 1
			if reason != "stop" {
				want += "!"
				n = 2
				if cut := v.Responses[0].Truncated; cut == nil || cut.RequestedOutput != limits.Output || cut.ReasoningTokens != 2 {
					t.Fatalf("missing provider diagnostics: %+v", cut)
				}
				if len(v.Responses) != 2 || !v.Responses[1].Recovery || len(deltas) != 2 || deltas[1].Text != "!" || deltas[1].Offset != 8 || deltas[0].Item != deltas[1].Item {
					t.Fatalf("events %+v, deltas %+v", v.Responses, deltas)
				}
			}
			if calls.Load() != int32(n) || len(v.Items) != 2 || v.Items[1].Text != want || v.Turns[0].Usage.InputTokens != int64(n*19) || v.Turns[0].Usage.OutputTokens != int64(n*3) {
				t.Fatalf("calls %d, turn %+v, items %+v", calls.Load(), v.Turns[0], v.Items)
			}
		})
	}
}

func TestRecoveryWithoutVisibleOutput(t *testing.T) {
	for _, thought := range []string{"", "private"} {
		f := setup(t, nil)
		n := 0
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			n++
			if n == 1 {
				resp := limited("")
				resp.Message.ReasoningContent = thought
				resp.Message.Native = []byte("private")
				return resp
			}
			for _, m := range req.Messages {
				if m.ReasoningContent != "" || len(m.Native) > 0 || m.Role == llm.RoleAssistant {
					t.Fatal("empty or private message replayed")
				}
			}
			if hint := req.Messages[len(req.Messages)-1].Content; !strings.HasPrefix(hint, "[runtime] Output limit reached.") || strings.Contains(hint, "deliberation") {
				t.Fatalf("unexpected recovery guidance: %s", hint)
			}
			return answer("done")
		}
		f.ask("th", "go")
		f.run("th")
		v := f.view("th")
		if n != 2 || len(v.Items) != 2 || v.Items[1].Text != "done" || len(v.Responses[0].Native) > 0 {
			t.Fatalf("unexpected replay %+v", v)
		}
	}
}

func recoveryWorkspace(t *testing.T) (*fixture, string) {
	t.Helper()
	dir := t.TempDir()
	box, err := harnessbox.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(workspace.Options{Boxes: sandbox.Fixed(box)})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := kit.New(t.Context(), nil, ws)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	f.r.tools = func(context.Context, string) (tool.Set, error) { return reg, nil }
	f.r.deployment.ApprovalPolicy = string(policy.Never)
	return f, dir
}

func TestRecoveryRealFileEdits(t *testing.T) {
	f, dir := recoveryWorkspace(t)
	prefix := strings.Repeat("// section\n", 500) + "start"
	raw, _ := json.Marshal(workspace.WriteFile{Path: "example", Content: prefix})
	write := llm.ToolCall{ID: "create", Name: agent.WriteFileTool, Arguments: string(raw)}
	edit := llm.ToolCall{ID: "edit", Name: agent.EditFileTool, Arguments: `{"path":"example","edits":[{"old_text":"start","new_text":"start end"}]}`}
	n := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		n++
		switch n {
		case 1:
			return reply("", write)
		case 2:
			return limited("", llm.ToolCall{ID: "unsafe", Name: agent.WriteFileTool, Arguments: `{"path":"bad","content":"oops"}`}, llm.ToolCall{Name: agent.EditFileTool, Arguments: `{"edits":[`})
		case 3:
			if !strings.Contains(req.Messages[len(req.Messages)-1].Content, "No call") {
				t.Fatal("missing batch guidance")
			}
			for _, m := range req.Messages {
				for _, c := range m.ToolCalls {
					if c.ID != "create" {
						t.Fatal("interrupted batch replayed")
					}
				}
			}
			return reply("", llm.ToolCall{ID: "read", Name: agent.ReadFileTool, Arguments: `{"path":"example"}`})
		case 4:
			write.ID = "again"
			duplicate := edit
			duplicate.ID = "duplicate"
			return reply("", write, edit, duplicate)
		}
		return answer("done")
	}
	f.ask("th", "build in sections")
	f.run("th")
	v := f.view("th")
	data, err := os.ReadFile(filepath.Join(dir, "example"))
	if err != nil || string(data) != prefix+" end" || n != 5 {
		t.Fatalf("file length %d, %v, items %s", len(data), err, kinds(v))
	}
	if _, err := os.Stat(filepath.Join(dir, "bad")); !os.IsNotExist(err) {
		t.Fatal("batch prefix ran")
	}
	if len(v.Items) != 7 || !strings.Contains(v.Items[3].Error, "duplicate") || !strings.Contains(v.Items[5].Error, "duplicate") || v.Items[2].Status != conversation.Done {
		t.Fatalf("items %s", kinds(v))
	}
}

func TestRecoveryAllowsRecheckingAnEditedFile(t *testing.T) {
	check := func(id string) llm.ChatResponse {
		return reply("", llm.ToolCall{ID: id, Name: agent.RunCommandTool, Arguments: `{"program":"grep","args":["-q","good","value"]}`})
	}
	edit := reply("", llm.ToolCall{ID: "fix", Name: agent.EditFileTool,
		Arguments: `{"path":"value","edits":[{"old_text":"bad","new_text":"good"}]}`})
	tools := limited("", llm.ToolCall{ID: "partial", Name: agent.EditFileTool, Arguments: `{"path":`})
	reasoning := limited("")
	reasoning.Usage.ReasoningTokens = 7
	for name, steps := range map[string][]llm.ChatResponse{
		"reasoning":          {check("before"), reasoning, edit},
		"tools":              {check("before"), tools, edit},
		"before first check": {tools, check("before"), edit},
		"after fix":          {check("before"), edit, reasoning},
	} {
		t.Run(name, func(t *testing.T) {
			f, dir := recoveryWorkspace(t)
			if err := os.WriteFile(filepath.Join(dir, "value"), []byte("bad"), 0600); err != nil {
				t.Fatal(err)
			}
			steps = append(steps, check("after"), answer("done"))
			n := 0
			f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
				if req.Recovery && strings.Contains(req.Messages[len(req.Messages)-1].Content, "Never repeat") {
					t.Error("recovery guidance forbids rechecking changed inputs")
				}
				n++
				return steps[n-1]
			}
			f.ask("th", "Fix value and check it again")
			f.run("th")
			v := f.view("th")
			var exits []int
			for _, it := range v.Items {
				if it.Call == nil || it.Call.Tool != agent.RunCommandTool {
					continue
				}
				if it.Status != conversation.Done || it.Result == nil {
					t.Fatalf("check did not run: %s", it.Error)
				}
				var result workspace.CommandOutput
				if err := json.Unmarshal(it.Result.Output, &result); err != nil {
					t.Fatal(err)
				}
				exits = append(exits, result.ExitCode)
			}
			if len(exits) != 2 || exits[0] != 1 || exits[1] != 0 {
				t.Fatalf("check exit codes %v, want [1 0]", exits)
			}
		})
	}
}

func TestRecoveryDoesNotReplayCommandsWhileResuming(t *testing.T) {
	f, dir := recoveryWorkspace(t)
	appendOnce := func(id string) llm.ToolCall {
		return llm.ToolCall{ID: id, Name: agent.RunCommandTool, Arguments: `{"program":"sh","args":["-c","echo once >> log"]}`}
	}
	cut := limited("", llm.ToolCall{ID: "partial", Name: agent.EditFileTool, Arguments: `{"path":`})
	edit := llm.ToolCall{ID: "edit", Name: agent.EditFileTool, Arguments: `{"path":"log","edits":[{"old_text":"once","new_text":"done"}]}`}
	steps := []llm.ChatResponse{
		reply("", appendOnce("first")),
		cut,
		reply("", llm.ToolCall{ID: "inspect", Name: agent.ReadFileTool, Arguments: `{"path":"log"}`}),
		reply("", llm.ToolCall{ID: "failed", Name: agent.EditFileTool, Arguments: `{"path":"missing","edits":[{"old_text":"a","new_text":"b"}]}`}),
		reply("", edit, appendOnce("replay")),
		cut,
		reply("", appendOnce("again")),
		answer("done"),
	}
	n := 0
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { n++; return steps[n-1] }
	f.ask("th", "Append once and edit the log")
	f.run("th")
	data, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil || string(data) != "done\n" {
		t.Fatalf("unexpected log %q, %v", data, err)
	}
	v := f.view("th")
	if len(v.Items) != 8 || v.Items[3].Status != conversation.Errored ||
		!strings.Contains(v.Items[5].Error, "duplicate") || !strings.Contains(v.Items[6].Error, "duplicate") {
		t.Fatalf("unexpected recovery history: %s", kinds(v))
	}
}

func TestRecoveryCommandOnce(t *testing.T) {
	var invocations int
	f := setup(t, func(c tool.Call) tool.Result {
		invocations++
		return tool.Result{Output: json.RawMessage(`"ok"`)}
	})
	f.r.deployment.ApprovalPolicy = string(policy.Never)
	n := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		n++
		switch n {
		case 1:
			return reply("", llm.ToolCall{ID: "a", Name: agent.RunCommandTool, Arguments: `{"program":"process","args":["once"]}`})
		case 2:
			return limited("", llm.ToolCall{ID: "b", Name: agent.RunCommandTool, Arguments: `{"program":`})
		case 3:
			return reply("", llm.ToolCall{ID: "c", Name: agent.RunCommandTool, Arguments: `{ "args": ["once"], "timeout_sec": 10, "program":"process"}`})
		default:
			return answer("done")
		}
	}
	f.ask("th", "run once")
	f.run("th")
	if invocations != 1 || n != 4 || !strings.Contains(f.view("th").Items[2].Error, "duplicate") {
		t.Fatalf("invocations %d after %d responses", invocations, n)
	}
}

func TestRecoveryStops(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		calls      int
		text       func(int) string
	}{
		{"consecutive", "consecutive recovery limit", maxConsecutiveRecoveries + 1, func(n int) string { return fmt.Sprintf("section %d\n", n) }},
		{"empty", "no progress", 2, func(int) string { return "" }},
		{"echo", "repeated output", 2, func(int) string { return "same" }},
		{"context", "fixed context", 1, func(int) string { return strings.Repeat("x", 800_000) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, nil)
			n := 0
			f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
				n++
				if n > tc.calls {
					t.Fatal("unbounded retry")
				}
				return limited(tc.text(n))
			}
			f.ask("th", "go")
			err := f.r.Run(t.Context(), "th")
			v := f.view("th")
			if err == nil || !strings.Contains(err.Error(), tc.want) || n != tc.calls || v.Answered("t1") || v.Turns[0].Usage.OutputTokens != int64(n*7) || v.Items[len(v.Items)-1].Kind != conversation.ItemError {
				t.Fatalf("%v, calls %d, items %s", err, n, kinds(v))
			}
			if tc.name != "empty" && !strings.HasPrefix(v.Items[1].Text, tc.text(1)) {
				t.Fatal("lost partial answer")
			}
		})
	}
}

type blockingModel struct {
	*model
	calls  int
	cancel context.CancelFunc
}

func (m *blockingModel) Chat(ctx context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	m.calls++
	if m.calls == 1 {
		return limited("partial"), nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	<-ctx.Done()
	return llm.ChatResponse{Usage: llm.Usage{CompletionTokens: 4}}, ctx.Err()
}

func TestRecoveryCancellation(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		f := setup(t, nil)
		m := &blockingModel{model: f.m}
		want := context.DeadlineExceeded
		if !timeout {
			m.cancel = cancel
			want = context.Canceled
		}
		f.r.models = provider{m}
		f.ask("th", "go")
		err := f.r.Run(ctx, "th")
		cancel()
		v := f.view("th")
		if !errors.Is(err, want) || m.calls != 2 || v.Turns[0].Usage.OutputTokens != 11 || v.Answered("t1") {
			t.Fatalf("err %v, calls %d, usage %+v", err, m.calls, v.Turns[0].Usage)
		}
	}
}

func TestRecoveryTurnBudget(t *testing.T) {
	for _, budget := range []string{"calls", "tokens", "unreported"} {
		f := setup(t, func(tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`"ok"`)} })
		f.ask("th", "go")
		n := 0
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			n++
			if n%2 == 1 {
				return limited("")
			}
			if n > maxTurnRecoveries*2 {
				t.Fatal("unbounded recovery")
			}
			resp := reply("", llm.ToolCall{ID: fmt.Sprint(n), Name: agent.ReadFileTool, Arguments: fmt.Sprintf(`{"path":"%d"}`, n)})
			if budget == "calls" {
				resp.Usage.CompletionTokens = 1
			}
			if budget == "tokens" {
				if n == 10 && req.OutputLimit != 4 {
					t.Fatalf("remaining output %d", req.OutputLimit)
				}
				resp.Usage.CompletionTokens = int64(min(limits.Output-1, req.OutputLimit))
			}
			return resp
		}
		err := f.r.Run(t.Context(), "th")
		want, attempts := "turn recovery limit", maxTurnRecoveries
		if budget == "unreported" {
			want, attempts = "token budget", recoveryOutputWindows
			if f.view("th").Turns[0].Usage.OutputTokens != int64((attempts+1)*7) {
				t.Fatal("missing usage became billed usage")
			}
		}
		if budget == "tokens" {
			want, attempts = "token budget", 5
		}
		if err == nil || !strings.Contains(err.Error(), want) || n != 2*attempts+1 {
			t.Fatalf("calls %d, %v", n, err)
		}
	}
}

func TestRecoveryAfterRestartKeepsToolStopWithoutExposingDeadline(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "finish")
	f.update(func(tx store.Tx) error {
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Item: "notice", Body: conversation.Notice{Text: "Tool use stopped."}},
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "first", Truncated: &conversation.Truncation{Item: "msg", Kind: "text", Text: "one "}}})
		return err
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		last := req.Messages[len(req.Messages)-1]
		if req.ToolChoice != llm.ToolChoiceNone || !strings.Contains(last.Content, "without tools") || strings.Contains(last.Content, "left in this run") || strings.Contains(last.Content, "further retries") || req.Messages[len(req.Messages)-2].Content != "one " {
			t.Fatalf("bad recovery %s", last.Content)
		}
		return answer("two")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := f.r.Run(ctx, "th"); err != nil {
		t.Fatal(err)
	}
	v := f.view("th")
	if len(v.Items) != 3 || v.Items[2].Text != "one two" || v.Items[2].ID != "msg" || !v.Responses[1].Recovery {
		t.Fatalf("lost progress: %+v", v.Items)
	}
}

func TestRecoverySupersededByNewInput(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "start")
	n := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		n++
		switch n {
		case 1:
			return limited("old answer")
		case 2:
			f.update(func(tx store.Tx) error {
				_, err := tx.Append("th", conversation.Entry{Turn: "t1", Item: "new", Body: conversation.UserMessage{Text: "change direction"}})
				return err
			})
			return reply("", llm.ToolCall{ID: "stale", Name: agent.ReadFileTool, Arguments: "{}"})
		}
		if req.OutputLimit > 0 || len(req.Messages) != 3 || !strings.Contains(req.Messages[2].Content, "change direction") {
			t.Fatal("stale request replayed")
		}
		return answer("new answer")
	}
	f.run("th")
	v := f.view("th")
	if n != 3 || len(v.Items) != 3 || v.Items[2].Text != "new answer" {
		t.Fatalf("items %+v", v.Items)
	}
}

func TestRecoveryInlineCode(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "show the full source")
	prefix := "~~~\n" + strings.Repeat("    statement\n", 300)
	seam := "    last_statement()\n"
	n := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		n++
		switch n {
		case 1:
			return limited(prefix + seam)
		case 2:
			return limited(seam + "    next_statement()\n")
		default:
			if len(req.Messages) != 4 || req.Messages[2].Content != prefix+seam+"    next_statement()\n" {
				t.Fatal("duplicated seam or recovery messages")
			}
			return answer("~~~")
		}
	}
	f.run("th")
	v := f.view("th")
	if len(v.Items) != 2 || v.Items[1].Text != prefix+seam+"    next_statement()\n~~~" {
		t.Fatal("damaged source")
	}
}

func TestACutOffBatchIsToldToSaveALargeFileInSections(t *testing.T) {
	for kind, want := range map[string]bool{"tools": true, "text": false, "reasoning": false} {
		messages := recovery{kind: kind}.tail(false)
		if got := strings.Contains(messages[len(messages)-1].Content, "one section per call"); got != want {
			t.Errorf("after a cut-off %s response: %v, want %v", kind, got, want)
		}
	}
}

func TestReasoningOnlyRecovery(t *testing.T) {
	for _, success := range []bool{true, false} {
		f := setup(t, nil)
		n := 0
		f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
			n++
			if n > 2 {
				t.Fatal("unbounded reasoning retry")
			}
			if req.Recovery != (n > 1) {
				t.Fatalf("unexpected recovery flags on call %d", n)
			}
			if n == 2 {
				if req.OutputLimit != limits.Output || strings.Contains(req.Messages[len(req.Messages)-1].Content, "deliberation") {
					t.Fatalf("unexpected reasoning intervention: %d", req.OutputLimit)
				}
				if success {
					return answer("done")
				}
			}
			resp := limited("")
			// A provider may report usage without exposing reasoning deltas.
			resp.Usage.ReasoningTokens = 7
			return resp
		}
		f.ask("th", "go")
		err := f.r.Run(t.Context(), "th")
		if n != 2 || (err == nil) != success || !success && !strings.Contains(err.Error(), "no progress") {
			t.Fatalf("calls=%d err=%v", n, err)
		}
	}
}
