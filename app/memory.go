package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/memory/lookup"
	"github.com/ollupi/ollupi/store"
)

func (a *App) Memories(ctx context.Context, user string, place memory.Place) (ms []memory.Memory, seq int64, err error) {
	if err := place.Check(); err != nil {
		return nil, 0, err
	}
	err = a.st.Read(ctx, func(r store.Reader) error {
		if ms, err = r.Memories(user, place); err != nil {
			return err
		}
		seq, err = r.Seq()
		return err
	})
	return ms, seq, err
}

// MemoryStatus is a user's memory state with how much extraction is left to
// do: PendingTurns counts the ended turns the extractor has not yet taken from
// the queue, archived conversations included, because it is that queue's length.
type MemoryStatus struct {
	memory.State
	PendingTurns int64
	Active       int
}

func (a *App) MemoryStatus(ctx context.Context, user string) (MemoryStatus, error) {
	var s MemoryStatus
	err := a.st.Read(ctx, func(r store.Reader) (err error) {
		if s.State, err = r.MemoryState(user); err != nil {
			return err
		}
		if s.PendingTurns, err = r.PendingTurns(user, s.State.Cursor); err != nil {
			return err
		}
		for _, job := range s.Jobs {
			if !job.Audit && len(job.Review) == 0 {
				s.PendingTurns++
			}
		}
		ms, err := r.Memories(user)
		for _, m := range ms {
			if m.Status == memory.Active {
				s.Active++
			}
		}
		return err
	})
	return s, err
}

type MemorySearch func(context.Context, memory.SearchRequest) (lookup.LibrarySearch, error)

func (a *App) SetMemorySearch(search MemorySearch) { a.memorySearch = search }

func (a *App) SetMemoryReviewer(fn func(context.Context, string) error) { a.reviewMemories = fn }

func (a *App) ReviewMemories(ctx context.Context, user string) error {
	if a.reviewMemories == nil {
		return errors.New("memory review is unavailable")
	}
	return a.reviewMemories(ctx, user)
}

func (a *App) EditMemory(ctx context.Context, user, id, text string) (memory.Memory, error) {
	return a.changeMemory(ctx, user, id, func(_ store.Reader, m memory.Memory) (memory.Memory, error) {
		return memory.Edit(m, text, time.Now().UTC())
	})
}

func (a *App) MoveMemory(ctx context.Context, user, id string) (memory.Memory, error) {
	return a.changeMemory(ctx, user, id, func(r store.Reader, m memory.Memory) (memory.Memory, error) {
		there, err := r.Memories(user, memory.Destination(m))
		if err != nil {
			return memory.Memory{}, err
		}
		return memory.Move(m, there, time.Now().UTC())
	})
}

func (a *App) ForgetMemory(ctx context.Context, user, id string) error {
	_, err := a.changeMemory(ctx, user, id, func(_ store.Reader, m memory.Memory) (memory.Memory, error) {
		return memory.Forget(m, time.Now().UTC()), nil
	})
	return err
}

func (a *App) changeMemory(ctx context.Context, user, id string, change func(store.Reader, memory.Memory) (memory.Memory, error)) (memory.Memory, error) {
	return edit(ctx, a.st,
		func(tx store.Tx) (memory.Memory, error) { return tx.Memory(user, id) },
		func(tx store.Tx, m *memory.Memory) (err error) {
			*m, err = change(tx, *m)
			return err
		},
		store.Tx.PutMemory)
}

const (
	MaxSearchRunes = 200
	MaxSearchTerms = 8
	searchTimeout  = 5 * time.Second
)

func (a *App) Search(ctx context.Context, user, query, workspace string, limit int) (store.Found, []memory.Memory, error) {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return store.Found{}, nil, fmt.Errorf("%w: query is required", ErrInvalidQuery)
	}
	if utf8.RuneCountInString(query) > MaxSearchRunes || len(terms) > MaxSearchTerms {
		return store.Found{}, nil, fmt.Errorf("%w: query must be at most %d characters and %d words", ErrInvalidQuery, MaxSearchRunes, MaxSearchTerms)
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	search, err := a.memorySearch(ctx, memory.SearchRequest{User: user, Workspace: workspace, Query: query, Limit: limit})
	var found store.Found
	var notes []memory.Memory
	if err == nil {
		err = a.st.Read(ctx, func(r store.Reader) (err error) {
			if found, err = r.Search(user, terms, workspace, limit); err != nil {
				return err
			}
			notes, err = search(r)
			return err
		})
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return store.Found{}, nil, ErrSearchTimedOut
	}
	return found, notes, err
}
