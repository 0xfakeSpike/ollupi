package run

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
)

func TestResumeKeepsToolEvidenceWithoutReviewPrompts(t *testing.T) {
	for _, tc := range []struct {
		name, request, result string
	}{
		{"success", "change two files", `{"exit_code":0}`},
		{"failure", "change two files", `{"exit_code":1}`},
		{"timeout", "change two files", `{"timed_out_after_sec":3}`},
		{"signal", "implement async load(x)", `{"signal":"SIGTERM"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, func(tool.Call) tool.Result {
				return tool.Result{Output: json.RawMessage(tc.result)}
			})
			f.r.deployment.ApprovalPolicy = string(policy.Never)
			f.ask("th", tc.request)
			for _, id := range []string{"a.py", "b.py"} {
				f.append("th",
					conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: id}},
					conversation.Entry{Turn: "t1", Item: id, Body: conversation.ToolCall{
						Response: id, Call: id, Server: agent.WorkspaceProvider, Tool: agent.WriteFileTool,
						Arguments: `{"path":"` + id + `","content":"def load(x): pass"}`,
					}},
					conversation.Entry{Turn: "t1", Item: id, Body: conversation.ToolResult{Output: json.RawMessage(`{"path":"` + id + `"}`)}},
				)
			}
			calls := 0
			f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
				calls++
				last := req.Messages[len(req.Messages)-1]
				if last.Role != llm.RoleTool {
					t.Fatalf("call %d: expected tool evidence, got %+v", calls, last)
				}
				if calls == 1 {
					return reply("", llm.ToolCall{ID: "check", Name: agent.RunCommandTool, Arguments: `{"command":"test"}`})
				}
				var got bytes.Buffer
				if err := json.Compact(&got, []byte(last.Content)); err != nil || got.String() != tc.result {
					t.Fatalf("lost command result %q in %q", tc.result, last.Content)
				}
				return answer("reported")
			}
			f.run("th")
			if calls != 2 || len(f.view("th").Items) != 5 {
				t.Fatalf("unexpected calls or history: %d %s", calls, kinds(f.view("th")))
			}
		})
	}
}
