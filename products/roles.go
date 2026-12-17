// Package products installs the application's roles and tool policies at
// the host boundary. The execution engine can also run without this profile.
package products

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
	HubMain       agent.Name = "hub-main-agent"
	RadarMain     agent.Name = "radar-main-agent"
	HubProvider              = "hub"
	RadarProvider            = "radar"
)

var Names = slices.Concat(agent.Names, []agent.Name{HubMain, RadarMain})

// hubCoreTools is what the hub keeps: the conversations it starts and answers,
// what it reads of them, and the plan and questions it shares with a main agent.
var hubCoreTools = []string{agent.StartConversationTool, agent.SendMessageTool, agent.ListModelsTool, agent.SetModelTool, agent.FindConversationsTool, agent.ReadTraceTool,
	agent.PlanTool, agent.AskTool}

// Explicitly opt in to reading tools. New browser actions must not silently
// acquire access to an unattended account.
var radarBrowserReads = []string{
	"browser_x_feed", "browser_x_photo",
	"browser_tabs", "browser_snapshot", "browser_scroll", "browser_screenshot",
	"browser_navigate", "browser_open", "browser_back",
}

var radarTools = slices.Concat(radarBrowserReads, []string{"radar_projects", "radar_decide"})

// RadarBrowserRead is the set of browser actions trusted for unattended reading.
func RadarBrowserRead(name string) bool {
	return slices.Contains(radarBrowserReads, name)
}

func RoleOf(name agent.Name) (agent.Role, bool) {
	switch name {
	case RadarMain:
		return agent.Role{Name: name, Kind: agent.MainKind, Rules: radarRules, Core: radarTools, OwnBrowserRules: true, FreshScheduled: true,
			Own:    []policy.Layer{{Of: "Radar", Providers: []string{RadarProvider, agent.BrowserProvider}, OnlyTools: radarTools, Settings: policy.Settings{Rules: policy.Rules{Allow: []string{"radar_decide"}}}}},
			Limits: agent.Limits{MaxModelCalls: 36, MaxToolCalls: 65, MaxConsecutiveFailures: 3}}, true
	case HubMain:
		main, _ := agent.RoleOf(agent.FullMain)
		return agent.Role{Name: name, Kind: agent.MainKind, Rules: hubMainRules, Recalls: true, Core: hubCoreTools, LazyWorkspace: true,
			Own: []policy.Layer{{Of: "the hub's role", Without: []string{agent.SubagentsProvider, agent.BrowserProvider, RadarProvider},
				Settings: policy.Settings{Rules: policy.Rules{Allow: []string{agent.StartConversationTool, agent.SendMessageTool, agent.SetModelTool}}}}}, Limits: main.Limits}, true
	}
	role, ok := agent.RoleOf(name)
	if ok {
		role.Own = slices.Concat(role.Own, []policy.Layer{{Of: "application tools", Without: []string{HubProvider, RadarProvider}}})
	}
	return role, ok
}

func Having(t policy.Tool) []agent.Name {
	out := []agent.Name{}
	for _, name := range Names {
		if t.Name == agent.ArchiveSelfTool && name != agent.FullMain && name != agent.CompactMain {
			continue
		}
		role, _ := RoleOf(name)
		if policy.Kept(role.Own, t) {
			out = append(out, name)
		}
	}
	return out
}

type Profile struct{}

func (Profile) Resolve(name agent.Name) (agent.Role, bool) { return RoleOf(name) }

// Configure receives a private map of this step's tools, before the
// deployment, user, workspace and thread limits are applied.
func (Profile) Configure(th store.Thread, ws account.Workspace, v conversation.View, turn conversation.Turn, role agent.Role, specs map[string]tool.Spec) agent.Role {
	offer, _ := radarArchive(th, v)
	if offer && ws.Kind == account.ProjectWorkspace && specs[agent.ArchiveSelfTool].Provider == agent.ConversationsProvider {
		role.Core = slices.Concat(role.Core, []string{agent.ArchiveSelfTool})
		role.Own = slices.Concat(role.Own, []policy.Layer{{Of: "Radar review", Settings: policy.Settings{Rules: policy.Rules{Allow: []string{agent.ArchiveSelfTool}}}}})
	} else {
		delete(specs, agent.ArchiveSelfTool)
	}
	if !turn.Model.Images {
		delete(specs, "browser_x_photo")
	}
	if role.Name == RadarMain {
		if !turn.Model.Images {
			delete(specs, "browser_screenshot")
		} else if spec, ok := specs["browser_screenshot"]; ok {
			spec.Description = "View the current browser tab as an image for the next inference. Prefer a text snapshot for reading."
			specs[spec.Name] = spec
		}
	}
	return role
}

func (Profile) Completed(tx store.Tx, th store.Thread, v conversation.View) error {
	if _, requested := radarArchive(th, v); requested {
		return archiveReview(tx, th.ID)
	}
	return nil
}
