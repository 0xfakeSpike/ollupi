package products

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestRadarArchiveGuards(t *testing.T) {
	lead := conversation.Item{Kind: conversation.ItemUserMessage, From: &conversation.Sender{Thread: "scan", Review: true}}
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
