package rsi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/snapshot"
	"github.com/0xfakeSpike/ollupi/store"
)

// Engine is one headless entry point a replay runs: the binary a person trusts
// to do the task. The RSI gives it a worktree and an instruction; the engine
// owns the model, the tools and the approvals.
type Engine struct {
	Command string
	Args    []string
	Timeout time.Duration
}

// Attempt is one replay of a task, with or without a lesson.
type Attempt struct {
	Task   Task
	Engine Engine
	Lesson *Lesson
}

// ReplayResult is what one engine run left behind. Checks are a later layer;
// the exit code and the workspace diff are the observable facts.
type ReplayResult struct {
	Task     Task
	Engine   string
	Lesson   string
	Variant  string
	ExitCode int
	Stdout   string
	Stderr   string
	DiffStat string
	Checks   []CheckResult
	Checked  bool
	Passed   bool
	Score    float64
	Started  time.Time
	Finished time.Time
}

// RunReplay materializes the task's initial snapshot, starts the engine in that
// worktree with OLLUPI_INSTRUCTION set to the task's messages, and records what
// it did. A lesson is appended to the instruction as a `=== lesson ===` block
// and also passed as OLLUPI_LESSON, so any engine sees it either way.
func RunReplay(ctx context.Context, st store.Store, repo string, a Attempt) (ReplayResult, error) {
	task := a.Task
	if a.Engine.Command == "" {
		return ReplayResult{}, errors.New("rsi: replay needs an engine")
	}
	var snap store.Snapshot
	err := st.Read(ctx, func(r store.Reader) error {
		snaps, err := r.Snapshots(task.Thread, task.InitialTurn)
		if err != nil {
			return err
		}
		for _, s := range snaps {
			if s.Phase == task.InitialPhase && (task.InitialHash == "" || s.Hash == task.InitialHash) {
				snap = s
				break
			}
		}
		if snap.Hash == "" {
			return fmt.Errorf("rsi: task %s has no initial snapshot", task.ID)
		}
		return nil
	})
	if err != nil {
		return ReplayResult{}, err
	}
	if !snap.Replayable || snap.Head == "" {
		return ReplayResult{}, fmt.Errorf("rsi: the initial snapshot of %s is not replayable", task.ID)
	}

	base, err := os.MkdirTemp("", "ollupi-replay-")
	if err != nil {
		return ReplayResult{}, err
	}
	defer os.RemoveAll(base)
	work := filepath.Join(base, "work")
	cleanup, err := snapshot.Materialize(ctx, repo, refOf(snap), work)
	if err != nil {
		return ReplayResult{}, err
	}
	defer cleanup()

	if a.Engine.Timeout <= 0 {
		a.Engine.Timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, a.Engine.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.Engine.Command, a.Engine.Args...)
	cmd.Dir = work
	instruction := strings.Join(task.Messages, "\n=== next message ===\n")
	lesson := ""
	if a.Lesson != nil {
		lesson = a.Lesson.Text
		instruction += "\n\n=== lesson ===\n" + lesson
	}
	env := make([]string, 0, len(os.Environ())+2)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "OLLUPI_INSTRUCTION=") && !strings.HasPrefix(e, "OLLUPI_LESSON=") {
			env = append(env, e)
		}
	}
	cmd.Env = append(env, "OLLUPI_INSTRUCTION="+instruction)
	if lesson != "" {
		cmd.Env = append(cmd.Env, "OLLUPI_LESSON="+lesson)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	started := time.Now()
	runErr := cmd.Run()
	finished := time.Now()
	exit := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return ReplayResult{}, runErr
		}
		exit = exitErr.ExitCode()
	}
	result := ReplayResult{
		Task: task, Engine: a.Engine.Command, Lesson: lessonID(a.Lesson), Variant: variantOf(a.Lesson),
		ExitCode: exit, Stdout: clip(stdout.String(), maxOutput), Stderr: clip(stderr.String(), maxOutput),
		Started: started, Finished: finished,
	}
	result.DiffStat = workspaceDiff(work)
	checkCtx, cancelChecks := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancelChecks()
	checks, checked, passed, score, err := RunChecks(checkCtx, work, task.Checks)
	if err != nil {
		return ReplayResult{}, err
	}
	result.Checks, result.Checked, result.Passed, result.Score = checks, checked, passed, score
	return result, nil
}

// workspaceDiff is the tracked stat and the untracked status of the worktree,
// so a run that changed nothing is visible even when the engine exited zero.
func workspaceDiff(work string) string {
	diff, _ := exec.Command("git", "-C", work, "diff", "--stat").CombinedOutput()
	status, _ := exec.Command("git", "-C", work, "status", "--porcelain").CombinedOutput()
	return strings.TrimSpace(string(diff) + "\n" + string(status))
}

func lessonID(l *Lesson) string {
	if l == nil {
		return ""
	}
	return l.ID
}

func variantOf(l *Lesson) string {
	if l == nil {
		return ""
	}
	return "with lesson"
}
