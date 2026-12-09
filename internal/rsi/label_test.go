package rsi

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
)

type fixture struct {
	t   *testing.T
	st  *sqlite.Store
	bs  *Store
	now time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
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
		if err := tx.PutWorkspace("u", account.Workspace{ID: "w", Name: "w", Kind: account.ProjectWorkspace, Root: t.TempDir(), Created: now, Updated: now}); err != nil {
			return err
		}
		return tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "w", Created: now, Updated: now}})
	}); err != nil {
		t.Fatal(err)
	}
	bs, err := Open(filepath.Join(t.TempDir(), "bench.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bs.Close() })
	return &fixture{t: t, st: st, bs: bs, now: now}
}

func (f *fixture) turn(id, text string, end conversation.End) {
	f.t.Helper()
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		_, err := tx.Append("th",
			conversation.Entry{Turn: id, Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: id, Item: id + "-m", Body: conversation.UserMessage{Text: text}},
			conversation.Entry{Turn: id, Body: conversation.TurnEnded{Status: end}})
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) snapshot(turn string, phase store.SnapshotPhase, hash string) {
	f.t.Helper()
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		return tx.PutSnapshot(store.Snapshot{Thread: "th", Turn: turn, Phase: phase, Hash: hash, Head: "h", Replayable: true, At: f.now})
	}); err != nil {
		f.t.Fatal(err)
	}
}

type testSource struct{ *sqlite.Store }

func (s testSource) Read(ctx context.Context, fn func(Reader) error) error {
	return s.Store.Read(ctx, func(r store.Reader) error { return fn(r) })
}

func (f *fixture) label() Summary {
	f.t.Helper()
	l := Labeler{Out: f.bs, Now: func() time.Time { return f.now }}
	sum, err := l.Run(context.Background(), testSource{f.st}, "u")
	if err != nil {
		f.t.Fatal(err)
	}
	return sum
}

func TestACorrectionMessageLabelsTheTurnBeforeIt(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "不对，应该是 pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")

	if sum := f.label(); sum.Corrected != 1 {
		t.Errorf("summary %+v", sum)
	}
	o, err := f.bs.Outcome("t1")
	if err != nil {
		t.Fatal(err)
	}
	if o.Label != Corrected || !o.Evidence.WorkspaceChanged || o.Evidence.NextTurn != "t2" || o.Evidence.MessageClass != Correction {
		t.Errorf("outcome %+v", o)
	}
	if o.Evidence.End != "b" || o.Evidence.NextStart != "c" {
		t.Errorf("evidence %+v", o.Evidence)
	}
	if last, err := f.bs.Outcome("t2"); err != nil || last.Label != Unknown {
		t.Errorf("the last turn: %+v, %v", last, err)
	}
}

func TestAnUnchangedWorkspaceAndAnAcknowledgmentAreAccepted(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "好的，谢谢", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "b")

	if sum := f.label(); sum.Accepted != 1 {
		t.Errorf("summary %+v", sum)
	}
	o, err := f.bs.Outcome("t1")
	if err != nil {
		t.Fatal(err)
	}
	if o.Label != Accepted || o.Evidence.WorkspaceChanged || o.Evidence.MessageClass != Acknowledgment {
		t.Errorf("outcome %+v", o)
	}
}

func TestAFailedTurnIsLabeledBeforeItsNextMessage(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Failed)
	f.snapshot("t1", store.SnapshotStart, "a")

	if sum := f.label(); sum.Failed != 1 {
		t.Errorf("summary %+v", sum)
	}
	o, err := f.bs.Outcome("t1")
	if err != nil {
		t.Fatal(err)
	}
	if o.Label != Failed || o.Evidence.Status != string(conversation.Failed) {
		t.Errorf("outcome %+v", o)
	}
}
