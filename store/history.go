package store

import "time"

// SnapshotPhase is which side of a turn a workspace snapshot was taken on.
type SnapshotPhase string

const (
	// SnapshotStart is the workspace before the turn changed anything.
	SnapshotStart SnapshotPhase = "start"
	// SnapshotEnd is the workspace after the turn's last change.
	SnapshotEnd SnapshotPhase = "end"
)

func (p SnapshotPhase) Valid() bool { return p == SnapshotStart || p == SnapshotEnd }

// Snapshot is the state of a turn's workspace at one phase: the commit it ran
// on and whether the tree was clean. The repository keeps the content, so two
// turns on the same commit share everything; a dirty tree is not a state a
// replay can return to and is kept as an unreplayable record.
type Snapshot struct {
	Thread string
	Turn   string
	Phase  SnapshotPhase
	Hash   string
	Head   string
	Branch string
	// Root is the folder the turn actually ran in. A repository workspace
	// keeps its root empty and the runtime resolves a managed checkout per
	// environment; recording it here lets a replay use that checkout.
	Root       string
	Replayable bool
	At         time.Time
}
