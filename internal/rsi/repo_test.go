package rsi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestPickRepoPrefersTheCheckoutTheTurnRanIn(t *testing.T) {
	if got, err := pickRepo("/workspace", "/checkout", "t"); err != nil || got != "/workspace" {
		t.Errorf("workspace root: %q, %v", got, err)
	}
	if got, err := pickRepo("", "/checkout", "t"); err != nil || got != "/checkout" {
		t.Errorf("snapshot root: %q, %v", got, err)
	}
	if _, err := pickRepo("", "", "t"); err == nil || !strings.Contains(err.Error(), "-repo") {
		t.Errorf("missing root: %v", err)
	}
}

// A repository workspace keeps its own root empty; the snapshot records the
// checkout the runtime used, and that is what a replay should open.
func TestRepoForFallsBackToTheSnapshotsCheckout(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "no, use pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		return tx.PutWorkspace("u", accountWorkspace("w", ""))
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		return tx.ReplaceSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotStart,
			Hash: "a", Root: "/checkout/repo", Replayable: true, At: f.now})
	}); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task", Thread: "th", User: "u", InitialTurn: "t1", InitialPhase: store.SnapshotStart, InitialHash: "a"}
	got, err := RepoFor(context.Background(), f.st, task, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/checkout/repo" {
		t.Errorf("repo %q", got)
	}
	if got, err := RepoFor(context.Background(), f.st, task, "/given"); err != nil || got != "/given" {
		t.Errorf("override %q, %v", got, err)
	}
	if _, err := RepoFor(context.Background(), f.st, Task{ID: "x", Thread: "th", InitialTurn: "t9"}, ""); err == nil {
		t.Error("a task without any root resolved")
	}
}

func accountWorkspace(id, root string) account.Workspace {
	return account.Workspace{ID: id, Name: id, Kind: account.ProjectWorkspace, Root: root, Created: time.Now().UTC(), Updated: time.Now().UTC()}
}
