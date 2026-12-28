package run

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/tool"
)

func TestAcceptanceReview(t *testing.T) {
	call := func(id, name, result string) conversation.Item {
		return conversation.Item{Turn: "t", Response: id, Kind: conversation.ItemToolCall, Status: conversation.Done,
			Call:   &conversation.ToolCall{Server: agent.WorkspaceProvider, Tool: name},
			Result: &conversation.Result{Output: json.RawMessage(result)}}
	}
	plan := call("p", agent.PlanTool, `"Plan updated"`)
	plan.Call.Server = agent.PlanProvider
	plan.Call.Arguments = `{"plan":[{"step":"secret","status":"completed"},{"step":"B","status":"pending"}]}`
	shorter := call("q", agent.PlanTool, `"Plan updated"`)
	shorter.Call.Server = agent.PlanProvider
	shorter.Call.Arguments = `{"plan":[{"step":"secret","status":"completed"}]}`
	edit := call("a", agent.EditFileTool, `{"path":"secret"}`)
	write := call("b", agent.WriteFileTool, `{"path":"b"}`)
	check := call("c", agent.RunCommandTool, `{"exit_code":0,"stdout":"secret"}`)
	failed := call("d", agent.RunCommandTool, `{"exit_code":1}`)
	interrupted := call("i", agent.RunCommandTool, `{"exit_code":130,"signal":"SIGINT"}`)
	recheck := call("r", agent.RunCommandTool, `{"exit_code":0}`)
	other := call("e", agent.WriteFileTool, `{"path":"e"}`)
	other.Call.Server = "other"
	declined := write
	declined.Response, declined.Status = "declined", conversation.Declined
	bg := check
	bg.Task = "background"
	steer := conversation.Item{Kind: conversation.ItemUserMessage, Turn: "t"}
	verify := call("v", string(agent.VerifySub), `{}`)
	verify.Call.Server = agent.SubagentsProvider
	verify.ID, verify.Child = "launch", "verifier"
	report := conversation.Item{Turn: "t", Kind: conversation.ItemReport, Launch: verify.ID, Child: verify.Child, Status: conversation.Done, Text: "secret"}
	broken := report
	broken.Status = conversation.Errored
	unrelated := broken
	unrelated.Launch = "another"
	second := verify
	second.ID, second.Child = "second", "other-verifier"
	success := report
	success.Launch, success.Child = second.ID, second.Child
	fix := call("fix", agent.EditFileTool, `{"path":"b"}`)
	verifier := prompt.Tool{Provider: agent.SubagentsProvider, Name: string(agent.VerifySub)}
	for _, tc := range []struct {
		name  string
		items []conversation.Item
		want  string
	}{
		{"simple", []conversation.Item{edit, check}, ""},
		{"plan only", []conversation.Item{plan, check}, ""},
		{"planned edit", []conversation.Item{plan, edit}, "external caller"},
		{"open plan", []conversation.Item{plan, edit, check}, "Open plan steps: 1"},
		{"dropped criterion", []conversation.Item{plan, edit, shorter, check}, "renamed or removed"},
		{"same file", []conversation.Item{edit, call("z", agent.WriteFileTool, `{"path":"secret"}`), check}, ""},
		{"failed command", []conversation.Item{edit, write, failed}, "actual exit status"},
		{"interrupted command", []conversation.Item{edit, write, interrupted}, "actual exit status"},
		{"signal without exit code", []conversation.Item{edit, write, call("d", agent.RunCommandTool, `{"signal":"SIGTERM"}`)}, "actual exit status"},
		{"failed only once", []conversation.Item{edit, write, interrupted, failed}, ""},
		{"failure after success", []conversation.Item{edit, write, check, failed}, "actual exit status"},
		{"failure and recovery only once", []conversation.Item{edit, write, failed, check, recheck}, ""},
		{"failure in same batch", []conversation.Item{edit, write, check, call("c", agent.RunCommandTool, `{"exit_code":1}`)}, "actual exit status"},
		{"failed then fixed", []conversation.Item{edit, write, failed, recheck}, "criterion"},
		{"in progress", []conversation.Item{edit, write, bg}, ""},
		{"missing exit", []conversation.Item{edit, write, call("d", agent.RunCommandTool, `{}`)}, ""},
		{"timeout", []conversation.Item{edit, write, call("d", agent.RunCommandTool, `{"exit_code":0,"timed_out_after_sec":5}`)}, "actual exit status"},
		{"not repeated", []conversation.Item{edit, write, check, recheck}, ""},
		{"user steered", []conversation.Item{edit, write, steer, check}, ""},
		{"unrelated provider", []conversation.Item{edit, other, check}, ""},
		{"declined", []conversation.Item{edit, declined, check}, ""},
		{"already delegated", []conversation.Item{edit, write, verify, check}, ""},
		{"successful verification", []conversation.Item{verify, report}, ""},
		{"failed verification", []conversation.Item{verify, broken}, "incomplete"},
		{"failure followed by another verdict", []conversation.Item{verify, second, broken, success}, "incomplete"},
		{"unrelated failure", []conversation.Item{verify, report, unrelated}, ""},
		{"failure already handled", []conversation.Item{verify, broken, check}, ""},
		{"verify before steer", []conversation.Item{verify, steer, broken}, ""},
		{"recheck after steer", []conversation.Item{verify, steer, edit, write, check}, "criterion"},
		{"failure while verifying", []conversation.Item{edit, write, verify, failed}, "actual exit status"},
		{"edit during verification", []conversation.Item{verify, fix}, ""},
		{"edit after verification", []conversation.Item{verify, report, fix}, ""},
		{"edit after check", []conversation.Item{edit, write, check, fix}, ""},
		{"failure after edit", []conversation.Item{edit, write, check, fix, failed}, "actual exit status"},
		{"edit after recovery", []conversation.Item{edit, write, failed, check, fix}, ""},
		{"decline after check", []conversation.Item{edit, write, check, declined}, ""},
		{"prior turn", []conversation.Item{{Turn: "old", Kind: edit.Kind, Call: edit.Call, Result: edit.Result, Status: edit.Status}, write, check}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := step{items: tc.items, role: agent.Role{Name: agent.FullMain}, turn: conversation.Turn{ID: "t"}}
			got := s.acceptanceReminder()
			if (tc.want == "" && got != "") || !strings.Contains(got, tc.want) || strings.Contains(got, "queued") || strings.Contains(got, "secret") || strings.Contains(got, verifier.Name) {
				t.Fatalf("wanted %q without tool data or hidden tools, got %q", tc.want, got)
			}
		})
	}
	for _, name := range agent.Names {
		s := step{items: []conversation.Item{edit, write, check}, role: agent.Role{Name: name}, turn: conversation.Turn{ID: "t"}}
		for _, deferred := range []bool{false, true} {
			if deferred {
				s.sent = nil
				s.deferred = []prompt.Tool{verifier}
			} else {
				s.sent = []prompt.Tool{verifier}
			}
			want := name == agent.FullMain || name == agent.CompactMain
			if got := s.acceptanceReminder(); strings.Contains(got, "criterion by criterion") != want || strings.Contains(got, verifier.Name) || !want && got != "" {
				t.Errorf("role %s deferred %v: %q", name, deferred, got)
			}
		}
	}
}

func TestAcceptanceReviewAfterResume(t *testing.T) {
	f := setup(t, func(tool.Call) tool.Result { return tool.Result{Output: json.RawMessage(`{"exit_code":0}`)} })
	f.r.deployment.ApprovalPolicy = string(policy.Never)
	f.ask("th", "change two files")
	for _, id := range []string{"a", "b"} {
		f.append("th",
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: id}},
			conversation.Entry{Turn: "t1", Item: id, Body: conversation.ToolCall{Response: id, Call: id, Server: agent.WorkspaceProvider, Tool: agent.WriteFileTool, Arguments: `{"path":"` + id + `"}`}},
			conversation.Entry{Turn: "t1", Item: id, Body: conversation.ToolResult{Output: json.RawMessage(`{"path":"` + id + `"}`)}},
		)
	}
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		last := req.Messages[len(req.Messages)-1]
		if strings.Contains(last.Content, "criterion by criterion") != (calls == 2) {
			t.Fatalf("call %d: %s", calls, last.Content)
		}
		switch calls {
		case 1:
			return reply("", llm.ToolCall{ID: "check", Name: agent.RunCommandTool, Arguments: `{"command":"test"}`})
		case 2:
			return reply("", llm.ToolCall{ID: "confirm", Name: agent.ReadFileTool, Arguments: `{"path":"a"}`})
		}
		return answer("done")
	}
	f.run("th")
	if calls != 3 || len(f.view("th").Items) != 6 {
		t.Fatalf("extra call or durable reminder: %d %s", calls, kinds(f.view("th")))
	}
}

func TestAsyncSignatureReview(t *testing.T) {
	request := conversation.Item{Kind: conversation.ItemUserMessage, Turn: "t", Text: "Implement async private_name(x) exactly."}
	write := func(path, content string) conversation.Item {
		args, _ := json.Marshal(map[string]string{"content": content})
		output, _ := json.Marshal(map[string]string{"path": path})
		return conversation.Item{Turn: "t", Response: "a", Kind: conversation.ItemToolCall, Status: conversation.Done,
			Call:   &conversation.ToolCall{Server: agent.WorkspaceProvider, Tool: agent.WriteFileTool, Arguments: string(args)},
			Result: &conversation.Result{Output: output}}
	}
	plain := write("lib.py", "def private_name(x):\n  pass")
	declined := plain
	declined.Status = conversation.Declined
	js := write("lib.ts", "export default function private_name(x) {}")
	edit := write("lib.py", "")
	edit.Call.Tool = agent.EditFileTool
	edit.Result.Output = json.RawMessage(`{"path":"lib.py","diff":"-async def private_name():\n+def private_name():\n"}`)
	fixed := edit
	fixed.Result = &conversation.Result{Output: json.RawMessage(`{"path":"lib.py","diff":"-def private_name():\n+async def private_name():\n"}`)}
	read := write("lib.py", "")
	read.Call.Tool = agent.ReadFileTool
	next := read
	next.Response = "b"
	for _, tc := range []struct {
		name, text string
		calls      []conversation.Item
		want       bool
	}{
		{"one file", request.Text, []conversation.Item{plain}, true},
		{"batch", "async def private_name(x)", []conversation.Item{plain, read}, true},
		{"typescript", "async function private_name(x)", []conversation.Item{js}, true},
		{"edit", request.Text, []conversation.Item{edit}, true},
		{"corrected", request.Text, []conversation.Item{fixed}, false},
		{"already async", request.Text, []conversation.Item{write("lib.py", "async def private_name(x): pass")}, false},
		{"other name", request.Text, []conversation.Item{write("lib.py", "def private_name2(x): pass")}, false},
		{"no signature", "Make it async", []conversation.Item{plain}, false},
		{"different response", request.Text, []conversation.Item{plain, next}, false},
		{"declined", request.Text, []conversation.Item{declined}, false},
		{"documentation", request.Text, []conversation.Item{write("lib.md", "def private_name(x)")}, false},
		{"steer", request.Text, []conversation.Item{plain, {Turn: "t", Kind: conversation.ItemUserMessage, Text: "Use a plain function now"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := request
			user.Text = tc.text
			s := step{items: append([]conversation.Item{user}, tc.calls...), role: agent.Role{Name: agent.FullMain}, turn: conversation.Turn{ID: "t"}}
			got := s.acceptanceReminder()
			if strings.Contains(got, "existing event loop") != tc.want || strings.Contains(got, "private_name") {
				t.Fatalf("unexpected reminder %q", got)
			}
		})
	}
}
