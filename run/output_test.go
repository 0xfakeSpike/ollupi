package run

import (
	"context"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/workspace"
	"github.com/ollupi/ollupi/tool/kit"
)

func TestTheModelSeesHowALongCommandFailed(t *testing.T) {
	box, err := harnessbox.New(t.TempDir())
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
	n := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if n++; n == 1 {
			return reply("", llm.ToolCall{ID: "build", Name: agent.RunCommandTool,
				Arguments: `{"program":"sh","args":["-c","yes building | head -c 5000000; echo LAST LINE; echo the cause >&2; exit 3"]}`})
		}
		last := req.Messages[len(req.Messages)-1].Content
		for _, want := range []string{"building", "LAST LINE", "the cause", `"exit_code": 3`, agent.ReadOutputTool} {
			if !strings.Contains(last, want) {
				t.Errorf("the model does not see %q", want)
			}
		}
		return answer("done")
	}
	f.ask("th", "build")
	f.run("th")
	if n != 2 {
		t.Fatalf("%d calls", n)
	}
}
