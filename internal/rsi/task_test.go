package rsi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestATaskUsesTheNextStartAsTheCorrectionReference(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "不对，应该是 pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	if task.Kind != "correction" || task.InitialHash != "a" || task.ReferenceHash != "c" {
		t.Errorf("task %+v", task)
	}
	if task.InitialTurn != "t1" || task.ReferenceTurn != "t2" || task.ReferencePhase != store.SnapshotStart {
		t.Errorf("task refs %+v", task)
	}
	if len(task.Messages) != 1 || task.Messages[0] != "fix it" || task.Status != "draft" {
		t.Errorf("task body %+v", task)
	}
	got, err := f.bs.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != task.Kind || got.ReferenceHash != task.ReferenceHash {
		t.Errorf("stored task %+v", got)
	}
	if err := f.bs.SetChecks(task.ID, []byte(`[{"kind":"file","path":"a.txt"}]`)); err != nil {
		t.Fatal(err)
	}
	got, err = f.bs.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Checks) != `[{"kind":"file","path":"a.txt"}]` {
		t.Errorf("checks %s", got.Checks)
	}
	if err := f.bs.SetChecks(task.ID, []byte(`{`)); err == nil {
		t.Error("invalid checks were accepted")
	}
}

func TestATaskWithoutAChangeIsARegression(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "好的，谢谢", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "b")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "test", "capability")
	if err != nil {
		t.Fatal(err)
	}
	if task.Kind != "regression" || task.ReferenceTurn != "t1" || task.ReferencePhase != store.SnapshotEnd {
		t.Errorf("task %+v", task)
	}
	if task.Split != "test" || task.Track != "capability" {
		t.Errorf("task split/track %+v", task)
	}
}

func TestAReplayRunIsKept(t *testing.T) {
	f := setup(t)
	run := ReplayRun{Task: "t1", Engine: "sh", ExitCode: 1, Stdout: "out", Stderr: "err", DiffStat: "a.txt", Started: f.now, Finished: f.now}
	if err := f.bs.PutRun(run); err != nil {
		t.Fatal(err)
	}
	runs, err := f.bs.Runs("t1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ExitCode != 1 || runs[0].DiffStat != "a.txt" {
		t.Errorf("runs %+v", runs)
	}
}

func TestATaskNeedsSnapshots(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	if _, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution"); err == nil {
		t.Error("a turn without snapshots made a task")
	}
}

func TestATurnHasOneTask(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "不对，应该是 pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")
	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	first, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	_, err = maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err == nil || !strings.Contains(err.Error(), first.ID) {
		t.Errorf("second card: %v", err)
	}
}

func TestATaskNeedsACleanStart(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "好的，谢谢", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "b")
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		return tx.ReplaceSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotStart, Hash: "a", Head: "a", Replayable: false, At: f.now})
	}); err != nil {
		t.Fatal(err)
	}
	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	_, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err == nil || !strings.Contains(err.Error(), "did not start clean") {
		t.Errorf("a dirty start: %v", err)
	}
}

func TestACorrectionWithoutACommitIsNotATask(t *testing.T) {
	f := setup(t)
	f.turn("t1", "install the deps", conversation.Completed)
	f.turn("t2", "不对，应该用 pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")
	if err := f.st.Update(context.Background(), func(tx store.Tx) error {
		return tx.ReplaceSnapshot(store.Snapshot{Thread: "th", Turn: "t2", Phase: store.SnapshotStart, Hash: "c", Head: "c", Replayable: false, At: f.now})
	}); err != nil {
		t.Fatal(err)
	}
	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	_, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err == nil || !strings.Contains(err.Error(), "commit the fix") {
		t.Errorf("a correction without a commit: %v", err)
	}
}

func TestATaskMovesBetweenStatuses(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "不对，应该是 pnpm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")
	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "draft" {
		t.Errorf("task %+v", task)
	}
	if err := f.bs.SetTaskStatus(task.ID, "approved"); err != nil {
		t.Fatal(err)
	}
	got, err := f.bs.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "approved" {
		t.Errorf("status %q", got.Status)
	}
	counts, err := f.bs.TaskCounts()
	if err != nil {
		t.Fatal(err)
	}
	if counts["approved"] != 1 {
		t.Errorf("counts %+v", counts)
	}
	if err := f.bs.SetTaskStatus(task.ID, "nonsense"); err == nil {
		t.Error("an unknown status was accepted")
	}
	if err := f.bs.SetTaskStatus("missing", "retired"); err != ErrNotFound {
		t.Errorf("missing task: %v", err)
	}
	if err := f.bs.SetTaskStatus(task.ID, "retired"); err != nil {
		t.Fatal(err)
	}
	if got, err = f.bs.TaskForSource("t1"); err != nil || got.Status != "retired" {
		t.Errorf("task by source %+v, %v", got, err)
	}
}
