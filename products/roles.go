// Package products installs the application's roles and tool policies at
// the host boundary. The execution engine can also run without this profile.
package products

import (
	"slices"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/products/hub"
	"github.com/0xfakeSpike/ollupi/products/radar"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

const (
	HubMain       = hub.Main
	RadarMain     = radar.Main
	HubProvider   = hub.Provider
	RadarProvider = radar.Provider
)

var Names = slices.Concat(agent.Names, []agent.Name{HubMain, RadarMain})

// RadarBrowserRead reports whether a browser action qualifies as a read.
func RadarBrowserRead(name string) bool { return radar.BrowserRead(name) }

func RoleOf(name agent.Name) (agent.Role, bool) {
	switch name {
	case RadarMain:
		return radar.Role(), true
	case HubMain:
		return hub.Role(RadarProvider), true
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
		if t.Name == radar.ArchiveSelfTool && name != agent.FullMain && name != agent.CompactMain {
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

func (Profile) Configure(th store.Thread, ws account.Workspace, v conversation.View, turn conversation.Turn, role agent.Role, specs map[string]tool.Spec) agent.Role {
	return radar.Configure(th, ws, v, turn, role, specs)
}

func (Profile) Completed(tx store.Tx, th store.Thread, v conversation.View) error {
	return radar.Completed(tx, th, v)
}
