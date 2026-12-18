package hub

import (
	"errors"

	"github.com/0xfakeSpike/ollupi/store"
)

type startBinder interface {
	BindHubStart(user, request, current string) (string, error)
}

func current(tx store.Tx, user, workspace string) (string, error) {
	rows, _, err := tx.Threads(user, store.ThreadFilter{Workspace: &workspace, Limit: 1})
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].ID, nil
}

// Start resolves the current conversation in the creation transaction.
// Bind the proposed UUID on the first send so retries still reach the
// original destination even after it is archived and a new hub opens.
func Start(tx store.Tx, proposed *store.Thread, first bool) (string, error) {
	id, err := current(tx, proposed.User, proposed.Workspace)
	if err != nil {
		return "", err
	}
	if first {
		binder, ok := tx.(startBinder)
		if !ok {
			return "", errors.ErrUnsupported
		}
		bound, err := binder.BindHubStart(proposed.User, proposed.ID, id)
		if err != nil || bound != "" {
			return bound, err
		}
	}
	if id == "" {
		proposed.WorkspaceCurrent = new(true)
	}
	return id, nil
}

// Archive frees the current slot. Restoring a conversation never displaces
// a newer current hub.
func Archive(tx store.Tx, th *store.Thread, archived bool) error {
	if th.WorkspaceCurrent == nil || (th.Archived != nil) == archived {
		return nil
	}
	if archived {
		th.WorkspaceCurrent = new(false)
		return nil
	}
	id, err := current(tx, th.User, th.Workspace)
	if err != nil {
		return err
	}
	th.WorkspaceCurrent = new(id == "")
	return nil
}
