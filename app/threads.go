package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

func (a *App) StartThread(ctx context.Context, user, workspace, environment, title string) (store.Thread, error) {
	title, err := account.Title(title, false)
	if err != nil {
		return store.Thread{}, err
	}
	var th store.Thread
	err = a.st.Update(ctx, func(tx store.Tx) (err error) {
		th, err = newThread(tx, user, workspace, environment, title)
		return err
	})
	return th, err
}

// newThread starts a conversation in a workspace: the one named, or the
// scratch workspace of the environment named, or of the user's first.
func newThread(tx store.Tx, user, workspace, environment, title string) (store.Thread, error) {
	return createThread(tx, user, workspace, environment, title, uuid.NewString(), false)
}

// StartWithMessage commits the permissions and first turn together. The browser
// can move its tabs to the fresh UUID before the worker sees the turn.
func (a *App) StartWithMessage(ctx context.Context, user, workspace, environment, title, id, approval string, in Input) (store.Thread, error) {
	key, err := uuid.Parse(id)
	if err != nil || key.String() != id || key.Version() != 4 || key.Variant() != uuid.RFC4122 {
		return store.Thread{}, ErrInvalidMessage
	}
	title, err = account.Title(title, false)
	if err != nil {
		return store.Thread{}, err
	}
	for _, att := range in.Attachments {
		if att.Upload == "" {
			return store.Thread{}, ErrInvalidMessage
		}
	}
	var box policy.Toolbox
	if approval != "" {
		if box, err = a.toolbox(ctx, user); err != nil {
			return store.Thread{}, err
		}
	}
	var th store.Thread
	atts, attachErr := a.attach(ctx, user, id, in.Attachments)
	created := false
	err = a.st.Update(ctx, func(tx store.Tx) error {
		existing, e := tx.Thread(id)
		if e == nil {
			if existing.User != user {
				return store.ErrNotFound
			}
			th = existing
			return nil
		}
		if !errors.Is(e, store.ErrNotFound) {
			return e
		}
		th, e = createThread(tx, user, workspace, environment, title, id, true)
		if e != nil {
			return e
		}
		// A concurrent hub start won. Never overwrite its permissions.
		if th.ID != id {
			return nil
		}
		if attachErr != nil {
			return attachErr
		}
		if approval != "" {
			if e = a.permitThread(tx, box, &th, policy.Settings{ApprovalPolicy: approval}); e != nil {
				return e
			}
			if e = tx.UpdateThread(th); e != nil {
				return e
			}
		}
		_, _, e = a.queue(tx, th, conversation.UserMessage{Text: in.Text, Attachments: atts}, in.Connection, in.Device, "", submissionIDs{})
		created = e == nil
		return e
	})
	if err == nil && th.ID != id {
		// The proposed UUID is the retry key even if the uploads have
		// already been consumed. Keep file I/O outside the writer.
		if len(atts) != 0 {
			atts, attachErr = a.moveAttachments(ctx, th.ID, atts)
		}
		turnID, _ := submissionID(th.ID, "hub:"+id)
		_, _, err = a.sendAttached(ctx, user, th.ID, in, turnID, atts, attachErr)
	} else if err != nil || !created {
		a.detach(ctx, atts)
	}
	return th, err
}

func currentHubThread(tx store.Tx, user, workspace string) (store.Thread, error) {
	rows, _, err := tx.Threads(user, store.ThreadFilter{Workspace: &workspace, Limit: 1})
	if err != nil || len(rows) == 0 {
		return store.Thread{}, err
	}
	return rows[0], nil
}

func createThread(tx store.Tx, user, workspace, environment, title, id string, first bool) (store.Thread, error) {
	if workspace == "" {
		env, err := environmentOf(tx, user, environment)
		if err != nil {
			return store.Thread{}, err
		}
		w, err := tx.Scratch(user, env.ID)
		if err != nil {
			return store.Thread{}, err
		}
		workspace = w.ID
	}
	w, err := tx.Workspace(user, workspace)
	if err != nil {
		return store.Thread{}, err
	}
	if err := w.Usable(); err != nil {
		return store.Thread{}, err
	}
	env, err := workspaceEnvironment(tx, user, w, environment)
	if err != nil {
		return store.Thread{}, err
	}
	now := time.Now().UTC()
	th := store.Thread{User: user, Thread: account.Thread{ID: id, Title: title, Workspace: w.ID, Environment: env.ID, Created: now, Updated: now}}
	if w.Kind == account.HubWorkspace {
		current, err := currentHubThread(tx, user, w.ID)
		if err != nil {
			return store.Thread{}, err
		}
		if first {
			bound, err := tx.BindHubStart(user, id, current.ID)
			if err != nil {
				return store.Thread{}, err
			}
			if bound != "" && bound != current.ID {
				original, err := thread(tx, user, bound)
				if err != nil {
					return store.Thread{}, err
				}
				if original.Workspace != w.ID {
					return store.Thread{}, ErrInvalidMessage
				}
				return original, nil
			}
		}
		if current.ID != "" {
			return current, nil
		}
		th.HubCurrent = new(true)
	}
	if err := tx.CreateThread(th); err != nil {
		return store.Thread{}, err
	}
	return tx.Thread(th.ID)
}

type HandOff struct {
	Connection string
	Workspace  string
	Title      string
	Message    string
	From       string
	Todo       int64
}

type HandedOff struct {
	Thread     store.Thread
	Turn       conversation.Turn
	InProgress bool
	Todo       *account.Todo
}

func (a *App) startProjectTurn(tx store.Tx, user, workspace, title, connection string, msg conversation.UserMessage) (store.Thread, conversation.Turn, bool, error) {
	th, err := newThread(tx, user, workspace, "", title)
	if err != nil {
		return th, conversation.Turn{}, false, err
	}
	turn, inProgress, err := a.queue(tx, th, msg, connection, "", "", submissionIDs{})
	return th, turn, inProgress, err
}

func (a *App) HandOff(ctx context.Context, user string, h HandOff) (HandedOff, error) {
	title, err := account.Title(h.Title, false)
	if err != nil {
		return HandedOff{}, err
	}
	var out HandedOff
	err = a.st.Update(ctx, func(tx store.Tx) error {
		var t account.Todo
		if h.Todo != 0 {
			if t, err = todo(tx, user, h.Todo); err != nil {
				return err
			}
		}
		from, err := sender(tx, user, h.From)
		if err != nil {
			return err
		}
		th, turn, inProgress, err := a.startProjectTurn(tx, user, h.Workspace, title, h.Connection, conversation.UserMessage{Text: h.Message, From: from})
		if err != nil {
			return err
		}
		out = HandedOff{Thread: th, Turn: turn, InProgress: inProgress}
		if h.Todo == 0 {
			return nil
		}
		t.Status, t.Thread, t.Workspace, t.Ended = account.TodoHanded, th.ID, th.Workspace, nil
		t.Updated = time.Now().UTC()
		out.Todo = &t
		return tx.PutTodo(user, t)
	})
	return out, err
}

func (a *App) Threads(ctx context.Context, user string, f store.ThreadFilter) (threads []store.Thread, more bool, seq int64, err error) {
	err = a.st.Read(ctx, func(r store.Reader) error {
		if threads, more, err = r.Threads(user, f); err != nil {
			return err
		}
		seq, err = r.Seq()
		return err
	})
	return threads, more, seq, err
}

func (a *App) Page(ctx context.Context, user, id string, before int64, limit int) (th store.Thread, page store.Page, more bool, seq int64, err error) {
	err = a.st.Read(ctx, func(r store.Reader) error {
		if th, err = thread(r, user, id); err != nil {
			return err
		}
		if page, more, err = r.Page(id, before, limit); err != nil {
			return err
		}
		seq, err = r.Seq()
		return err
	})
	return th, page, more, seq, err
}

func (a *App) RenameThread(ctx context.Context, user, id, title string) (store.Thread, error) {
	title, err := account.Title(title, true)
	if err != nil {
		return store.Thread{}, err
	}
	return a.changeThread(ctx, user, id, func(_ store.Tx, th *store.Thread) error {
		th.Title = title
		return nil
	})
}

func (a *App) MarkThreadRead(ctx context.Context, user, id string) (store.Thread, error) {
	return a.changeThread(ctx, user, id, func(_ store.Tx, th *store.Thread) error {
		now := time.Now().UTC()
		th.Read = &now
		return nil
	})
}

func (a *App) ArchiveThread(ctx context.Context, user, id string, archived bool) (store.Thread, error) {
	return a.changeThread(ctx, user, id, func(tx store.Tx, th *store.Thread) error {
		if th.HubCurrent != nil && (th.Archived != nil) != archived {
			if archived {
				th.HubCurrent = new(false)
			} else {
				current, err := currentHubThread(tx, user, th.Workspace)
				if err != nil {
					return err
				}
				th.HubCurrent = new(current.ID == "")
			}
		}
		th.Archived = nil
		if !archived {
			return nil
		}
		if th.Status != conversation.ThreadIdle {
			return ErrThreadBusy
		}
		now := time.Now().UTC()
		th.Archived = &now
		return nil
	})
}

func (a *App) changeThread(ctx context.Context, user, id string, change func(store.Tx, *store.Thread) error) (store.Thread, error) {
	return edit(ctx, a.st,
		func(tx store.Tx) (store.Thread, error) { return thread(tx, user, id) },
		func(tx store.Tx, th *store.Thread) error {
			th.Updated = time.Now().UTC()
			return change(tx, th)
		},
		store.Tx.UpdateThread)
}

func (a *App) DeleteThread(ctx context.Context, user, id string) error {
	gone := []string{id}
	err := a.st.Update(ctx, func(tx store.Tx) error {
		th, err := thread(tx, user, id)
		if err != nil {
			return err
		}
		if th.Status != conversation.ThreadIdle {
			return ErrThreadBusy
		}
		children, err := tx.Children(id)
		if err != nil {
			return err
		}
		for _, c := range children {
			gone = append(gone, c.ID)
		}
		return tx.DeleteThread(id)
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attachmentTimeout)
	defer cancel()
	for _, thread := range gone {
		if err := a.attachments.DeletePrefix(ctx, thread+"/"); err != nil {
			return fmt.Errorf("the conversation is deleted, but not its attachments: %w", err)
		}
	}
	return nil
}
