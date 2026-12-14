package run

import (
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestRadarArchiveGuards(t *testing.T) {
	lead := conversation.Item{Kind: conversation.ItemUserMessage, From: &conversation.Sender{Thread: "scan", Radar: true}}
	user := conversation.Item{Kind: conversation.ItemUserMessage, Text: "archive_self"}
	call := func(provider, name string) conversation.Item {
		return conversation.Item{Kind: conversation.ItemToolCall, Status: conversation.Done, Result: &conversation.Result{},
			Call: &conversation.ToolCall{Server: provider, Tool: name, Response: name}}
	}
	archive := call(agent.ConversationsProvider, agent.ArchiveSelfTool)
	read := call(agent.WebProvider, "web_fetch")
	write := call(agent.WorkspaceProvider, agent.WriteFileTool)
	cmd := call(agent.WorkspaceProvider, agent.RunCommandTool)
	batch := call(agent.WorkspaceProvider, agent.ReadFileTool)
	batch.Call.Response = archive.Call.Response
	failed := archive
	failed.Status = conversation.Errored
	for _, tc := range []struct {
		name  string
		items []conversation.Item
	}{
		{"ordinary", []conversation.Item{user, archive}},
		{"hub", []conversation.Item{{Kind: conversation.ItemUserMessage, From: &conversation.Sender{Thread: "hub"}}, archive}},
		{"steer", []conversation.Item{lead, archive, user}},
		{"write", []conversation.Item{lead, write, archive}},
		{"command", []conversation.Item{lead, cmd, archive}},
		{"unknown", []conversation.Item{lead, call("custom", "read_file"), archive}},
		{"other provider", []conversation.Item{lead, call("custom", agent.ArchiveSelfTool)}},
		{"failed call", []conversation.Item{lead, failed}},
		{"batched", []conversation.Item{lead, batch, archive}},
		{"continued", []conversation.Item{lead, archive, read}},
		{"limit", []conversation.Item{lead, archive, {Kind: conversation.ItemNotice}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := conversation.View{Turns: []conversation.Turn{{Role: string(agent.CompactMain)}}, Items: tc.items}
			if offer, requested := radarArchive(store.Thread{}, v); offer || requested {
				t.Fatalf("offer=%v requested=%v", offer, requested)
			}
		})
	}
}

func TestRadarArchiveAtTurnEnd(t *testing.T) {
	f := setup(t, nil)
	now := time.Now()
	f.update(func(tx store.Tx) error {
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
			sub := f.st.Feed().Subscribe("u", func(e store.Event) {
				if e.Thread == id && e.Change != nil && len(e.Change.Turns) > 0 && e.Change.Turns[0].Ended != nil {
					events <- e
				}
			})
			defer sub.Close()
			f.update(func(tx store.Tx) error {
				if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: id, Workspace: "proj", Created: now, Updated: now}}); err != nil {
					return err
				}
				entries := []conversation.Entry{
					{Turn: "t", Body: conversation.TurnQueued{Role: string(agent.CompactMain)}},
					{Turn: "t", Item: "lead", Body: conversation.UserMessage{From: &conversation.Sender{Thread: "scan", Radar: true}}},
					{Turn: "t", Item: "request", Body: conversation.ToolCall{Tool: agent.ArchiveSelfTool, Server: agent.ConversationsProvider, Response: "a", Arguments: `{"reason":"Duplicate"}`}},
					{Turn: "t", Item: "request", Body: conversation.ToolResult{Output: []byte(`"requested"`)}},
				}
				if tc.queue {
					entries = append(entries, conversation.Entry{Turn: "next", Body: conversation.TurnQueued{Role: string(agent.CompactMain)}})
				}
				if _, err := tx.Append(id, entries...); err != nil {
					return err
				}
				return EndTurn(tx, id, "t", tc.status, "")
			})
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
