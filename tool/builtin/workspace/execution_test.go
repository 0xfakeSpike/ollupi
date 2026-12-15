package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/tool"
)

type stoppedMachine struct{ *memoryMachine }

func (m stoppedMachine) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	if _, err := m.memoryMachine.Run(ctx, c); err != nil {
		return sandbox.Result{}, err
	}
	return sandbox.Result{ExitCode: -1, TimedOut: true}, nil
}

func TestACommandSaysTheLimitItWasStoppedAt(t *testing.T) {
	m := stoppedMachine{machineWith(map[string]string{"a.go": "package a\n"})}
	r, err := New(Options{Config: Config{CommandTimeoutSec: 20, MaxCommandTimeoutSec: 900},
		Boxes: sandbox.Fixed(sandbox.Remote(m, []string{machineRoot}, "cloud"))})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want int
	}{
		{"foreground", map[string]any{}, 20},
		{"background", map[string]any{tool.BackgroundArgument: true}, 900},
		{"background false", map[string]any{tool.BackgroundArgument: false}, 20},
		{"background with its own limit", map[string]any{tool.BackgroundArgument: true, "timeout_sec": 45}, 45},
	} {
		tc.args["program"] = "make"
		call := tool.Call{Tool: ToolRunCommand, Arguments: tc.args}
		p, err := r.prepareCommand(context.Background(), call)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		res, err := r.runCommand(context.Background(), call, p)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if out := res.Output.(CommandOutput); out.TimedOutAfterSec != tc.want || out.ExitCode != -1 {
			t.Errorf("%s: %+v", tc.name, out)
		}
		if ran := m.ran[len(m.ran)-1]; ran.Timeout != time.Duration(tc.want)*time.Second {
			t.Errorf("%s ran for %s", tc.name, ran.Timeout)
		}
	}
	if d := r.inputSchema().Properties["timeout_sec"].Description; !strings.Contains(d, "20 by default, 900 with background") {
		t.Errorf("the limit is described as %q", d)
	}
}
