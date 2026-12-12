package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestStoreRoot(t *testing.T) {
	cases := []struct{ root, base, stored string }{
		{"/Users/one/Desktop/app", "/Users/one", "~/Desktop/app"},
		{"/Users/one", "/Users/one", "~"},
		{"/Users/one/Desktop/app", "", "/Users/one/Desktop/app"},
		{"/Users/one/Desktop/app", "/Users/two", "/Users/one/Desktop/app"},
		{"/Volumes/work/app", "/Users/one", "/Volumes/work/app"},
		{"/Users/onex/app", "/Users/one", "/Users/onex/app"},
	}
	for _, c := range cases {
		if got := storeRoot(c.root, c.base); got != c.stored {
			t.Errorf("storeRoot(%q, %q) = %q, want %q", c.root, c.base, got, c.stored)
		}
		if got := readRoot(c.stored, c.base); got != filepath.Clean(c.root) {
			t.Errorf("readRoot(%q, %q) = %q, want %q", c.stored, c.base, got, c.root)
		}
	}
}

// The same store, opened on a machine whose user is someone else: the rows
// still name their folders, now under that user's home.
func TestWorkspaceRootsTravel(t *testing.T) {
	home := t.TempDir()
	s := openFor(t, home, "/Users/one")
	putRoot(t, s, "w1", "/Users/one/Desktop/app")
	s.Close()

	moved := openFor(t, home, "/Users/two")
	if root := rootOf(t, moved, "w1"); root != "/Users/two/Desktop/app" {
		t.Errorf("root = %q, want %q", root, "/Users/two/Desktop/app")
	}
}

func TestPrelinkedWorkspacesSurviveSchemaUpgrade(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	downgradeMemorySchema(t, s)
	putRoot(t, s, "w1", "/srv/project")
	const repo = "git@github.com:owner/project.git"
	if err := s.g.Exec("INSERT INTO workspace_repositories(workspace_id, github_url) VALUES ('w1', ?)", repo).Error; err != nil {
		t.Fatal(err)
	}
	// The association table can be populated while the installed server is
	// still on v29. Migration 30 must keep those associations on first open.
	for _, sql := range []string{
		"ALTER TABLE workspaces ADD COLUMN moving_to TEXT NOT NULL DEFAULT ''",
		"DROP INDEX threads_environment",
		"ALTER TABLE threads DROP COLUMN environment_id",
		"PRAGMA user_version = 29",
	} {
		if err := s.g.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if err := s.g.Exec(`INSERT INTO threads (id, user_id, title, workspace_id, created_at, updated_at)
        VALUES ('t1', 'a', 'Kept thread', 'w1', ?, ?)`, now, now).Error; err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened := open(t, home)
	w := read(t, reopened, func(r store.Reader) (account.Workspace, error) { return r.Workspace("a", "w1") })
	if w.GitHubURL != repo || w.Root != "/srv/project" {
		t.Fatalf("workspace after upgrade: %+v", w)
	}
	th := read(t, reopened, func(r store.Reader) (store.Thread, error) { return r.Thread("t1") })
	if th.Workspace != "w1" || th.Environment != "here-a" {
		t.Fatalf("conversation after upgrade: %+v", th)
	}
	var broken int
	if err := reopened.g.Raw("SELECT count(*) FROM pragma_foreign_key_check").Scan(&broken).Error; err != nil || broken != 0 {
		t.Fatalf("foreign keys after upgrade: %d broken, %v", broken, err)
	}
}

// A store written before roots were kept relative carries over too: opening
// it here rewrites each row once.
// On an interrupted rename only the original sandbox can locate the files.
// A failed upgrade must leave the complete v32 record available for recovery.
func TestInterruptedWorkspaceMoveSurvivesUpgradeAttempt(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	downgradeMemorySchema(t, s)
	putRoot(t, s, "w1", "/srv/original")
	if err := s.g.Exec(`
 ALTER TABLE workspaces ADD COLUMN moving_to TEXT NOT NULL DEFAULT '';
 CREATE INDEX workspaces_moving ON workspaces(id) WHERE moving_to <> '';
 UPDATE workspaces SET moving_to = '/srv/destination' WHERE id = 'w1';
 PRAGMA user_version = 32;`).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateStore(s.g); err == nil || !strings.Contains(err.Error(), "restart the previous Ollupi engine") {
		t.Fatalf("upgrade with unfinished move: %v", err)
	}
	var row struct{ Root, MovingTo string }
	if err := s.g.Raw("SELECT root, moving_to FROM workspaces WHERE id = 'w1'").Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Root != "/srv/original" || row.MovingTo != "/srv/destination" {
		t.Fatalf("lost pending paths: %+v", row)
	}
	var version int
	if err := s.g.Raw("PRAGMA user_version").Scan(&version).Error; err != nil || version != 32 {
		t.Fatalf("schema version %d: %v", version, err)
	}
	// Simulate the old engine recording the path where it found the workspace.
	if err := s.g.Exec("UPDATE workspaces SET root = moving_to, moving_to = '' WHERE id = 'w1'").Error; err != nil {
		t.Fatal(err)
	}
	s.Close()
	upgraded := open(t, home)
	if got := rootOf(t, upgraded, "w1"); got != "/srv/destination" {
		t.Fatalf("root after upgrade: %q", got)
	}
	if upgraded.g.Migrator().HasColumn("workspaces", "moving_to") {
		t.Fatal("obsolete move column still exists")
	}
}

func TestAbsoluteRootsBecomeRelative(t *testing.T) {
	home := t.TempDir()
	legacy := openFor(t, home, "")
	putRoot(t, legacy, "w1", "/Users/one/Desktop/app")
	legacy.Close()

	s := openFor(t, home, "/Users/one")
	if root := rootOf(t, s, "w1"); root != "/Users/one/Desktop/app" {
		t.Errorf("root = %q, want %q", root, "/Users/one/Desktop/app")
	}
	var stored string
	if err := s.g.Raw("SELECT root FROM workspaces WHERE id = 'w1'").Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored != "~/Desktop/app" {
		t.Errorf("stored = %q, want %q", stored, "~/Desktop/app")
	}
}

func openFor(t *testing.T, home, base string) *Store {
	t.Helper()
	s, err := openAt(home, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func putRoot(t *testing.T, s *Store, id, root string) {
	t.Helper()
	now := time.Now().UTC()
	err := s.Update(context.Background(), func(tx store.Tx) error {
		if err := tx.EnsureUser("a", account.Environment{ID: "here-" + "a", Name: "This computer", Provider: "local"}); err != nil {
			return err
		}
		return tx.PutWorkspace("a", account.Workspace{ID: id, Name: "app", Environment: "here-a", Root: root, Created: now, Updated: now})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func rootOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var root string
	err := s.Read(context.Background(), func(r store.Reader) error {
		w, err := r.Workspace("a", id)
		root = w.Root
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return root
}
