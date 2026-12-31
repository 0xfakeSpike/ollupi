// Package lookup resolves scoped memory requests against saved notes.
package lookup

import (
	"context"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
)

// Read resolves a prepared query against one authoritative store snapshot.
type Read func(store.Reader, string, ...memory.Place) ([]memory.Memory, memory.Semantic, error)

type Service struct {
	Store store.Store
	// Prepare runs outside the store transaction. Nil uses the saved notes alone.
	Prepare func(context.Context, string) Read
}

func (s Service) prepare(ctx context.Context, text string) Read {
	if s.Prepare != nil {
		return s.Prepare(ctx, text)
	}
	return func(r store.Reader, user string, places ...memory.Place) ([]memory.Memory, memory.Semantic, error) {
		notes, err := r.Memories(user, places...)
		return notes, nil, err
	}
}

func places(workspace string) []memory.Place {
	if workspace == "" {
		return []memory.Place{memory.GlobalPlace}
	}
	return []memory.Place{memory.GlobalPlace, memory.Local(workspace)}
}

func (s Service) scoped(ctx context.Context, user, workspace, text string) ([]memory.Memory, memory.Semantic, error) {
	read := s.prepare(ctx, text)
	var notes []memory.Memory
	var scores memory.Semantic
	err := s.Store.Read(ctx, func(r store.Reader) (err error) {
		notes, scores, err = read(r, user, places(workspace)...)
		return err
	})
	return notes, scores, err
}

func (s Service) Recall(ctx context.Context, req memory.RecallRequest) (conversation.Recalled, error) {
	notes, scores, err := s.scoped(ctx, req.User, req.Workspace, req.Query)
	if err != nil {
		return conversation.Recalled{}, err
	}
	return scores.Recall(notes, req.TokenBudget, req.Query), nil
}

func (s Service) Search(ctx context.Context, req memory.SearchRequest) ([]memory.Memory, error) {
	notes, scores, err := s.scoped(ctx, req.User, req.Workspace, req.Query)
	if err != nil {
		return nil, err
	}
	return scores.Search(notes, req.Query, req.Limit), nil
}

// PrepareLibrarySearch is for the user's own app search. Only this entry
// point can search all workspaces. Keep the results on the same snapshot as
// conversation search, including when learning and recall are turned off.
func (s Service) PrepareLibrarySearch(ctx context.Context, req memory.SearchRequest) (LibrarySearch, error) {
	if s.Prepare != nil {
		var enabled bool
		err := s.Store.Read(ctx, func(r store.Reader) error {
			settings, err := r.Settings(req.User)
			enabled = settings.Memory
			return err
		})
		if err != nil {
			return nil, err
		}
		if !enabled {
			s.Prepare = nil
		}
	}
	read := s.prepare(ctx, req.Query)
	return func(r store.Reader) ([]memory.Memory, error) {
		var scope []memory.Place
		if req.Workspace != "" {
			scope = places(req.Workspace)
		}
		notes, scores, err := read(r, req.User, scope...)
		if err != nil {
			return nil, err
		}
		return scores.Search(notes, req.Query, req.Limit), nil
	}, nil
}

type LibrarySearch func(store.Reader) ([]memory.Memory, error)
