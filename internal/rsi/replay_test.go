package rsi

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
	"github.com/0xfakeSpike/ollupi/workspace/history"
)

func TestReplayRunsTheEngineInTheInitialWorktree(t *testing.T) {
	st, repo, _, _ := replayRepo(t)
	task := Task{ID: "task", Thread: "th", User: "u", InitialTurn: "t1", InitialPhase: store.SnapshotStart, InitialHash: snapshotHash(t, st, "t1"),
		Messages: []string{"fix it"},
		Checks:   []byte(`[{"kind":"file","path":"a.txt","contains":"two"}]`)}
	result, err := RunReplay(context.Background(), st, repo, Attempt{
		Task:   task,
		Engine: Engine{Command: "/bin/sh", Args: []string{"-c", `echo "$OLLUPI_INSTRUCTION"; echo two > a.txt`}, Timeout: 10 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "fix it") {
		t.Errorf("result %+v", result)
	}
	if !strings.Contains(result.DiffStat, "a.txt") {
		t.Errorf("diff %q", result.DiffStat)
	}
	if !result.Checked || !result.Passed || result.Score != 1 {
		t.Errorf("checks %+v checked %v passed %v score %v", result.Checks, result.Checked, result.Passed, result.Score)
	}
	if result.Variant != "" || result.Lesson != "" {
		t.Errorf("a plain replay claims a lesson: %+v", result)
	}
}

// replayRepo is a git repository with one clean start snapshot, ready for a
// replay.
func replayRepo(t *testing.T) (*sqlite.Store, string, string, *history.Recorder) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "init")

	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now().UTC()
	if err := st.Update(context.Background(), func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		if err := tx.PutWorkspace("u", account.Workspace{ID: "w", Name: "w", Kind: account.ProjectWorkspace, Root: repo, Created: now, Updated: now}); err != nil {
			return err
		}
		return tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "w", Created: now, Updated: now}})
	}); err != nil {
		t.Fatal(err)
	}
	rec := history.New(st, func(context.Context, string, string) (sandbox.Box, error) { return harnessbox.New(repo) })
	th := store.Thread{User: "u", Thread: account.Thread{ID: "th"}}
	ws := account.Workspace{ID: "w", Kind: account.ProjectWorkspace, Root: repo}
	if err := rec.Take(context.Background(), th, ws, "t1", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	return st, repo, snapshotHash(t, st, "t1"), rec
}

func snapshotHash(t *testing.T, st store.Store, turn string) string {
	t.Helper()
	var snap store.Snapshot
	if err := st.Read(context.Background(), func(r store.Reader) (err error) {
		snap, err = r.Snapshot("th", turn, store.SnapshotStart)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return snap.Hash
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// commitAll commits everything in dir and returns the new commit id.
func commitAll(t *testing.T, dir, message string) string {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", message)
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
