package hub

import "github.com/0xfakeSpike/ollupi/store"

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
		bound, err := tx.BindHubStart(proposed.User, proposed.ID, id)
		if err != nil || bound != "" {
			return bound, err
		}
	}
	if id == "" {
		proposed.HubCurrent = new(true)
	}
	return id, nil
}

// Archive frees the current slot. Restoring a conversation never displaces
// a newer current hub.
func Archive(tx store.Tx, th *store.Thread, archived bool) error {
	if th.HubCurrent == nil || (th.Archived != nil) == archived {
		return nil
	}
	if archived {
		th.HubCurrent = new(false)
		return nil
	}
	id, err := current(tx, th.User, th.Workspace)
	if err != nil {
		return err
	}
	th.HubCurrent = new(id == "")
	return nil
}
