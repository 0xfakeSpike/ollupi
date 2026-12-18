package sqlite

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/sqlitedb"
	"github.com/0xfakeSpike/ollupi/store"
	"gorm.io/gorm"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	g       *gorm.DB
	r       *gorm.DB
	feed    *store.Feed
	writes  chan write
	quit    chan struct{}
	wrote   chan struct{}
	closing sync.Once
	epoch   atomic.Int64
	// base is the user's home: workspace roots are kept relative to it, so
	// the file means the same folders on another machine (paths.go).
	base       string
	readSchema int // zero for the migrated writer and its readers
}

var _ store.Store = (*Store)(nil)

// Open opens the store in home. Workspace roots are kept relative to the
// user's home, so the file carries them to another machine.
func Open(home string) (*Store, error) { return openAt(home, userHome()) }

// OpenReadOnly opens an existing store for reading only. It creates nothing
// and migrates nothing: the caller uses this for a store another process
// already made, such as the RSI labeler reading a deployment.
func OpenReadOnly(home string) (*Store, error) {
	base := userHome()
	path := filepath.Join(home, "data", "store.sqlite")
	deployment := filepath.Join(home, "data", "deployment.sqlite")
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	if _, err := os.Stat(deployment); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	r, err := sqlitedb.OpenAttachedReader(path, deploymentSchema, deployment, readers)
	if err != nil {
		return nil, err
	}
	version, err := sqlitedb.Version(r)
	if err != nil {
		sqlitedb.Close(r)
		return nil, err
	}
	return &Store{r: r, base: base, readSchema: version}, nil
}

// openAt opens the store in home relative to base, the home its workspace
// roots are read and written against.
func openAt(home, base string) (*Store, error) {
	path := filepath.Join(home, "data", "store.sqlite")
	deployment, err := prepareDeployment(home)
	if err != nil {
		return nil, fmt.Errorf("store: deployment: %w", err)
	}
	g, err := sqlitedb.OpenAttached(path, deploymentSchema, deployment)
	if err != nil {
		return nil, err
	}
	if err := prepareCatalog(g); err != nil {
		sqlitedb.Close(g)
		return nil, fmt.Errorf("store: prepare deployment catalog: %w", err)
	}
	if err := migrateStore(g); err != nil {
		sqlitedb.Close(g)
		return nil, fmt.Errorf("store: %s: %w", path, err)
	}
	if err := alignCatalogRevision(g); err != nil {
		sqlitedb.Close(g)
		return nil, fmt.Errorf("store: align deployment catalog revision: %w", err)
	}
	if err := normalizeRoots(g, base); err != nil {
		sqlitedb.Close(g)
		return nil, fmt.Errorf("store: %s: %w", path, err)
	}
	r, err := sqlitedb.OpenAttachedReader(path, deploymentSchema, deployment, readers)
	if err != nil {
		sqlitedb.Close(g)
		return nil, err
	}
	s := &Store{g: g, r: r, feed: store.NewFeed(), base: base,
		writes: make(chan write), quit: make(chan struct{}), wrote: make(chan struct{})}
	go s.write()
	return s, nil
}

func migrateStore(g *gorm.DB) error {
	version, err := sqlitedb.Version(g)
	if err != nil {
		return err
	}
	var secureDelete int
	if err := g.Raw("PRAGMA main.secure_delete").Scan(&secureDelete).Error; err != nil {
		return err
	}
	if err := sqlitedb.Migrate(g, migrations, "migrations"); err != nil {
		return err
	}
	if err := g.Exec(fmt.Sprintf("PRAGMA main.secure_delete = %d", secureDelete)).Error; err != nil {
		return err
	}
	// Migration 47 archives the old log. New databases have no history to
	// preserve. Never drop a populated archive, even on a concurrent open.
	if version < 47 {
		return g.Transaction(func(tx *gorm.DB) error {
			if !tx.Migrator().HasTable("legacy_entries") {
				return nil
			}
			var used bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM legacy_entries)").Scan(&used).Error; err != nil || used {
				return err
			}
			return tx.Exec("DROP TABLE legacy_entries").Error
		})
	}
	return nil
}

const readers = 4

var errClosed = errors.New("store: closed")

func (s *Store) Close() error {
	if s.g == nil {
		return sqlitedb.Close(s.r)
	}
	s.closing.Do(func() { close(s.quit) })
	<-s.wrote
	s.feed.Close()
	return errors.Join(sqlitedb.Close(s.r), sqlitedb.Close(s.g))
}

func (s *Store) Gorm() *gorm.DB { return s.g }

func (s *Store) Feed() *store.Feed { return s.feed }

func (s *Store) Fence(epoch int64) error {
	if s.g == nil {
		return errors.New("store: opened read-only")
	}
	res := s.g.Exec(`INSERT INTO shard_epoch(id, epoch) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET epoch = excluded.epoch WHERE shard_epoch.epoch <= excluded.epoch`, epoch)
	if res.Error != nil {
		return fmt.Errorf("store: fence the shard: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return store.ErrShardLost
	}
	s.epoch.Store(epoch)
	return nil
}

func (s *Store) Read(ctx context.Context, fn func(store.Reader) error) error {
	return s.r.WithContext(ctx).Transaction(func(g *gorm.DB) error { return fn(reader{g: g, base: s.base, schema: s.readSchema}) })
}

type write struct {
	ctx  context.Context
	fn   func(store.Tx) error
	done chan outcome
}

type outcome struct {
	err      error
	panicked any
}

func (s *Store) Update(ctx context.Context, fn func(store.Tx) error) error {
	if s.g == nil {
		return errors.New("store: opened read-only")
	}
	w := write{ctx: ctx, fn: fn, done: make(chan outcome, 1)}
	select {
	case s.writes <- w:
	case <-s.quit:
		return errClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	out := <-w.done
	if out.panicked != nil {
		panic(out.panicked)
	}
	return out.err
}

func (s *Store) write() {
	defer close(s.wrote)
	for {
		select {
		case w := <-s.writes:
			s.commit(w)
		case <-s.quit:
			return
		}
	}
}

func (s *Store) commit(w write) {
	var events []store.Event
	defer func() {
		if p := recover(); p != nil {
			w.done <- outcome{panicked: p}
		}
	}()
	err := s.g.WithContext(w.ctx).Transaction(func(g *gorm.DB) error {
		if mine := s.epoch.Load(); mine != 0 {
			var current int64
			if err := g.Raw("SELECT epoch FROM shard_epoch WHERE id = 1").Scan(&current).Error; err != nil {
				return fmt.Errorf("store: check the shard's epoch: %w", err)
			}
			if current != mine {
				return store.ErrShardLost
			}
		}
		t := &tx{reader: reader{g: g, base: s.base}, views: map[string]conversation.View{}, threads: map[string]*pending{}}
		if err := w.fn(t); err != nil {
			return err
		}
		var err error
		if events, err = t.events(); err != nil || len(events) == 0 {
			return err
		}
		seq, err := t.commitSeq()
		if err != nil {
			return err
		}
		for i := range events {
			events[i].Seq = seq
		}
		return nil
	})
	if err != nil || len(events) == 0 {
		w.done <- outcome{err: err}
		return
	}
	s.feed.Publish(events, func() { w.done <- outcome{} })
}

func notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return store.ErrNotFound
	}
	return err
}
