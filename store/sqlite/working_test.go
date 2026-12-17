package sqlite

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	c "github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestWorkingViewKeepsOpenTurnsAndIndexedHistory(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	for i := 1; i <= 8; i++ {
		turn := fmt.Sprint("t", i)
		next := fmt.Sprint("t", i+1)
		err := s.Update(t.Context(), func(tx store.Tx) error {
			if err := tx.Advance("th", c.Entry{Turn: turn, Body: c.TurnEnded{Status: c.Completed}},
				c.Entry{Turn: next, Body: c.TurnQueued{Role: string(agent.FullMain)}},
				c.Entry{Turn: next, Item: fmt.Sprint("msg", i+1), Body: c.UserMessage{Text: "hi"}}); err != nil {
				return err
			}
			if i == 1 {
				return tx.Advance("th", c.Entry{Turn: next, Item: "image", Body: c.UserMessage{Attachments: []c.Attachment{{Kind: "image"}}}})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	err := s.Update(t.Context(), func(tx store.Tx) error {
		if err := tx.Advance("th",
			c.Entry{Turn: "t9", Body: c.ModelResponded{Response: "r"}},
			c.Entry{Turn: "t9", Item: "call", Body: c.ToolCall{Response: "r", Tool: "read_file"}},
			c.Entry{Turn: "t10", Body: c.TurnQueued{}},
			c.Entry{Turn: "t10", Item: "queued", Body: c.UserMessage{Text: "later"}},
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Compare both projections after crossing a transaction boundary.
	err = s.Update(t.Context(), func(tx store.Tx) error {
		full, err := tx.View("th")
		if err != nil {
			return err
		}
		short, err := tx.WorkingView("th")
		if err != nil {
			return err
		}
		role, _ := agent.RoleOf(agent.FullMain)
		if len(full.Turns) != 10 || len(short.Turns) != 3 || short.Turns[0].ID != "t8" || len(short.Items) != 3 || len(short.Responses) != 1 || !reflect.DeepEqual(agent.Next(full, role), agent.Next(short, role)) {
			t.Errorf("unexpected working view %+v", short)
		}
		if old, ok, err := tx.LookupTurn("th", "t2"); err != nil || !ok || old.Ended == nil {
			t.Error(old, ok, err)
		}
		if has, err := tx.HasUserImages("th"); err != nil || !has {
			t.Error("old image missing", err)
		}
		if err := tx.Advance("th", c.Entry{Turn: "t9", Item: "call", Body: c.ToolStarted{}}); err != nil {
			return err
		}
		v, err := tx.View("th")
		it, _ := v.ItemOf("call")
		if it.Status != c.InProgress {
			t.Error("full view stale after working write")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []c.Entry{
		{Turn: "t2", Body: c.TurnQueued{}},
		{Turn: "t9", Item: "image", Body: c.UserMessage{Text: "duplicate"}},
	} {
		if err := s.Update(t.Context(), func(tx store.Tx) error { return tx.Advance("th", entry) }); !errors.Is(err, c.ErrRefused) {
			t.Errorf("reused closed id: %v", err)
		}
	}
	var ord []int
	if err := s.g.Raw("SELECT ord FROM turns WHERE thread_id='th' ORDER BY ord").Scan(&ord).Error; err != nil {
		t.Fatal(err)
	}
	for i, n := range ord {
		if i != n {
			t.Fatal(ord)
		}
	}
}
