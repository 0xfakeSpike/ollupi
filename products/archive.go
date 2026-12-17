package products

import (
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/store"
)

// Check the entire first turn both when offering archive_self and when committing the
// turn. A follow-up can arrive while the model is finishing its answer.
func radarArchive(th store.Thread, v conversation.View) (offer, requested bool) {
	if th.Parent != "" || th.Archived != nil || len(v.Turns) != 1 {
		return false, false
	}
	turn := v.Turns[0]
	if turn.CronJob != "" || (turn.Role != string(agent.FullMain) && turn.Role != string(agent.CompactMain)) {
		return false, false
	}
	review := false
	var previousCall string
	for _, it := range v.Items {
		switch it.Kind {
		case conversation.ItemUserMessage:
			if review || it.From == nil || !it.From.Review || it.From.Thread == "" {
				return false, false
			}
			review = true
		case conversation.ItemError, conversation.ItemNotice, conversation.ItemReport:
			return false, false
		case conversation.ItemToolCall:
			if !review || requested || it.Status != conversation.Done || it.Input != nil || it.Task != "" || it.Child != "" {
				return false, false
			}
			c := it.Call
			if c.Server == agent.ConversationsProvider && c.Tool == agent.ArchiveSelfTool {
				// A batched request cannot have considered the other results.
				if previousCall == c.Response || it.Result == nil {
					return false, false
				}
				requested = true
			} else if !reviewRead(c) {
				return false, false
			}
			previousCall = c.Response
		}
	}
	return review && !requested, requested
}

// A clean Git status cannot rule out writes to ignored files or directories
// outside Git. Only known reads qualify, including on non-Git workspaces.
func reviewRead(c *conversation.ToolCall) bool {
	switch c.Server {
	case agent.WorkspaceProvider:
		return c.Tool == agent.ReadFileTool || c.Tool == agent.GrepTool || c.Tool == agent.GlobTool
	case agent.BrowserProvider:
		return RadarBrowserRead(c.Tool)
	case agent.WebProvider:
		return c.Tool == "web_fetch"
	case agent.ConversationsProvider:
		return c.Tool == agent.FindConversationsTool || c.Tool == agent.ReadTraceTool
	case account.MemoryProvider:
		return c.Tool == memory.SearchTool
	case agent.PlanProvider:
		return c.Tool == agent.PlanTool
	case agent.OutputsProvider:
		return c.Tool == agent.ReadOutputTool
	case agent.LoaderProvider:
		return c.Tool == agent.LoadToolsTool
	case agent.SkillsProvider:
		return c.Tool == agent.ListSkillsTool || c.Tool == "read_skill_resource"
	}
	return false
}

// Publish the idle and archived state together. Clients see the archive
// before handling completion, so they can skip the notification.
func archiveReview(tx store.Tx, thread string) error {
	th, err := tx.Thread(thread)
	if err != nil || th.Status != conversation.ThreadIdle {
		return err
	}
	ws, err := tx.Workspace(th.User, th.Workspace)
	if err != nil || ws.Kind != account.ProjectWorkspace {
		return err
	}
	th.Archived = &th.Updated
	th.Read = th.Replied
	return tx.UpdateThread(th)
}
