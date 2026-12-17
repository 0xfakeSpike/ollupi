package sqlite

import (
	"errors"
	"testing"

	c "github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestRecentMessagesLimitsTurnsBeforeReadingItems(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	update(t, s, func(tx store.Tx) error {
		return tx.Advance("th",
			c.Entry{Turn: "t1", Body: c.TurnEnded{Status: c.Completed}},
			c.Entry{Turn: "t2", Body: c.TurnQueued{}},
			c.Entry{Turn: "t2", Item: "question", Body: c.UserMessage{Text: "hi"}},
			c.Entry{Turn: "t2", Body: c.ModelResponded{Response: "r"}},
			c.Entry{Turn: "t2", Item: "call", Body: c.ToolCall{Response: "r", Tool: "read_file"}},
			c.Entry{Turn: "t2", Item: "call", Body: c.ToolResult{Output: []byte(`"result"`)}},
			c.Entry{Turn: "t2", Item: "answer", Body: c.AgentMessage{Text: "hello", Response: "r"}},
			c.Entry{Turn: "t2", Body: c.TurnEnded{Status: c.Completed}},
			c.Entry{Turn: "t3", Body: c.TurnQueued{}},
		)
	})
	// Valid JSON of the wrong type in an older row catches an accidental
	// full-history decode even if callers later slice the result.
	if err := s.g.Exec(`UPDATE items SET body='[]' WHERE thread_id='th' AND id='m1'`).Error; err != nil {
		t.Fatal(err)
	}
	page := read(t, s, func(r store.Reader) (store.Page, error) { return r.RecentMessages("th", 2) })
	if len(page.Turns) != 2 || page.Turns[0].ID != "t2" || page.Turns[1].ID != "t3" || len(page.Items) != 2 || page.Items[0].ID != "question" || page.Items[1].ID != "answer" {
		t.Fatalf("unexpected page %+v", page)
	}
	item, ok := read2(t, s, func(r store.Reader) (c.Item, bool, error) { return r.LookupItem("th", "call") })
	if !ok || item.Result == nil || string(item.Result.Output) != `"result"` {
		t.Fatalf("historical result %+v", item)
	}
	if _, ok := read2(t, s, func(r store.Reader) (c.Item, bool, error) { return r.LookupItem("other", "call") }); ok {
		t.Fatal("item escaped its thread")
	}
}

func TestAttachmentReferencesSurviveUpgradeAndFollowThreadDeletion(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	start(t, s, "u", "th")
	start(t, s, "u", "other")
	update(t, s, func(tx store.Tx) error {
		return tx.Advance("th",
			c.Entry{Turn: "t1", Item: "upload", Body: c.UserMessage{Attachments: []c.Attachment{{ID: "doc", File: "a"}, {ID: "photo", File: "old"}}}},
			c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "r"}},
			c.Entry{Turn: "t1", Item: "call", Body: c.ToolCall{Tool: "browser_x_photo", Response: "r"}},
		)
	})
	update(t, s, func(tx store.Tx) error {
		return tx.Advance("th",
			c.Entry{Turn: "t1", Item: "call", Body: c.ToolResult{Attachments: []c.Attachment{{ID: "other", File: "b"}, {ID: "photo", File: "new"}, {ID: "photo", File: "duplicate"}}}},
			c.Entry{Turn: "t1", Body: c.TurnEnded{Status: c.Completed}},
		)
	})
	check := func() {
		t.Helper()
		for id, file := range map[string]string{"doc": "a", "photo": "new", "other": "b"} {
			att := read(t, s, func(r store.Reader) (c.Attachment, error) { return r.Attachment("th", id) })
			if att.File != file {
				t.Fatalf("attachment %s = %+v, want %s", id, att, file)
			}
		}
		if err := s.Read(t.Context(), func(r store.Reader) error { _, err := r.Attachment("other", "photo"); return err }); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("other thread: %v", err)
		}
	}
	check()
	// Reopen the test database at the last version without attachment references.
	downgradeToV43(t, s)
	if err := s.g.Exec("DROP TABLE attachment_refs; PRAGMA user_version=41").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, home)
	check()
	update(t, s, func(tx store.Tx) error { return tx.DeleteThread("th") })
	var count int
	if err := s.g.Raw("SELECT count(*) FROM attachment_refs").Scan(&count).Error; err != nil || count != 0 {
		t.Fatalf("remaining references %d: %v", count, err)
	}
}
