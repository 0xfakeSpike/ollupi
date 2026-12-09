package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
	"github.com/0xfakeSpike/ollupi/workspace/history"
)

func TestTurnEndRecordsTheHistoryOfATurnTheRunnerDidNotFinish(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "a.txt")
	git(t, root, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "init")

	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	if err := st.Update(context.Background(), func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		if err := tx.PutWorkspace("u", account.Workspace{ID: "w", Name: "w", Kind: account.ProjectWorkspace, Root: root, Created: now, Updated: now}); err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "w", Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "build it"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rec := history.New(st, func(context.Context, string, string) (sandbox.Box, error) {
		return harnessbox.New(root)
	})
	end := &turnEnd{st: st, lifecycle: turnLifecycle{rec: rec}}
	end.BeforeEnd(context.Background(), "th", "t1", conversation.Interrupted)

	var snap store.Snapshot
	if err := st.Read(context.Background(), func(r store.Reader) (err error) {
		snap, err = r.Snapshot("th", "t1", store.SnapshotEnd)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if snap.Phase != store.SnapshotEnd || snap.Head == "" || !snap.Replayable {
		t.Errorf("snapshot %+v", snap)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
