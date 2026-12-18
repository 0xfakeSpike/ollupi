package harnessbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// stopsWithin runs script and fails when the answer takes as long as what the
// script started, which sleeps for 30 seconds.
func stopsWithin(t *testing.T, ctx context.Context, script string, timeout time.Duration) sandbox.Result {
	t.Helper()
	start := time.Now()
	res, err := machine{}.Run(ctx, sandbox.Command{Program: "sh", Args: []string{"-c", script}, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("answered after %s", took)
	}
	return res
}

func alive(t *testing.T, pidFile string) (int, bool) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if syscall.Kill(pid, 0) != nil {
			return pid, false
		}
		// Where no init collects it, a killed child stays on as a zombie.
		if stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil && strings.Contains(string(stat), ") Z ") {
			return pid, false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return pid, true
}

func TestAStoppedCommandTakesItsChildrenWithIt(t *testing.T) {
	for name, cancelled := range map[string]bool{"at its limit": false, "when the turn is stopped": true} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pid")
			ctx, timeout := t.Context(), 300*time.Millisecond
			if cancelled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
				timeout = 0
			}
			res := stopsWithin(t, ctx, "echo started; (sleep 30 & echo $! > '"+pidFile+"'; wait) 2>&1 | cat", timeout)
			if res.Stdout != "started\n" || res.TimedOut == cancelled {
				t.Errorf("%+v", res)
			}
			if pid, running := alive(t, pidFile); running {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Error("a child outlived the command")
			}
		})
	}
}

func TestACommandEndsWithoutTheServerItLeftRunning(t *testing.T) {
	dir := t.TempDir()
	pidFile, done := filepath.Join(dir, "pid"), filepath.Join(dir, "done")
	// The server keeps the command's output, and prints to it after the command ended.
	res := stopsWithin(t, t.Context(), "(sleep 2; echo late && echo ok > '"+done+"'; exec sleep 30) & echo $! > '"+pidFile+"'; echo up", time.Minute)
	if res.ExitCode != 0 || res.Stdout != "up\n" || res.TimedOut {
		t.Errorf("%+v", res)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(done); err != nil {
		t.Errorf("the server could not print after its command ended: %v", err)
	}
	pid, running := alive(t, pidFile)
	if !running {
		t.Fatal("the server was stopped with the command that started it")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func TestLongOutputIsWhole(t *testing.T) {
	res := stopsWithin(t, t.Context(), "head -c 3000000 /dev/zero; head -c 2000000 /dev/zero >&2", time.Minute)
	if len(res.Stdout) != 3_000_000 || len(res.Stderr) != 2_000_000 {
		t.Errorf("%d and %d bytes", len(res.Stdout), len(res.Stderr))
	}
}

func TestClosingAProcessStopsItsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	var stderr strings.Builder
	p, err := machine{}.Start(t.Context(), sandbox.Command{Program: "sh", Args: []string{"-c", "sleep 30 & echo $! > '" + pidFile + "'; echo up; wait"}}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Read(make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = p.Close()
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("closed after %s", took)
	}
	if pid, running := alive(t, pidFile); running {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("a child outlived the process")
	}
}
