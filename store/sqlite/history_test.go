package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/store"
)

func TestAStoreCanBeOpenedReadOnly(t *testing.T) {
	home := t.TempDir()
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	start(t, s, "u", "th")
	ctx := context.Background()
	if err := s.Update(ctx, func(tx store.Tx) error {
		return tx.PutSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotStart, Hash: "h", Replayable: true, At: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenReadOnly(home)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var got store.Snapshot
	if err := ro.Read(ctx, func(r store.Reader) (err error) {
		got, err = r.Snapshot("th", "t1", store.SnapshotStart)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got.Hash != "h" {
		t.Errorf("snapshot %+v", got)
	}
	if err := ro.Update(ctx, func(store.Tx) error { return nil }); err == nil {
		t.Error("a read-only store accepted an update")
	}
}

func TestAnEndSnapshotCanBeReplaced(t *testing.T) {
	ctx := context.Background()
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	at := time.Now().UTC().Truncate(time.Second)
	if err := s.Update(ctx, func(tx store.Tx) error {
		return tx.PutSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotEnd, Hash: "h1", At: at})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(tx store.Tx) error {
		return tx.ReplaceSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotEnd, Hash: "h2", At: at.Add(time.Minute)})
	}); err != nil {
		t.Fatal(err)
	}
	// A plain put still keeps the first row, as a resumed run expects.
	if err := s.Update(ctx, func(tx store.Tx) error {
		return tx.PutSnapshot(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotEnd, Hash: "h3", At: at.Add(time.Hour)})
	}); err != nil {
		t.Fatal(err)
	}
	var got store.Snapshot
	if err := s.Read(ctx, func(r store.Reader) (err error) {
		got, err = r.Snapshot("th", "t1", store.SnapshotEnd)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got.Hash != "h2" || !got.At.Equal(at.Add(time.Minute)) {
		t.Errorf("end snapshot %+v", got)
	}
}

func TestSnapshotsAreKeptOncePerPhaseAndFollowTheirThread(t *testing.T) {
	ctx := context.Background()
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	at := time.Now().UTC().Truncate(time.Second)
	put := func(snap store.Snapshot) {
		t.Helper()
		if err := s.Update(ctx, func(tx store.Tx) error { return tx.PutSnapshot(snap) }); err != nil {
			t.Fatal(err)
		}
	}
	put(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotStart, Hash: "h1", Head: "abc", Branch: "main", Replayable: true, At: at})
	put(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotEnd, Hash: "h2", Head: "abc", Branch: "main", At: at.Add(time.Minute)})
	// A resumed run finding the start row must not replace the state the turn began with.
	put(store.Snapshot{Thread: "th", Turn: "t1", Phase: store.SnapshotStart, Hash: "other", Head: "later", At: at.Add(time.Hour)})

	var got store.Snapshot
	var all []store.Snapshot
	err := s.Read(ctx, func(r store.Reader) error {
		var err error
		if got, err = r.Snapshot("th", "t1", store.SnapshotStart); err != nil {
			return err
		}
		all, err = r.Snapshots("th", "t1")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Hash != "h1" || !got.Replayable || !got.At.Equal(at) {
		t.Errorf("start snapshot %+v", got)
	}
	if len(all) != 2 || all[0].Phase != store.SnapshotStart || all[1].Phase != store.SnapshotEnd {
		t.Errorf("snapshots %+v", all)
	}

	if err := s.Update(ctx, func(tx store.Tx) error { return tx.DeleteThread("th") }); err != nil {
		t.Fatal(err)
	}
	err = s.Read(ctx, func(r store.Reader) error {
		_, err := r.Snapshot("th", "t1", store.SnapshotStart)
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after deleting the thread: %v", err)
	}
}
