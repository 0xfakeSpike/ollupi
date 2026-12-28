package run

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/workspace"
	"github.com/ollupi/ollupi/tool/kit"
)

type commandBox struct {
	sandbox.Box
	canEscalate bool
	commands    []sandbox.Command
}

func (*commandBox) Enforced() bool      { return true }
func (b *commandBox) CanEscalate() bool { return b.canEscalate }
func (b *commandBox) Run(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	b.commands = append(b.commands, cmd)
	return sandbox.Result{Stdout: "Already up to date."}, nil
}

func TestCommandAccessFollowsConversation(t *testing.T) {
	base, err := harnessbox.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	box := &commandBox{Box: base}
	provider, err := workspace.New(workspace.Options{Boxes: sandbox.Fixed(box)})
	if err != nil {
		t.Fatal(err)
	}
	set, err := kit.New(t.Context(), nil, provider)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name                 string
		workspace, thread    policy.Policy
		restricted, wantFull bool
	}{
		{"full access", "", policy.FullAccess, false, true},
		{"legacy conversation", "", policy.Never, false, true},
		{"inherited legacy workspace", policy.Never, "", false, true},
		{"conversation overrides legacy workspace", policy.Never, policy.OnRequest, false, false},
		{"default", "", "", false, false},
		{"provider refuses host access", policy.Never, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box.commands = nil
			box.canEscalate = !tc.restricted
			f := setup(t, nil)
			f.r.tools = func(context.Context, string) (tool.Set, error) { return set, nil }
			f.r.environment = func(_ context.Context, _, _ string, full bool) (string, error) {
				return workspace.Describe("Mac", box, full), nil
			}
			f.r.deployment.ApprovalPolicy = string(policy.OnRequest)
			f.ask("th", "pull")
			f.update(func(tx store.Tx) error {
				th, err := tx.Thread("th")
				if err != nil {
					return err
				}
				w, err := tx.Workspace(th.User, th.Workspace)
				if err != nil {
					return err
				}
				w.Settings.ApprovalPolicy = string(tc.workspace)
				if err := tx.PutWorkspace(th.User, w); err != nil {
					return err
				}
				th.Settings.ApprovalPolicy = string(tc.thread)
				return tx.UpdateThread(th)
			})
			f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
				if req.Messages[len(req.Messages)-1].Role == llm.RoleTool {
					return answer("done")
				}
				prompt, _ := json.Marshal(req.Messages)
				if strings.Contains(string(prompt), "require_escalated") != (!tc.restricted && !tc.wantFull) {
					t.Error("unexpected escalation instructions")
				}
				for _, spec := range req.Tools {
					if spec.Name != agent.RunCommandTool {
						continue
					}
					data, _ := json.Marshal(spec)
					if strings.Contains(string(data), "require_escalated") == (tc.wantFull || tc.restricted) {
						t.Errorf("unexpected command schema %s", data)
					}
				}
				return reply("", llm.ToolCall{ID: "pull", Name: agent.RunCommandTool, Arguments: `{"program":"git","args":["pull"]}`})
			}
			f.run("th")
			if len(box.commands) != 1 || box.commands[0].FullAccess != tc.wantFull {
				t.Fatalf("commands %+v, want one command with full access %v. Items %s", box.commands, tc.wantFull, kinds(f.view("th")))
			}
		})
	}
}
