package products_test

import (
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/products"
	"github.com/0xfakeSpike/ollupi/products/radar"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
)

func TestRadarArchiveAtTurnEnd(t *testing.T) {
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	runner := run.New(st, nil, nil, nil, run.Deployment{Profile: products.Profile{}})
	update := func(t *testing.T, fn func(store.Tx) error) {
		t.Helper()
		if err := st.Update(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	update(t, func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("here", "local", nil)); err != nil {
			return err
		}
		return tx.PutWorkspace("u", account.Workspace{ID: "proj", Name: "proj", Kind: account.ProjectWorkspace, Root: t.TempDir(), Created: now, Updated: now})
	})
	for _, tc := range []struct {
		name   string
		status conversation.End
		queue  bool
	}{
		{"completed", conversation.Completed, false},
		{"interrupted", conversation.Interrupted, false},
		{"failed", conversation.Failed, false},
		{"queued", conversation.Completed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.name
			events := make(chan store.Event, 1)
			sub := st.Feed().Subscribe("u", func(e store.Event) {
				if e.Thread == id && e.Change != nil && len(e.Change.Turns) > 0 && e.Change.Turns[0].Ended != nil {
					events <- e
				}
			})
			defer sub.Close()
			update(t, func(tx store.Tx) error {
				if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: id, Workspace: "proj", Created: now, Updated: now}}); err != nil {
					return err
				}
				entries := []conversation.Entry{
					{Turn: "t", Body: conversation.TurnQueued{Role: string(agent.CompactMain)}},
					{Turn: "t", Item: "lead", Body: conversation.UserMessage{From: &conversation.Sender{Thread: "scan", Review: true}}},
					{Turn: "t", Item: "request", Body: conversation.ToolCall{Tool: radar.ArchiveSelfTool, Server: agent.ConversationsProvider, Response: "a", Arguments: `{"reason":"Duplicate"}`}},
					{Turn: "t", Item: "request", Body: conversation.ToolResult{Output: []byte(`"requested"`)}},
					{Turn: "t", Body: conversation.ModelResponded{Response: "r"}},
					{Turn: "t", Item: "answer", Body: conversation.AgentMessage{Response: "r", Text: "Duplicate."}},
				}
				if tc.queue {
					entries = append(entries, conversation.Entry{Turn: "next", Body: conversation.TurnQueued{Role: string(agent.CompactMain)}})
				}
				if _, err := tx.Append(id, entries...); err != nil {
					return err
				}
				if tc.status != conversation.Completed {
					return run.EndTurn(tx, id, "t", tc.status, "")
				}
				return nil
			})
			if tc.status == conversation.Completed {
				if err := runner.Run(t.Context(), id); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case e := <-events:
				th := e.Change.Header
				want := tc.status == conversation.Completed && !tc.queue
				if (th.Archived != nil) != want || (want && (th.Read == nil || th.Read.Before(*th.Replied))) {
					t.Fatalf("completion event %+v, want archived=%v", th, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("missing completion event")
			}
		})
	}
}
