package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
)

func TestNotesAreKeptByPlaceAndATopicOncePerPlace(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	now := time.Now().UTC()
	at := func(id string, p memory.Place, topic string) memory.Memory {
		origin := ""
		if p == memory.GlobalPlace {
			origin = "w"
		}
		return memory.Memory{ID: id, User: "u", Place: p, Origin: origin, Topic: topic, Kind: memory.Fact, Text: id,
			Status: memory.Active, Sources: []memory.Source{{Thread: "th", Item: "m1"}}, Created: now, Updated: now}
	}
	var heard []store.Event
	s.Feed().Subscribe("u", func(e store.Event) { heard = append(heard, e) })
	update(t, s, func(tx store.Tx) error {
		for _, m := range []memory.Memory{at("g", memory.GlobalPlace, "editor"), at("w", memory.Local("w"), "editor"), at("x", memory.Local("x"), "build")} {
			if err := tx.PutMemory(m); err != nil {
				return err
			}
		}
		return nil
	})
	if len(heard) != 3 || heard[0].Owned == nil || heard[0].Owned.Memory == nil || heard[0].Owned.Memory.ID != "g" {
		t.Fatalf("heard %+v", heard)
	}
	got := read(t, s, func(r store.Reader) ([]memory.Memory, error) {
		return r.Memories("u", memory.GlobalPlace, memory.Local("w"))
	})
	if len(got) != 2 || got[0].Sources[0] != (memory.Source{Thread: "th", Item: "m1"}) || !got[0].Updated.Equal(now) {
		t.Fatalf("at two places: %+v", got)
	}
	if all := read(t, s, func(r store.Reader) ([]memory.Memory, error) { return r.Memories("u") }); len(all) != 3 {
		t.Errorf("every place: %d", len(all))
	}
	err := s.Update(context.Background(), func(tx store.Tx) error { return tx.PutMemory(at("dup", memory.Local("w"), "editor")) })
	if err == nil {
		t.Error("two notes at one place share a topic")
	}
	if _, err := s.readMemory("v", "g"); err == nil {
		t.Error("a note is read by another user")
	}
}

func (s *Store) readMemory(owner, id string) (memory.Memory, error) {
	var m memory.Memory
	err := s.Read(context.Background(), func(r store.Reader) (err error) { m, err = r.Memory(owner, id); return err })
	return m, err
}

func TestEndedTurnsAreReadInTheOrderTheyEnded(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "b")
	start(t, s, "u", "a")
	end := func(thread string) {
		update(t, s, func(tx store.Tx) error {
			_, err := tx.Append(thread, conversation.Entry{Turn: "t1", Body: conversation.TurnEnded{Status: conversation.Completed}})
			return err
		})
	}
	end("b")
	update(t, s, func(tx store.Tx) error {
		if _, err := tx.Append("a", conversation.Entry{Turn: "t1", Body: conversation.TurnEnded{Status: conversation.Completed}}); err != nil {
			return err
		}
		return tx.SetMemoryState("u", memory.State{Cursor: memory.Cursor{Seq: 1}, Skipped: 2})
	})
	ended := read(t, s, func(r store.Reader) ([]memory.Cursor, error) { return r.EndedTurns("u", memory.Cursor{}, 10) })
	if len(ended) != 2 || ended[0].Thread != "b" || ended[1].Thread != "a" || ended[0].Seq >= ended[1].Seq {
		t.Fatalf("ended %+v", ended)
	}
	if after := read(t, s, func(r store.Reader) ([]memory.Cursor, error) { return r.EndedTurns("u", ended[0], 10) }); len(after) != 1 || after[0] != ended[1] {
		t.Errorf("after the first: %+v", after)
	}
	state := read(t, s, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	if state.Cursor.Seq != 1 || state.Skipped != 2 {
		t.Errorf("state %+v", state)
	}
	if none := read(t, s, func(r store.Reader) (memory.State, error) { return r.MemoryState("v") }); none.Cursor != (memory.Cursor{}) {
		t.Errorf("a user never read: %+v", none)
	}
}

func TestPendingTurnsCountArchivedConversations(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "live")
	start(t, s, "u", "old")
	for _, thread := range []string{"live", "old"} {
		update(t, s, func(tx store.Tx) error {
			_, err := tx.Append(thread, conversation.Entry{Turn: "t1", Body: conversation.TurnEnded{Status: conversation.Completed}})
			return err
		})
	}
	update(t, s, func(tx store.Tx) error {
		th, err := tx.Thread("old")
		if err != nil {
			return err
		}
		at := time.Now().UTC()
		th.Archived = &at
		return tx.UpdateThread(th)
	})
	if n := read(t, s, func(r store.Reader) (int64, error) { return r.PendingTurns("u", memory.Cursor{}) }); n != 2 {
		t.Fatalf("pending turns %d, want both conversations", n)
	}
	ended := read(t, s, func(r store.Reader) ([]memory.Cursor, error) { return r.EndedTurns("u", memory.Cursor{}, 10) })
	if len(ended) != 2 {
		t.Fatalf("ended %+v", ended)
	}
	if n := read(t, s, func(r store.Reader) (int64, error) { return r.PendingTurns("u", ended[0]) }); n != 1 {
		t.Errorf("pending turns %d after the live one, want the archived conversation's turn still counted", n)
	}
}

// Tests that restore an old user_version must also restore the table shape.
func downgradeToV36(t *testing.T, s *Store) {
	t.Helper()
	downgradeToV39(t, s)
	if err := s.g.Exec("DROP TABLE radar_items").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.g.Exec("ALTER TABLE threads DROP COLUMN next_connection").Error; err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"applies_to", "keywords", "evidence_seq", "verified_preference", "profile", "usage_count", "last_used_at"} {
		if err := s.g.Exec("ALTER TABLE memories DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestMemoryUpgradePreservesUserChangesAndRetiresToolOnlyPreferences(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	start(t, s, "u", "th")
	update(t, s, func(tx store.Tx) error {
		if _, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: "t1", Item: "tool", Body: conversation.ToolCall{Tool: "edit_file", Arguments: "{}", Response: "r"}}); err != nil {
			return err
		}
		for _, id := range []string{"tool", "direct", "manual"} {
			source := "tool"
			if id == "direct" {
				source = "m1"
			}
			if err := tx.PutMemory(memory.Memory{ID: id, Place: memory.GlobalPlace, Origin: "w", User: "u", Kind: memory.Preference, Topic: id, Text: "Uses TypeScript", UserEdited: id == "manual", Status: memory.Active, Created: time.Now(), Updated: time.Now(), Sources: []memory.Source{{Thread: "th", Item: source}}}); err != nil {
				return err
			}
		}
		return nil
	})
	downgradeToV36(t, s)
	if err := s.g.Exec("PRAGMA user_version=36").Error; err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(t, home)
	for id, want := range map[string]memory.Status{"tool": memory.Retired, "direct": memory.Active, "manual": memory.Active} {
		m, err := s.readMemory("u", id)
		if err != nil || m.Status != want || len(m.Sources) != 1 {
			t.Fatalf("upgraded %s: %+v %v", id, m, err)
		}
	}
}

func TestExplicitUseSurvivesAnUpdateFromAnOlderSnapshot(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	at := time.Now().UTC()
	m := memory.Memory{ID: "m", Place: memory.Local("w"), User: "u", Kind: memory.Fact, Topic: "build", Text: "use make", Status: memory.Active, Created: at, Updated: at}
	update(t, s, func(tx store.Tx) error { return tx.PutMemory(m) })
	update(t, s, func(tx store.Tx) error { return tx.UseMemories("u", []string{"m", "m"}, at) })
	m.Text = "use make all"
	update(t, s, func(tx store.Tx) error { return tx.PutMemory(m) })
	got, err := s.readMemory("u", "m")
	if err != nil || got.UsageCount != 1 || got.LastUsedAt == nil || !got.LastUsedAt.Equal(at) || got.Text != m.Text {
		t.Fatalf("use: %+v, %v", got, err)
	}
}

func downgradeToV49(t *testing.T, s *Store) {
	t.Helper()
	if err := s.g.Exec("DROP TRIGGER invalidate_memory_embedding; DROP TABLE memory_embeddings; PRAGMA user_version=49").Error; err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddingMigrationAndInvalidation(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	start(t, s, "u", "th")
	downgradeToV49(t, s)
	now := time.Now().UTC()
	m := memory.Memory{User: "u", ID: "a", Topic: "design", Text: "Minimal", Status: memory.Active, Kind: memory.Fact, Place: memory.Local("w"), Created: now, Updated: now}
	update(t, s, func(tx store.Tx) error { return tx.PutMemory(m) })
	s.Close()
	s = open(t, home)
	pending := read(t, s, func(r store.Reader) ([]memory.Memory, error) { return r.MissingEmbeddings("v1", "", 2) })
	if len(pending) != 1 || pending[0].Text != m.Text {
		t.Fatalf("lost note on migration: %+v", pending)
	}
	write := func(source memory.Memory) {
		update(t, s, func(tx store.Tx) error { return tx.PutMemoryEmbedding(source, "v1", []byte{0, 0, 128, 63}) })
	}
	count := func(want int) {
		t.Helper()
		got := read(t, s, func(r store.Reader) ([]store.MemoryEmbedding, error) {
			return r.MemoryEmbeddings("u", "v1", memory.Local("w"))
		})
		if len(got) != want {
			t.Fatalf("got %d vectors, want %d", len(got), want)
		}
	}
	write(m)
	count(1)
	edited, err := memory.Edit(m, "More color", now)
	if err != nil {
		t.Fatal(err)
	}
	update(t, s, func(tx store.Tx) error { return tx.PutMemory(edited) })
	write(m) // Late result even though the clock did not advance.
	count(0)
	write(edited)
	count(1)
	update(t, s, func(tx store.Tx) error { return tx.PutMemory(memory.Forget(edited, now)) })
	write(edited)
	var n int64
	if err := s.g.Table("memory_embeddings").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("forgotten vector still stored: %d, %v", n, err)
	}
}
