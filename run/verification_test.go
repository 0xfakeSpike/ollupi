package run

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/loader"
	"github.com/ollupi/ollupi/tool/builtin/subagent"
	"github.com/ollupi/ollupi/tool/builtin/workspace"
	"github.com/ollupi/ollupi/tool/kit"
)

func TestVerificationAccessFollowsTurn(t *testing.T) {
	reg, err := kit.New(t.Context(), nil, loader.Provider{}, subagent.Provider{}, &workspace.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	verify := string(agent.VerifySub)
	for _, tc := range []struct {
		name, source, want string
		deferred           bool
	}{
		{"read only", agent.ReadFileTool, "No command execution", false},
		{"loaded on request", agent.ReadFileTool, "No command execution", true},
		{"commands", agent.RunCommandTool, "short inline checks", false},
		{"existing sessions only", "command_session", "", false},
		{"writes only", agent.WriteFileTool, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, nil)
			f.r.tools = func(context.Context, string) (tool.Set, error) { return reg, nil }
			f.r.allowlist = []string{verify, agent.LoadToolsTool, tc.source}
			request := "请独立验收交付物"
			if tc.deferred {
				request = "Check files"
			}
			f.ask("th", request)
			n := 0
			f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
				n++
				if strings.Contains(req.Messages[0].Content, verify) != (tc.want != "") {
					t.Fatalf("inconsistent Verify guidance for %s", tc.name)
				}
				var desc string
				for _, spec := range req.Tools {
					if spec.Name == verify {
						desc = spec.Description
					}
				}
				if tc.deferred && n == 1 {
					if desc != "" {
						t.Fatal("unexpected eager promotion")
					}
					return reply("", llm.ToolCall{ID: "load", Name: agent.LoadToolsTool, Arguments: `{"query":"验收"}`})
				}
				if tc.want == "" {
					if desc != "" {
						t.Errorf("no way to check, got %s", desc)
					}
				} else if !strings.Contains(desc, tc.source) || !strings.Contains(desc, tc.want) || strings.Count(desc, "Evidence tools") != 1 {
					t.Errorf("bad tool description %q", desc)
				}
				return answer("done")
			}
			f.run("th")
			if tc.deferred && n != 2 {
				t.Fatalf("calls %d", n)
			}
		})
	}
}

func TestVerificationHandoffAndNegativeReport(t *testing.T) {
	reg, err := kit.New(t.Context(), nil, subagent.Provider{}, &workspace.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	f.r.tools = func(context.Context, string) (tool.Set, error) { return reg, nil }
	const original = "Retry up to three times after the first attempt."
	const scope = "Check retry behavior in queue.py."
	const verdict = "FAIL — always failing input got 3 attempts, expected 4."
	f.ask("th", original)
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		return reply("private parent interpretation", llm.ToolCall{ID: "check", Name: string(agent.VerifySub), Arguments: `{"description":"Retries","prompt":"` + scope + `"}`})
	}
	f.run("th")
	v := f.view("th")
	launch := v.Items[len(v.Items)-1]
	if launch.Child == "" || v.Waiting() != conversation.WaitReports {
		t.Fatalf("no verifier: %s", kinds(v))
	}
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		brief := req.Messages[len(req.Messages)-1].Content
		if !strings.Contains(brief, original) || !strings.Contains(brief, scope) || strings.Contains(brief, "private parent") {
			t.Fatalf("unexpected brief: %s", brief)
		}
		var command, session bool
		for _, spec := range req.Tools {
			data, _ := json.Marshal(spec.Parameters)
			switch spec.Name {
			case agent.RunCommandTool:
				command = true
				if strings.Contains(string(data), "interactive") || !strings.Contains(string(data), "justification") || !strings.Contains(string(data), "background") {
					t.Errorf("command schema %s", data)
				}
			case "command_session":
				session = true
				if strings.Contains(string(data), `"write"`) || !strings.Contains(string(data), `"read"`) {
					t.Errorf("session schema %s", data)
				}
			case agent.WriteFileTool, agent.EditFileTool, string(agent.GeneralSub), string(agent.VerifySub):
				t.Errorf("unexpected capability %s", spec.Name)
			}
		}
		if !command || !session {
			t.Fatal("lost command or session capability")
		}
		return answer(verdict)
	}
	f.run(launch.Child)
	v = f.view("th")
	report := v.Items[len(v.Items)-1]
	if report.Launch != launch.ID || report.Text != "Retries" || report.Status != conversation.Done {
		t.Fatalf("report %+v", report)
	}
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		text := req.Messages[len(req.Messages)-1].Content
		if !strings.Contains(text, verdict) || !strings.Contains(text, "check") || strings.Contains(text, original) || strings.Contains(text, scope) {
			t.Fatalf("report %s", text)
		}
		for _, spec := range req.Tools {
			if spec.Name == agent.RunCommandTool {
				data, _ := json.Marshal(spec.Parameters)
				if !strings.Contains(string(data), "interactive") {
					t.Error("child changed the shared registry")
				}
			}
		}
		return answer("fix required")
	}
	f.run("th")
}
