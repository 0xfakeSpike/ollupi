package products

import (
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/products/hub"
	"github.com/0xfakeSpike/ollupi/products/radar"
	"github.com/0xfakeSpike/ollupi/store"
)

// The zero value leaves ordinary project and scratch workspaces unchanged.
// A system workspace owns its role and optionally a confined folder.
type WorkspacePolicy struct {
	Name       string
	Role       agent.Name
	Folder     string
	Connection func([]account.ModelProvider) (string, error)
	Start      func(store.Tx, *store.Thread, bool) (string, error)
}

// Managed workspaces own the conversation role and its model selection.
func (p WorkspacePolicy) Managed() bool { return p.Role != "" }

func ForWorkspace(kind account.WorkspaceKind) WorkspacePolicy {
	switch kind {
	case account.HubWorkspace:
		return WorkspacePolicy{Name: hub.Name, Role: hub.Main, Folder: hub.Folder, Start: hub.Start}
	case account.RadarWorkspace:
		return WorkspacePolicy{Name: "Radar", Role: radar.Main, Connection: radar.Connection}
	}
	return WorkspacePolicy{}
}

type ResultPolicy struct {
	Image        bool
	DiscardFiles bool
	Record       func(store.Tx, string, string, *conversation.ToolResult) error
}

// DeviceResult selects how a result is stored. Only the scanner may turn a
// browser feed into records. A project can still receive a post's image.
func DeviceResult(role string, call *conversation.ToolCall) ResultPolicy {
	scanner := role == string(radar.Main)
	p := ResultPolicy{DiscardFiles: scanner}
	if call != nil && call.Server == agent.BrowserProvider {
		p.Image = call.Tool == "browser_x_photo" || (scanner && call.Tool == "browser_screenshot")
		if scanner && call.Tool == "browser_x_feed" {
			p.Record = radar.RecordFeed
		}
	}
	return p
}

// RedirectKey must stay stable across upgrades for retries of a first send
// redirected to an existing conversation.
func RedirectKey(id string) string { return "hub:" + id }

func BeforeArchive(tx store.Tx, th *store.Thread, archived bool) error {
	return hub.Archive(tx, th, archived)
}
