package rsi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/store"
)

// A correction drafts checks straight from what the user changed: the line
// they removed must be gone, the line they added must be present, and the file
// they created must exist.
func TestDraftChecksFollowTheUsersFix(t *testing.T) {
	st, repo, _, rec := replayRepo(t)
	th := store.Thread{User: "u", Thread: account.Thread{ID: "th"}}
	ws := account.Workspace{ID: "w", Kind: account.ProjectWorkspace, Root: repo}
	take := func(turn string, phase store.SnapshotPhase) {
		t.Helper()
		if err := rec.Take(context.Background(), th, ws, turn, phase); err != nil {
			t.Fatal(err)
		}
	}
	// The agent added a line.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "agent")
	take("t1", store.SnapshotEnd)
	// The user removed it, wrote another line and a new file, and committed
	// the fix so it is a reference a replay can reach.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "fix")
	take("t2", store.SnapshotStart)

	task := Task{ID: "task", Thread: "th", User: "u", Kind: "correction",
		InitialTurn: "t1", ReferenceTurn: "t2", Messages: []string{"fix it"}}
	draft, err := DraftChecks(context.Background(), testSource{st}, repo, task, 12)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Truncated || len(draft.Files) != 2 {
		t.Errorf("draft %+v", draft)
	}
	var absentTwo, containsThree, existsB, containsHello bool
	for _, c := range draft.Checks {
		if c.Kind != "file" {
			t.Errorf("a drafted check is not a file check: %+v", c)
		}
		switch {
		case c.Path == "a.txt" && c.Absent == "two":
			absentTwo = true
		case c.Path == "a.txt" && c.Contains == "three":
			containsThree = true
		case c.Path == "b.txt" && c.Equals == "" && c.Contains == "" && c.Absent == "":
			existsB = true
		case c.Path == "b.txt" && c.Contains == "hello":
			containsHello = true
		}
	}
	if !absentTwo || !containsThree || !existsB || !containsHello {
		t.Errorf("checks %+v", draft.Checks)
	}

	// The draft has to be a check list the task accepts.
	data, err := json.Marshal(draft.Checks)
	if err != nil {
		t.Fatal(err)
	}
	bs, err := Open(filepath.Join(t.TempDir(), "bench.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	stored := task
	stored.Track, stored.Split, stored.Status = "execution", "train", "draft"
	stored.InitialPhase, stored.ReferencePhase = store.SnapshotStart, store.SnapshotStart
	stored.InitialHash, stored.ReferenceHash = "a", "b"
	if err := bs.PutTask(stored); err != nil {
		t.Fatal(err)
	}
	if err := bs.SetChecks(task.ID, data); err != nil {
		t.Fatal(err)
	}
}

func TestDraftChecksNeedsACorrection(t *testing.T) {
	st, repo, _, _ := replayRepo(t)
	task := Task{ID: "task", Thread: "th", User: "u", Kind: "regression", InitialTurn: "t1", ReferenceTurn: "t1"}
	if _, err := DraftChecks(context.Background(), testSource{st}, repo, task, 12); err == nil {
		t.Error("a regression task drafted checks")
	}
}

func TestDraftChecksStopsAtTheLimit(t *testing.T) {
	st, repo, _, rec := replayRepo(t)
	th := store.Thread{User: "u", Thread: account.Thread{ID: "th"}}
	ws := account.Workspace{ID: "w", Kind: account.ProjectWorkspace, Root: repo}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\ntwo\nthree\nfour\nfive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "agent")
	if err := rec.Take(context.Background(), th, ws, "t1", store.SnapshotEnd); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("six\nseven\neight\nnine|\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo, "fix")
	if err := rec.Take(context.Background(), th, ws, "t2", store.SnapshotStart); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task", Thread: "th", User: "u", Kind: "correction", InitialTurn: "t1", ReferenceTurn: "t2"}
	draft, err := DraftChecks(context.Background(), testSource{st}, repo, task, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(draft.Checks) != 3 || !draft.Truncated {
		t.Errorf("draft %+v", draft)
	}
}
