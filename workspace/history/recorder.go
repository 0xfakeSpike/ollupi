// This file holds taking a snapshot: the Recorder and the git reads it makes
// through the sandbox. A snapshot is a commit id and whether the tree was
// clean; the repository keeps the content.

package history

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
)

// Boxes is the boxes of a user's environments, as environment.Boxes.In.
type Boxes func(ctx context.Context, user, environment string) (sandbox.Box, error)

// Recorder takes snapshots and records them in Store.
type Recorder struct {
	st    store.Store
	boxes Boxes
	now   func() time.Time
}

func New(st store.Store, boxes Boxes) *Recorder {
	return &Recorder{st: st, boxes: boxes, now: time.Now}
}

// Take records one phase of a turn. A snapshot already recorded for that turn
// and phase is left alone: a resumed run must not replace the state the turn
// began with.
func (r *Recorder) Take(ctx context.Context, th store.Thread, ws account.Workspace, turn string, phase store.SnapshotPhase) error {
	return r.take(ctx, th, ws, turn, phase, false)
}

// TakeEnd records the end of a turn, replacing an end an earlier attempt
// recorded. An end snapshot taken before the turn was marked ended can be
// stale (the interrupt request failed, or the state was read mid-run); the
// real end corrects it. A start snapshot is never replaced.
func (r *Recorder) TakeEnd(ctx context.Context, th store.Thread, ws account.Workspace, turn string) error {
	return r.take(ctx, th, ws, turn, store.SnapshotEnd, true)
}

func (r *Recorder) take(ctx context.Context, th store.Thread, ws account.Workspace, turn string, phase store.SnapshotPhase, replace bool) error {
	if !phase.Valid() {
		return fmt.Errorf("history: phase %q", phase)
	}
	if ws.Kind != account.ProjectWorkspace || ws.Root == "" {
		return nil
	}
	// A subagent works in its parent's folder; the parent turn's history
	// already covers it, and its own turn would only add noise.
	if th.Parent != "" {
		return nil
	}
	var exists bool
	if !replace {
		err := r.st.Read(ctx, func(rd store.Reader) error {
			_, err := rd.Snapshot(th.ID, turn, phase)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return nil
			case err != nil:
				return err
			default:
				exists = true
				return nil
			}
		})
		if err != nil {
			return err
		}
	}
	if exists {
		return nil
	}
	box, err := r.boxes(ctx, th.User, ws.Environment)
	if err != nil {
		return fmt.Errorf("history: the environment of %s: %w", th.User, err)
	}
	commit, branch, clean := r.inspect(ctx, box, ws.Root)
	at := r.now()
	if clean && commit == "" {
		clean = false
	}
	snap := store.Snapshot{
		Thread: th.ID, Turn: turn, Phase: phase,
		Hash: commit, Head: commit, Branch: branch, Root: ws.Root,
		Replayable: clean, At: at,
	}
	return r.st.Update(ctx, func(tx store.Tx) error {
		if replace {
			return tx.ReplaceSnapshot(snap)
		}
		return tx.PutSnapshot(snap)
	})
}

// inspect is the commit the turn ran on, its branch, and whether the tree was
// clean. A state that is not a commit, or is dirty, cannot be a replay's
// starting point: only the commit is kept, and a dirty tree is not the commit.
func (r *Recorder) inspect(ctx context.Context, box sandbox.Box, root string) (commit, branch string, clean bool) {
	canonical, err := box.Canonical(ctx, root)
	if err != nil {
		return "", "", false
	}
	top, err := git(ctx, box, canonical, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", false
	}
	resolved, err := box.Canonical(ctx, strings.TrimSpace(top))
	if err != nil || resolved != canonical {
		return "", "", false
	}
	head, err := git(ctx, box, canonical, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(head) == "" {
		return "", "", false
	}
	commit = strings.TrimSpace(head)
	if b, err := git(ctx, box, canonical, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		branch = strings.TrimSpace(b)
	}
	status, err := run(ctx, box, canonical, "status", "--porcelain")
	if err != nil {
		return commit, branch, false
	}
	return commit, branch, strings.TrimSpace(status.Stdout) == ""
}

func run(ctx context.Context, box sandbox.Box, root string, args ...string) (sandbox.Result, error) {
	res, err := box.Run(ctx, sandbox.Command{
		Program: "git",
		Args:    append([]string{"--no-optional-locks"}, args...),
		Cwd:     root,
		Roots:   []string{root},
		Timeout: 20 * time.Second,
	})
	if err != nil {
		return res, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if res.ExitCode != 0 {
		return res, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(res.Stderr))
	}
	return res, nil
}

func git(ctx context.Context, box sandbox.Box, root string, args ...string) (string, error) {
	res, err := run(ctx, box, root, args...)
	return res.Stdout, err
}
