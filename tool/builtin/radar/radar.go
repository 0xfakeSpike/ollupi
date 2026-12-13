package radar

import (
	"context"
	"fmt"
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

type Provider struct{ App *app.App }

func (*Provider) Name() (string, string) {
	return agent.RadarProvider, "Reviews X posts and routes relevant leads to existing projects."
}

type Decisions struct {
	Items []app.RadarDecision `json:"items"`
}
type Projects struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional project ID to read its README excerpt."`
}
type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Readme string `json:"readme,omitempty"`
}

func (*Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{
		{Name: "radar_projects", Description: "List active projects. Pass a project ID for a short README excerpt if needed.", InputSchema: kit.InputSchema[Projects](), Annotations: tool.Annotations{Title: "Radar projects", ReadOnlyHint: true, OpenWorldHint: new(false)}},
		{Name: "radar_decide", Description: "Record one decision per pending X post. Each selected workspace gets a new local Qwen review thread. Use [] for irrelevant posts.", InputSchema: kit.InputSchema[Decisions](), Serial: true, Annotations: tool.Annotations{Title: "Route posts", OpenWorldHint: new(false)}},
	}, nil
}
func (p *Provider) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	if c.Role != string(agent.RadarMain) {
		return kit.Result{}, fmt.Errorf("reserved for Radar")
	}
	switch c.Tool {
	case "radar_projects":
		args, err := kit.DecodeArguments[Projects](c.Arguments)
		if err != nil {
			return kit.Result{}, err
		}
		ws, _, err := p.App.Workspaces(ctx, c.User)
		if err != nil {
			return kit.Result{}, err
		}
		list := []Project{}
		for _, w := range ws {
			if w.Kind != account.ProjectWorkspace || w.Archived != nil || args.Workspace != "" && w.ID != args.Workspace {
				continue
			}
			project := Project{ID: w.ID, Name: w.Name}
			if args.Workspace != "" {
				text, err := p.App.WorkspaceReadme(ctx, c.User, w.ID)
				if err != nil {
					return kit.Result{}, err
				}
				r := []rune(text)
				project.Readme = string(r[:min(len(r), 1500)])
			}
			list = append(list, project)
		}
		return kit.Result{Output: list}, nil
	case "radar_decide":
		args, err := kit.DecodeArguments[Decisions](c.Arguments)
		if err != nil {
			return kit.Result{}, err
		}
		sent, err := p.App.DecideRadar(ctx, c.User, c.Thread, args.Items)
		return kit.Result{Output: map[string]any{"created": len(sent), "targets": sent}}, err
	}
	return kit.Result{}, kit.ErrUnknownTool
}
