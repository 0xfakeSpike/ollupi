package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/store"
)

// Catalog is the deployment's catalog as stored, keys included, and the
// commit it was read at. It is the operator's to read: a user is only told
// the models (Models).
func (a *App) Catalog(ctx context.Context) (providers []account.ModelProvider, seq int64, err error) {
	err = a.readCatalog(ctx, func(r store.Reader) error {
		if providers, err = r.Catalog(); err != nil {
			return err
		}
		seq, err = r.CatalogSeq()
		return err
	})
	return providers, seq, err
}

// A catalog update can land between the first reads of the main and
// deployment WAL snapshots. Repeat the read with both snapshots fresh.
func (a *App) readCatalog(ctx context.Context, fn func(store.Reader) error) error {
	for attempt := 0; ; attempt++ {
		err := a.st.Read(ctx, fn)
		if !errors.Is(err, store.ErrCatalogSnapshot) || attempt == 10 {
			return err
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// SetCatalog replaces the deployment's catalog whole. One that does not
// check is refused (account.ErrInvalidModelProvider) and the catalog stays
// as it was; once stored, new turns run on it, and a turn already calling a
// model finishes on its client. A user's choice of a model no longer served
// falls back to the first.
func (a *App) SetCatalog(ctx context.Context, providers []account.ModelProvider) error {
	providers = slices.Clone(providers)
	for i, p := range providers {
		providers[i].Models = slices.Clone(p.Models)
		for j, m := range p.Models {
			providers[i].Models[j].Limits.Context = m.Limits.WithDefaults().Context
		}
	}
	if err := account.CheckCatalog(providers); err != nil {
		return err
	}
	return a.st.Update(ctx, func(tx store.Tx) error { return tx.SetCatalog(providers) })
}
