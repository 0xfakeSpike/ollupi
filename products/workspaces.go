package products

import (
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/products/hub"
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
	if kind == account.HubWorkspace {
		return WorkspacePolicy{Name: hub.Name, Role: hub.Main, Folder: hub.Folder, Start: hub.Start}
	}
	return WorkspacePolicy{}
}

type ResultPolicy struct {
	Image        bool
	DiscardFiles bool
	Record       func(store.Tx, string, string, *conversation.ToolResult) error
}

// DeviceResult selects how a result is stored.
func DeviceResult(_ string, call *conversation.ToolCall) ResultPolicy {
	p := ResultPolicy{}
	if call != nil && call.Server == agent.BrowserProvider {
		p.Image = call.Tool == "browser_x_photo" || call.Tool == "browser_screenshot"
	}
	return p
}

// RedirectKey must stay stable across upgrades for retries of a first send
// redirected to an existing conversation.
func RedirectKey(id string) string { return "hub:" + id }

func BeforeArchive(tx store.Tx, th *store.Thread, archived bool) error {
	return hub.Archive(tx, th, archived)
}
