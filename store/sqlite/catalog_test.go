package sqlite

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/sqlitedb"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestTheCatalogIsReplacedWholeInOrderAndEveryUserHearsIt(t *testing.T) {
	s := open(t, t.TempDir())
	update(t, s, func(tx store.Tx) error {
		return errors.Join(tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)), tx.EnsureUser("v", account.NewEnvironment("This computer", "local", nil)))
	})
	if got := read(t, s, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() }); len(got) != 0 {
		t.Fatalf("a new store's catalog: %+v", got)
	}
	off := false
	catalog := []account.ModelProvider{
		{ID: "zeta", API: account.OpenAI, BaseURL: "https://z/v1", APIKey: "sk-z", Models: []account.ProviderModel{
			{Name: "b", Calls: 2, Thinking: &off, Images: true, Limits: llm.Limits{Context: 1000, Output: 100, MaxInput: 800}},
			{Name: "a", Limits: llm.Limits{Context: 2000, Output: 200}},
		}},
		{ID: "alpha", API: account.Anthropic, Models: []account.ProviderModel{{Name: "c", Limits: llm.Limits{Context: 3000, Output: 300}}}},
	}
	heard := map[string]int{}
	for _, u := range []string{"u", "v"} {
		s.Feed().Subscribe(u, func(e store.Event) {
			if e.Owned != nil && e.Owned.Catalog != nil && e.User == "" && reflect.DeepEqual(*e.Owned.Catalog, catalog) {
				heard[u]++
			}
		})
	}
	update(t, s, func(tx store.Tx) error { return tx.SetCatalog(catalog) })
	if heard["u"] != 1 || heard["v"] != 1 {
		t.Fatalf("heard %v", heard)
	}
	if got := read(t, s, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() }); !reflect.DeepEqual(got, catalog) {
		t.Fatalf("the catalog read back:\n%+v\nwant\n%+v", got, catalog)
	}

	smaller := []account.ModelProvider{{ID: "alpha", API: account.Anthropic, APIKey: "k", Models: []account.ProviderModel{{Name: "c", Limits: llm.Limits{Context: 3000, Output: 300}}}}}
	update(t, s, func(tx store.Tx) error { return tx.SetCatalog(smaller) })
	if got := read(t, s, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() }); !reflect.DeepEqual(got, smaller) {
		t.Fatalf("the replaced catalog: %+v", got)
	}
	var left int64
	if err := s.g.Raw("SELECT count(*) FROM deployment.provider_models").Scan(&left).Error; err != nil || left != 1 {
		t.Fatalf("models left: %d, %v", left, err)
	}
}

func legacyCatalog(t *testing.T, home string) {
	t.Helper()
	g, err := sqlitedb.Open(filepath.Join(home, "data", "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlitedb.Close(g)
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "0032_") {
			break
		}
		path := "migrations/" + entry.Name()
		contents, err := migrations.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = &fstest.MapFile{Data: contents}
	}
	if err := sqlitedb.Migrate(g, before, "migrations"); err != nil {
		t.Fatal(err)
	}
	if err := g.Exec(`
INSERT INTO providers VALUES ('older', 0, 'openai', 'https://models.invalid', 'catalog-test-key-sentinel');
INSERT INTO provider_models VALUES
  ('older', 0, 'first', 2, 0, 1, '{"context":1000,"output":100}'),
  ('older', 1, 'second', 0, NULL, 0, '{}');
UPDATE feed SET seq = 18 WHERE id = 1;`).Error; err != nil {
		t.Fatal(err)
	}
}

func TestMoveCatalogToDeployment(t *testing.T) {
	home := t.TempDir()
	legacyCatalog(t, home)
	s := open(t, home)
	catalog := read(t, s, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() })
	if len(catalog) != 1 || catalog[0].ID != "older" || catalog[0].APIKey != "catalog-test-key-sentinel" ||
		len(catalog[0].Models) != 2 || catalog[0].Models[0].Name != "first" || catalog[0].Models[0].Calls != 2 ||
		!catalog[0].Models[0].Images || catalog[0].Models[0].Thinking == nil || *catalog[0].Models[0].Thinking ||
		catalog[0].Models[1].Name != "second" || catalog[0].Models[1].Thinking != nil {
		t.Fatalf("the migrated catalog: %+v", catalog)
	}
	if seq := read(t, s, func(r store.Reader) (int64, error) { return r.CatalogSeq() }); seq != 18 {
		t.Fatalf("catalog revision = %d, want 18", seq)
	}
	var old int
	if err := s.g.Raw("SELECT count(*) FROM main.sqlite_schema WHERE name IN ('providers', 'provider_models')").Scan(&old).Error; err != nil || old != 0 {
		t.Fatalf("legacy tables left: %d, %v", old, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "data", "deployment.sqlite")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("deployment mode: %v, %v", info, err)
	}
	main, err := os.ReadFile(filepath.Join(home, "data", "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(main, []byte("catalog-test-key-sentinel")) {
		t.Fatal("the old model API key remained in the main database file")
	}
	reopened := open(t, home)
	if got := read(t, reopened, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() }); !reflect.DeepEqual(got, catalog) {
		t.Fatal("reopening did not preserve the migrated catalog")
	}
}

func TestKeepConfiguredDeploymentWhenMigratingMain(t *testing.T) {
	home := t.TempDir()
	configured := open(t, home)
	want := []account.ModelProvider{{ID: "deployment", API: account.OpenAI, Models: []account.ProviderModel{}}}
	update(t, configured, func(tx store.Tx) error { return tx.SetCatalog(want) })
	if err := configured.Close(); err != nil {
		t.Fatal(err)
	}
	another := t.TempDir()
	legacyCatalog(t, another)
	// Simulate a user-data import into a destination with a configured catalog.
	legacy, err := os.ReadFile(filepath.Join(another, "data", "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "data", "store.sqlite"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	reopened := open(t, home)
	if got := read(t, reopened, func(r store.Reader) ([]account.ModelProvider, error) { return r.Catalog() }); !reflect.DeepEqual(got, want) {
		t.Fatal("importing main replaced the configured catalog")
	}
}

func TestCatalogRevisionMatchesChangeAndDetectsSplitRead(t *testing.T) {
	s := open(t, t.TempDir())
	ctx := context.Background()
	var notified int64
	s.Feed().SubscribeAll(func(e store.Event) {
		if e.Owned != nil && e.Owned.Catalog != nil {
			notified = e.Seq
		}
	})
	err := s.Read(ctx, func(r store.Reader) error {
		if _, err := r.Catalog(); err != nil {
			return err
		}
		if err := s.Update(ctx, func(tx store.Tx) error {
			return tx.SetCatalog([]account.ModelProvider{{ID: "changed", API: account.OpenAI}})
		}); err != nil {
			return err
		}
		_, err := r.CatalogSeq()
		return err
	})
	if !errors.Is(err, store.ErrCatalogSnapshot) {
		t.Fatalf("split WAL snapshot was accepted: %v", err)
	}
	if seq := read(t, s, func(r store.Reader) (int64, error) { return r.CatalogSeq() }); seq == 0 || seq != notified {
		t.Fatalf("catalog revision %d; notified %d", seq, notified)
	}
}
