// Package local assembles the local memory service and owns its background work.
package local

import (
	"context"
	"log/slog"

	"github.com/ollupi/ollupi/memory/lookup"
	"github.com/ollupi/ollupi/memoryindex"
	"github.com/ollupi/ollupi/store"
)

type Service struct {
	lookup.Service
	index *memoryindex.Index
}

func New(st store.Store, home string) *Service {
	index, err := memoryindex.Configured(home)
	if err != nil {
		slog.Warn("memory embedding configuration unavailable, using keyword search", "error", err)
	}
	s := &Service{Service: lookup.Service{Store: st}, index: index}
	if index != nil {
		s.Prepare = func(ctx context.Context, text string) lookup.Read {
			return index.Query(ctx, text).Read
		}
	}
	return s
}

func (s *Service) Run(ctx context.Context) error {
	if s.index == nil {
		return nil
	}
	return s.index.Run(ctx, s.Store)
}
