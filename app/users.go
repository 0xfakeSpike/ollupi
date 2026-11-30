package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

// Users are every user of the deployment with their names, and the commit
// they were read at. It is the operator's to read: a user is told only of
// themself (User).
func (a *App) Users(ctx context.Context) (users []account.User, seq int64, err error) {
	err = a.st.Read(ctx, func(r store.Reader) error {
		if users, err = r.UserList(); err != nil {
			return err
		}
		seq, err = r.Seq()
		return err
	})
	return users, seq, err
}

func (a *App) User(ctx context.Context, id string) (u account.User, err error) {
	err = a.st.Read(ctx, func(r store.Reader) error { u, err = r.User(id); return err })
	return u, err
}

// CreateUser makes a user, named, with a new id: their settings, their
// first environment, and nothing else of anyone's.
func (a *App) CreateUser(ctx context.Context, name string) (account.User, error) {
	name, err := account.UserName(name)
	if err != nil {
		return account.User{}, err
	}
	u := account.User{ID: uuid.NewString(), Name: name}
	return u, a.st.Update(ctx, func(tx store.Tx) error { return tx.CreateUser(u, a.envs.First()) })
}

func (a *App) RenameUser(ctx context.Context, id, name string) (account.User, error) {
	name, err := account.UserName(name)
	if err != nil {
		return account.User{}, err
	}
	return account.User{ID: id, Name: name}, a.st.Update(ctx, func(tx store.Tx) error { return tx.SetUserName(id, name) })
}

// DeleteUser deletes a user and all that is theirs: their conversations and
// the attachments of them, their memories, skills, settings, and their
// environments with what each keeps in its sandbox. It refuses the user the
// operator acts as, the last user, and a user with a turn in progress or
// queued.
func (a *App) DeleteUser(ctx context.Context, operator, id string) error {
	if id == operator {
		return fmt.Errorf("%w: a connection does not delete the user it acts as", ErrInvalidUser)
	}
	var threads []string
	var envs []account.Environment
	err := a.st.Update(ctx, func(tx store.Tx) error {
		users, err := tx.Users()
		if err != nil {
			return err
		}
		if !slices.Contains(users, id) {
			return fmt.Errorf("user %s: %w", id, store.ErrNotFound)
		}
		if len(users) == 1 {
			return fmt.Errorf("%w: the last user stays", ErrInvalidUser)
		}
		if envs, err = tx.Environments(id); err != nil {
			return err
		}
		threads, err = tx.DeleteUser(id)
		if errors.Is(err, store.ErrBusy) {
			return ErrThreadBusy
		}
		return err
	})
	if err != nil {
		return err
	}
	a.closeTerminals(func(u, _, _ string) bool { return u != id })
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attachmentTimeout)
	defer cancel()
	var errs []error
	for _, e := range envs {
		errs = append(errs, a.envs.Remove(ctx, id, e))
	}
	for _, thread := range threads {
		errs = append(errs, a.attachments.DeletePrefix(ctx, thread+"/"))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the user is deleted, but not all they kept: %w", err)
	}
	return nil
}
