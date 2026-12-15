package harnessbox

import (
	"context"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

func TestOnlyACommandStoppedAtItsLimitTimedOut(t *testing.T) {
	for _, tc := range []struct {
		name, script, signal string
		timeout              time.Duration
		exit                 int
		timedOut             bool
	}{
		{name: "past its limit", script: "exec sleep 10", timeout: 200 * time.Millisecond, exit: -1, signal: "killed", timedOut: true},
		{name: "a crash", script: "kill -SEGV $$", timeout: 10 * time.Second, exit: -1, signal: "segmentation fault"},
		{name: "killed by someone else", script: "kill -KILL $$", timeout: 10 * time.Second, exit: -1, signal: "killed"},
		{name: "a failure", script: "exit 3", timeout: 10 * time.Second, exit: 3},
		{name: "no limit", script: "exit 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := machine{}.Run(context.Background(), sandbox.Command{Program: "sh", Args: []string{"-c", tc.script}, Timeout: tc.timeout})
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != tc.exit || res.Signal != tc.signal || res.TimedOut != tc.timedOut {
				t.Errorf("%+v", res)
			}
		})
	}
}

func TestACancelledCommandDidNotTimeOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := machine{}.Run(ctx, sandbox.Command{Program: "sleep", Args: []string{"10"}, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.TimedOut {
		t.Errorf("%+v", res)
	}
}
