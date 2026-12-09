package history

import (
	"context"
	"errors"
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
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// cleanRepo is a git repository with one commit and nothing uncommitted.
func cleanRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "init")
	return dir
}

func commitAll(t *testing.T, dir, message string) string {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", message)
	return runGit(t, dir, "rev-parse", "HEAD")
}

func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func seed(t *testing.T, st *sqlite.Store, root string) (store.Thread, account.Workspace) {
	t.Helper()
	now := time.Now().UTC()
	ws := account.Workspace{ID: "w", Name: "w", Kind: account.ProjectWorkspace, Root: root, Created: now, Updated: now}
	if err := st.Update(context.Background(), func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		if err := tx.PutWorkspace("u", ws); err != nil {
			return err
		}
		return tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "w", Created: now, Updated: now}})
	}); err != nil {
		t.Fatal(err)
	}
	return store.Thread{User: "u", Thread: account.Thread{ID: "th"}}, ws
}

func recorder(t *testing.T, st *sqlite.Store, dir string) *Recorder {
	t.Helper()
	box, err := harnessbox.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return New(st, func(context.Context, string, string) (sandbox.Box, error) { return box, nil })
}

func read(t *testing.T, st *sqlite.Store, turn string, phase store.SnapshotPhase) store.Snapshot {
	t.Helper()
	var snap store.Snapshot
	if err := st.Read(context.Background(), func(r store.Reader) (err error) {
		snap, err = r.Snapshot("th", turn, phase)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestACleanStartRecordsTheCommit(t *testing.T) {
	requireGit(t)
	repo := cleanRepo(t)
	st := openStore(t)
	thread, ws := seed(t, st, repo)
	rec := recorder(t, st, repo)
	if err := rec.Take(context.Background(), thread, ws, "t1", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	snap := read(t, st, "t1", store.SnapshotStart)
	head := runGit(t, repo, "rev-parse", "HEAD")
	if snap.Hash != head || snap.Head != head {
		t.Errorf("snapshot %+v, head %s", snap, head)
	}
	if !snap.Replayable {
		t.Error("a clean start is not replayable")
	}
	if snap.Root != repo {
		t.Errorf("root %q", snap.Root)
	}
	// A later attempt at the same start must keep the one the turn began with.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved := commitAll(t, repo, "second")
	if err := rec.Take(context.Background(), thread, ws, "t1", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	if got := read(t, st, "t1", store.SnapshotStart); got.Hash != head {
		t.Errorf("start replaced with %s, want %s (moved %s)", got.Hash, head, moved)
	}
}

func TestADirtyStartIsNotReplayable(t *testing.T) {
	cases := []struct {
		name  string
		dirty func(t *testing.T, repo string)
	}{
		{"a tracked change", func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"an untracked file", func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("new\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireGit(t)
			repo := cleanRepo(t)
			c.dirty(t, repo)
			st := openStore(t)
			thread, ws := seed(t, st, repo)
			rec := recorder(t, st, repo)
			if err := rec.Take(context.Background(), thread, ws, "t1", store.SnapshotStart); err != nil {
				t.Fatal(err)
			}
			snap := read(t, st, "t1", store.SnapshotStart)
			if snap.Replayable {
				t.Errorf("a dirty start is replayable: %+v", snap)
			}
			if snap.Head != runGit(t, repo, "rev-parse", "HEAD") {
				t.Errorf("the commit is not kept: %+v", snap)
			}
		})
	}
}

func TestANonRepositoryIsNotReplayable(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t)
	thread, ws := seed(t, st, dir)
	rec := recorder(t, st, dir)
	if err := rec.Take(context.Background(), thread, ws, "t1", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	snap := read(t, st, "t1", store.SnapshotStart)
	if snap.Replayable || snap.Head != "" {
		t.Errorf("a folder without git is replayable: %+v", snap)
	}
}

func TestASubagentTurnIsSkipped(t *testing.T) {
	requireGit(t)
	repo := cleanRepo(t)
	st := openStore(t)
	_, ws := seed(t, st, repo)
	sub := store.Thread{User: "u", Thread: account.Thread{ID: "sub", Workspace: "w", Parent: "th"}}
	rec := recorder(t, st, repo)
	if err := rec.Take(context.Background(), sub, ws, "t1", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	err := st.Read(context.Background(), func(r store.Reader) error {
		_, err := r.Snapshot("sub", "t1", store.SnapshotStart)
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a subagent's turn recorded a snapshot: %v", err)
	}
}

func TestTheEndReplacesTheEarlierOne(t *testing.T) {
	requireGit(t)
	repo := cleanRepo(t)
	st := openStore(t)
	thread, ws := seed(t, st, repo)
	rec := recorder(t, st, repo)
	if err := rec.TakeEnd(context.Background(), thread, ws, "t1"); err != nil {
		t.Fatal(err)
	}
	first := read(t, st, "t1", store.SnapshotEnd)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := commitAll(t, repo, "second")
	if err := rec.TakeEnd(context.Background(), thread, ws, "t1"); err != nil {
		t.Fatal(err)
	}
	got := read(t, st, "t1", store.SnapshotEnd)
	if got.Hash != second || got.Hash == first.Hash {
		t.Errorf("end snapshot %+v, want %s (was %s)", got, second, first.Hash)
	}
}

func TestADirtyEndIsNotReplayable(t *testing.T) {
	requireGit(t)
	repo := cleanRepo(t)
	st := openStore(t)
	thread, ws := seed(t, st, repo)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := recorder(t, st, repo).TakeEnd(context.Background(), thread, ws, "t1"); err != nil {
		t.Fatal(err)
	}
	if snap := read(t, st, "t1", store.SnapshotEnd); snap.Replayable {
		t.Errorf("a dirty end is replayable: %+v", snap)
	}
}
