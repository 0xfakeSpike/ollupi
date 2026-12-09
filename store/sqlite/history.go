package sqlite

import (
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/store"
)

type snapshotRow struct {
	ThreadID   string
	TurnID     string
	Phase      string
	Hash       string
	Head       string
	Branch     string
	Root       string
	Replayable int
	At         time.Time
}

func (row snapshotRow) snapshot() store.Snapshot {
	return store.Snapshot{
		Thread:     row.ThreadID,
		Turn:       row.TurnID,
		Phase:      store.SnapshotPhase(row.Phase),
		Hash:       row.Hash,
		Head:       row.Head,
		Branch:     row.Branch,
		Root:       row.Root,
		Replayable: row.Replayable != 0,
		At:         row.At,
	}
}

// PutSnapshot keeps a snapshot once. A turn's start state is the one it began
// with, and its end state the one it finished with: a later write, such as a
// resumed run finding the row already there, does not replace either.
func (t *tx) PutSnapshot(s store.Snapshot) error {
	if !s.Phase.Valid() {
		return fmt.Errorf("store: snapshot phase %q", s.Phase)
	}
	err := t.g.Exec(`INSERT INTO turn_snapshots(thread_id, turn_id, phase, hash, head, branch, dir, replayable, at)
		VALUES (?, ?, ?, ?, ?, ?, '', ?, ?)
		ON CONFLICT(thread_id, turn_id, phase) DO NOTHING`,
		s.Thread, s.Turn, string(s.Phase), s.Hash, s.Head, s.Branch, s.Replayable, s.At).Error
	if err != nil {
		return fmt.Errorf("store: snapshot %s of %s: %w", s.Turn, s.Thread, err)
	}
	return t.putSnapshotRoot(s)
}

// putSnapshotRoot records where the turn ran; the root is a per-snapshot
// fact, not content, so it lives beside the content-addressed row.
func (t *tx) putSnapshotRoot(s store.Snapshot) error {
	err := t.g.Exec(`INSERT INTO turn_snapshot_roots(thread_id, turn_id, phase, root)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(thread_id, turn_id, phase) DO UPDATE SET root = excluded.root`,
		s.Thread, s.Turn, string(s.Phase), s.Root).Error
	if err != nil {
		return fmt.Errorf("store: the root of snapshot %s of %s: %w", s.Turn, s.Thread, err)
	}
	return nil
}

// ReplaceSnapshot stores an end snapshot again. A snapshot taken before a
// turn was marked interrupted or completed can be stale: the turn kept
// running, or the state was read at the wrong moment. The real end overwrites
// it, so a replay sees the state the turn actually finished with.
func (t *tx) ReplaceSnapshot(s store.Snapshot) error {
	if !s.Phase.Valid() {
		return fmt.Errorf("store: snapshot phase %q", s.Phase)
	}
	err := t.g.Exec(`INSERT INTO turn_snapshots(thread_id, turn_id, phase, hash, head, branch, dir, replayable, at)
		VALUES (?, ?, ?, ?, ?, ?, '', ?, ?)
		ON CONFLICT(thread_id, turn_id, phase) DO UPDATE SET
			hash = excluded.hash, head = excluded.head, branch = excluded.branch,
			dir = excluded.dir, replayable = excluded.replayable, at = excluded.at`,
		s.Thread, s.Turn, string(s.Phase), s.Hash, s.Head, s.Branch, s.Replayable, s.At).Error
	if err != nil {
		return fmt.Errorf("store: replace snapshot %s of %s: %w", s.Turn, s.Thread, err)
	}
	return t.putSnapshotRoot(s)
}

func (r reader) Snapshot(thread, turn string, phase store.SnapshotPhase) (store.Snapshot, error) {
	var row snapshotRow
	err := r.g.Raw(`SELECT s.thread_id, s.turn_id, s.phase, s.hash, s.head, s.branch, s.dir,
		coalesce(r.root, '') AS root, s.replayable, s.at
		FROM turn_snapshots s
		LEFT JOIN turn_snapshot_roots r ON r.thread_id = s.thread_id AND r.turn_id = s.turn_id AND r.phase = s.phase
		WHERE s.thread_id = ? AND s.turn_id = ? AND s.phase = ?`,
		thread, turn, string(phase)).Take(&row).Error
	if err != nil {
		return store.Snapshot{}, fmt.Errorf("store: snapshot %s of %s: %w", turn, thread, notFound(err))
	}
	return row.snapshot(), nil
}

func (r reader) Snapshots(thread, turn string) ([]store.Snapshot, error) {
	var rows []snapshotRow
	err := r.g.Raw(`SELECT s.thread_id, s.turn_id, s.phase, s.hash, s.head, s.branch, s.dir,
		coalesce(r.root, '') AS root, s.replayable, s.at
		FROM turn_snapshots s
		LEFT JOIN turn_snapshot_roots r ON r.thread_id = s.thread_id AND r.turn_id = s.turn_id AND r.phase = s.phase
		WHERE s.thread_id = ? AND s.turn_id = ?
		ORDER BY CASE s.phase WHEN 'start' THEN 0 ELSE 1 END, s.at`, thread, turn).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("store: the snapshots of %s: %w", turn, err)
	}
	out := make([]store.Snapshot, len(rows))
	for i, row := range rows {
		out[i] = row.snapshot()
	}
	return out, nil
}
