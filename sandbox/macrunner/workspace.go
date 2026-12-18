package macrunner

import (
	"context"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/workspacerunner"
)

// Workspace keeps the Mac provider API while sharing the wire protocol with Linux.
type Workspace struct {
	*Provider
	client *workspacerunner.Workspace
}

func NewWorkspace(address, token string) (*Workspace, error) {
	p, err := New(address, token)
	if err != nil {
		return nil, err
	}
	client, err := workspacerunner.New(address, token, p.Name())
	if err != nil {
		return nil, err
	}
	return &Workspace{Provider: p, client: client}, nil
}

func (p *Workspace) EnvironmentRoot(env sandbox.Env) string { return p.client.EnvironmentRoot(env) }
func (p *Workspace) Open(ctx context.Context, env sandbox.Env) (sandbox.Box, error) {
	return p.client.Open(ctx, env)
}
