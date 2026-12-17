// Package radar defines the feed scanner and project review policy.
package radar

import (
	"slices"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

const (
	Main            agent.Name = "radar-main-agent"
	Provider                   = "radar"
	ArchiveSelfTool            = "archive_self"
	ProjectsTool               = "radar_projects"
	DecideTool                 = "radar_decide"
)

// Explicitly opt in to reading tools. New browser actions must not silently
// acquire access to an unattended account.
var radarBrowserReads = []string{
	"browser_x_feed", "browser_x_photo",
	"browser_tabs", "browser_snapshot", "browser_scroll", "browser_screenshot",
	"browser_navigate", "browser_open", "browser_back",
}

var radarTools = slices.Concat(radarBrowserReads, []string{ProjectsTool, DecideTool})

// BrowserRead is the set of browser actions trusted for unattended reading.
func BrowserRead(name string) bool {
	return slices.Contains(radarBrowserReads, name)
}

func Role() agent.Role {
	return agent.Role{Name: Main, Kind: agent.MainKind, Rules: radarRules, Core: radarTools, OwnBrowserRules: true, FreshScheduled: true,
		Own:    []policy.Layer{{Of: "Radar", Providers: []string{Provider, agent.BrowserProvider}, OnlyTools: radarTools, Settings: policy.Settings{Rules: policy.Rules{Allow: []string{DecideTool}}}}},
		Limits: agent.Limits{MaxModelCalls: 36, MaxToolCalls: 65, MaxConsecutiveFailures: 3}}
}

// Configure receives a private map of this step's tools, before the
// deployment, user, workspace and thread limits are applied.
func Configure(th store.Thread, ws account.Workspace, v conversation.View, turn conversation.Turn, role agent.Role, specs map[string]tool.Spec) agent.Role {
	offer, _ := radarArchive(th, v)
	if offer && ws.Kind == account.ProjectWorkspace && specs[ArchiveSelfTool].Provider == agent.ConversationsProvider {
		role.Core = slices.Concat(role.Core, []string{ArchiveSelfTool})
		role.Own = slices.Concat(role.Own, []policy.Layer{{Of: "Radar review", Settings: policy.Settings{Rules: policy.Rules{Allow: []string{ArchiveSelfTool}}}}})
	} else {
		delete(specs, ArchiveSelfTool)
	}
	if !turn.Model.Images {
		delete(specs, "browser_x_photo")
	}
	if role.Name == Main {
		if !turn.Model.Images {
			delete(specs, "browser_screenshot")
		} else if spec, ok := specs["browser_screenshot"]; ok {
			spec.Description = "View the current browser tab as an image for the next inference. Prefer a text snapshot for reading."
			specs[spec.Name] = spec
		}
	}
	return role
}

func Completed(tx store.Tx, th store.Thread, v conversation.View) error {
	if _, requested := radarArchive(th, v); requested {
		return archiveReview(tx, th.ID)
	}
	return nil
}
