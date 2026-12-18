package sqlite

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/store"
)

func downgradeToV39(t *testing.T, s *Store) {
	t.Helper()
	downgradeToV43(t, s)
	if err := s.g.Exec(`DROP TABLE hub_starts; DROP INDEX threads_current_hub;
 ALTER TABLE threads DROP COLUMN hub_current; PRAGMA user_version = 39;`).Error; err != nil {
		t.Fatal(err)
	}
}

func TestHubUpgradePinsOneConversationAndKeepsHistory(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	putRoot(t, s, "hub", "/srv/hub")
	downgradeToV39(t, s)
	if err := s.g.Exec(`UPDATE workspaces SET kind='hub' WHERE id='hub';
 INSERT INTO threads(id,user_id,workspace_id,created_at,updated_at,archived_at,parent_id) VALUES
 ('old','a','hub','2025-01-01','2025-01-01',NULL,NULL),
 ('main','a','hub','2025-01-01','2025-02-01',NULL,NULL),
 ('archived','a','hub','2025-01-01','2025-03-01','2025-03-01',NULL),
 ('child','a','hub','2025-01-01','2025-04-01',NULL,'old');`).Error; err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(t, home)
	if err := s.g.Exec("UPDATE threads SET updated_at='2026-01-01' WHERE id='old'").Error; err != nil {
		t.Fatal(err)
	}
	listed := func() []store.Thread {
		return read(t, s, func(r store.Reader) ([]store.Thread, error) {
			rows, _, err := r.Threads("a", store.ThreadFilter{Limit: 10})
			return rows, err
		})
	}
	rows := listed()
	if len(rows) != 1 || rows[0].ID != "main" {
		t.Fatalf("after migration: %+v", rows)
	}
	old := read(t, s, func(r store.Reader) (store.Thread, error) { return r.Thread("old") })
	if old.Archived != nil || old.WorkspaceCurrent == nil || *old.WorkspaceCurrent {
		t.Fatalf("old: %+v", old)
	}
	if err := s.Update(t.Context(), func(tx store.Tx) error {
		old.WorkspaceCurrent = new(true)
		return tx.UpdateThread(old)
	}); err == nil {
		t.Fatal("accepted second current conversation")
	}

	update(t, s, func(tx store.Tx) error { return tx.DeleteThread("main") })
	if got := listed(); len(got) != 0 {
		t.Fatalf("history became current after deletion: %+v", got)
	}
	update(t, s, func(tx store.Tx) error { return tx.UpdateThread(old) })
	if got := listed(); len(got) != 1 || got[0].ID != "old" {
		t.Fatalf("failed to select after deletion: %+v", got)
	}
}
