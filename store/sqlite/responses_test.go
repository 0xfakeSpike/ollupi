package sqlite

import (
	"errors"
	"reflect"
	"testing"
	"time"

	c "github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/store"
)

// Restore the v46 response layout, including the matching timestamps that
// only the event log used to hold. Other old-schema fixtures use this too.
func downgradeToV46(t *testing.T, s *Store) {
	t.Helper()
	downgradeToV48(t, s)
	if err := s.g.Exec(`
ALTER TABLE threads ADD COLUMN hub_current INTEGER CHECK(hub_current IN (0,1));
CREATE UNIQUE INDEX threads_current_hub ON threads(workspace_id) WHERE hub_current=1;
DROP TABLE workspace_thread_selection;
CREATE TABLE entries (
 thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
 seq INTEGER NOT NULL, turn_id TEXT NOT NULL, item_id TEXT NOT NULL DEFAULT '',
 at DATETIME NOT NULL, kind TEXT NOT NULL, body TEXT NOT NULL CHECK(json_valid(body)),
 PRIMARY KEY(thread_id,seq)
);
CREATE INDEX entries_turn ON entries(turn_id,kind);
CREATE INDEX entries_model_responded ON entries(thread_id,seq) WHERE kind='modelResponded';
INSERT INTO entries(thread_id,seq,turn_id,at,kind,body)
 SELECT thread_id,seq,turn_id,at,'modelResponded',
        json_set(json_remove(body,'$.ID','$.Turn','$.Seq'),'$.Response',id)
 FROM responses;
DROP INDEX responses_turn_seq;
DROP INDEX responses_thread_seq;
ALTER TABLE responses DROP COLUMN turn_id;
ALTER TABLE responses DROP COLUMN at;
CREATE INDEX responses_thread_seq ON responses(thread_id,seq);
CREATE INDEX responses_turn_seq ON responses(thread_id,json_extract(body,'$.Turn'),seq);
PRAGMA user_version=46;`).Error; err != nil {
		t.Fatal(err)
	}
}

func TestTurnHeaderWritesAndResponseHistory(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	start(t, s, "u", "th")
	if s.g.Migrator().HasTable("entries") || s.g.Migrator().HasTable("legacy_entries") {
		t.Fatal("new store has an event log")
	}
	if err := s.g.Exec(`CREATE TEMP TABLE writes(changed INTEGER);
CREATE TEMP TRIGGER count_turn AFTER UPDATE ON turns BEGIN
  INSERT INTO writes VALUES (new.body <> old.body);
END;`).Error; err != nil {
		t.Fatal(err)
	}
	var changes []store.Change
	sub := s.Feed().Subscribe("u", func(e store.Event) {
		if e.Change != nil {
			changes = append(changes, *e.Change)
		}
	})
	advance := func(entries ...c.Entry) {
		t.Helper()
		update(t, s, func(tx store.Tx) error { return tx.Advance("th", entries...) })
	}
	one := c.ModelResponded{Response: "r1", Usage: c.Usage{InputTokens: 12}, Stats: c.ContextStats{Model: "m", Connection: "p/m"}, Native: []byte("native")}
	two := c.ModelResponded{Response: "r2", Usage: c.Usage{OutputTokens: 3}, Compaction: true}
	advance(c.Entry{Turn: "t1", Body: one}, c.Entry{Turn: "t1", Item: "tool", Body: c.ToolCall{Tool: "read_file", Response: "r1"}})
	advance(c.Entry{Turn: "t1", Item: "tool", Body: c.ToolStarted{}})
	advance(c.Entry{Turn: "t1", Item: "tool", Body: c.ToolResult{Output: []byte(`"ok"`)}})
	advance(c.Entry{Turn: "t1", Body: two})
	advance(c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "empty"}})
	advance(c.Entry{Turn: "t1", Item: "more", Body: c.UserMessage{Text: "continue"}})
	advance(c.Entry{Turn: "t1", Body: c.TurnEnded{Status: c.Completed}})
	want := []c.ResponseUsage{{Response: "r1", Usage: one.Usage, Stats: one.Stats}, {Response: "r2", Usage: two.Usage}, {Response: "empty"}}
	if len(changes) != 7 || len(changes[1].Entries) != 1 || changes[1].Entries[0].Seq != 5 ||
		!reflect.DeepEqual(changes[2].Turns[0].Responses, want[:1]) || !reflect.DeepEqual(changes[6].Turns[0].Responses, want) {
		t.Fatal("wrong feed history", changes)
	}
	var writes []int
	if err := s.g.Raw("SELECT changed FROM writes").Scan(&writes).Error; err != nil || !reflect.DeepEqual(writes, []int{1, 1, 1}) {
		t.Fatalf("expected only two nonzero usage changes and the end to update a turn: %v %v", writes, err)
	}
	var n int
	if err := s.g.Raw("SELECT count(*) FROM turns WHERE json_type(body,'$.Responses') IS NOT NULL").Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("persisted duplicate response detail: %d %v", n, err)
	}
	sub.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, home)
	v := view(t, s, "th")
	if v.Head != 10 || v.Turns[0].Usage != one.Usage.Plus(two.Usage) || !reflect.DeepEqual(v.Turns[0].Responses, want) || string(v.Responses[0].Native) != "native" {
		t.Fatal(v)
	}
	if err := s.Read(t.Context(), func(r store.Reader) error {
		page, more, err := r.Page("th", 0, 1)
		if err != nil {
			return err
		}
		if !more || len(page.Items) != 1 || !reflect.DeepEqual(page.Turns[0].Responses, want) {
			return errors.New("partial page lost response detail")
		}
		turn, ok, err := r.LookupTurn("th", "t1")
		if err != nil {
			return err
		}
		if !ok || !reflect.DeepEqual(turn.Responses, want) {
			return errors.New("request retry lost response detail")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradePreservesResponseTimeAndOldLog(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	start(t, s, "u", "th")
	at := time.Date(2025, 11, 12, 13, 14, 15, 123456789, time.UTC)
	update(t, s, func(tx store.Tx) error {
		return tx.Advance("th", c.Entry{Turn: "t1", At: at, Body: c.ModelResponded{Response: "r", Usage: c.Usage{InputTokens: 7}}})
	})
	downgradeToV46(t, s)
	if err := s.g.Exec(`UPDATE turns SET body=json_set(body,'$.Responses',json('[{"Response":"r","Usage":{"inputTokens":7}}]'))`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenReadOnly(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := ro.Read(t.Context(), func(r store.Reader) error {
		if _, err := r.Thread("th"); err != nil {
			return err
		}
		v, err := r.WorkingView("th")
		if err != nil {
			return err
		}
		if len(v.Responses) != 1 || v.Responses[0].ID != "r" {
			return errors.New("legacy response missing")
		}
		page, _, err := r.Page("th", 0, 1)
		if err != nil {
			return err
		}
		if len(page.Turns[0].Responses) != 1 {
			return errors.New("legacy page lost response usage")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := missing(t, ro, "th", store.UsageKey{}, 10); len(rows) != 1 || !rows[0].At.Equal(at) {
		t.Fatal(rows)
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, home)
	var n int
	if err := s.g.Raw("SELECT count(*) FROM turns WHERE json_type(body,'$.Responses') IS NOT NULL").Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("old summary not removed: %d %v", n, err)
	}
	before := view(t, s, "th")
	if len(before.Turns[0].Responses) != 1 || before.Turns[0].Responses[0].Usage.InputTokens != 7 {
		t.Fatal(before)
	}
	rows, more := missing(t, s, "", store.UsageKey{}, 10)
	if more || len(rows) != 1 || rows[0].Seq != 3 || rows[0].Turn != "t1" || !rows[0].At.Equal(at) {
		t.Fatal(rows)
	}
	update(t, s, func(tx store.Tx) error {
		if err := tx.PutUsage(store.Usage{ID: "th:3", Thread: "th", Seq: 3, User: "u", At: at, Source: store.UsageResponse}); err != nil {
			return err
		}
		return tx.Advance("th", c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "next", Compaction: true}})
	})
	rows, more = missing(t, s, "", store.UsageKey{}, 10)
	if more || len(rows) != 1 || rows[0].Seq != 4 {
		t.Fatal(rows)
	}
	if err := s.g.Raw("SELECT count(*) FROM legacy_entries").Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("old events changed: %d, %v", n, err)
	}
	update(t, s, func(tx store.Tx) error { return tx.DeleteThread("th") })
	if err := s.g.Raw("SELECT count(*) FROM legacy_entries").Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("deleted thread retained old events: %d, %v", n, err)
	}
}

func TestResponseMigrationRejectsMissingHistory(t *testing.T) {
	for _, table := range []string{"entries", "responses"} {
		t.Run(table, func(t *testing.T) {
			s := open(t, t.TempDir())
			start(t, s, "u", "th")
			update(t, s, func(tx store.Tx) error {
				return tx.Advance("th", c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "r"}})
			})
			downgradeToV46(t, s)
			if err := s.g.Exec("DELETE FROM " + table).Error; err != nil {
				t.Fatal(err)
			}
			if err := migrateStore(s.g); err == nil {
				t.Fatal("expected inconsistent upgrade to fail")
			}
			var version int
			if err := s.g.Raw("PRAGMA user_version").Scan(&version).Error; err != nil || version != 46 || !s.g.Migrator().HasTable("entries") || s.g.Migrator().HasColumn("responses", "turn_id") {
				t.Fatalf("partially migrated v%d: %v", version, err)
			}
		})
	}
}

func TestRejectedBatchRollsBackResponse(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	var events int
	sub := s.Feed().Subscribe("u", func(store.Event) { events++ })
	err := s.Update(t.Context(), func(tx store.Tx) error {
		return tx.Advance("th", c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "r", Usage: c.Usage{InputTokens: 9}}},
			c.Entry{Turn: "t1", Item: "m1", Body: c.UserMessage{Text: "duplicate"}})
	})
	sub.Close()
	v := view(t, s, "th")
	if !errors.Is(err, c.ErrRefused) || events != 0 || v.Head != 2 || len(v.Responses) != 0 || v.Turns[0].Usage.InputTokens != 0 {
		t.Fatalf("failed batch: err=%v events=%d view=%+v", err, events, v)
	}
}
