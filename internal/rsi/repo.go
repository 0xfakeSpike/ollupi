package rsi

import (
	"context"
	"fmt"

	"github.com/0xfakeSpike/ollupi/store"
)

// RepoFor is the folder a task's replay runs in. A workspace folder has a root
// of its own; a repository workspace keeps it empty and the runtime checked
// the code out per environment, so the snapshot records the folder the turn
// actually ran in. override wins when a person knows better.
func RepoFor(ctx context.Context, st store.Store, t Task, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	var workspace, snapshotRoot string
	if err := st.Read(ctx, func(r store.Reader) error {
		th, err := r.Thread(t.Thread)
		if err != nil {
			return err
		}
		ws, err := r.Workspace(th.User, th.Workspace)
		if err != nil {
			return err
		}
		workspace = ws.Root
		snaps, err := r.Snapshots(t.Thread, t.InitialTurn)
		if err != nil {
			return err
		}
		for _, s := range snaps {
			if s.Phase == t.InitialPhase && (t.InitialHash == "" || s.Hash == t.InitialHash) {
				snapshotRoot = s.Root
				break
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	return pickRepo(workspace, snapshotRoot, t.ID)
}

func pickRepo(workspace, snapshotRoot, task string) (string, error) {
	if workspace != "" {
		return workspace, nil
	}
	if snapshotRoot != "" {
		return snapshotRoot, nil
	}
	return "", fmt.Errorf("task %s has no local repository root; pass -repo <path> to the checkout the runtime used", task)
}
