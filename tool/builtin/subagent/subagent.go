package subagent

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

// kind describes a reporting role in the tool menu.
type kind struct {
	title, description string
}

var kinds = map[agent.Name]kind{
	agent.GeneralSub: {
		title:       "Subagent",
		description: "Delegate implementation of one independent deliverable. Specify owned files, interfaces and checks. Avoid overlapping writes. Only one agent may operate the browser.",
	},
	agent.ExploreSub: {
		title:       "Explore subagent",
		description: "Investigate a focused question across code, documents or web sources. Specify sources and scope. Returns cited findings and unknowns without editing.",
	},
	agent.VerifySub: {
		title:       "Verify subagent",
		description: "Independently verify finished work against the original requirements. Specify paths, acceptance criteria and regression checks. Reports evidence per criterion (passed, failed or unchecked). No repairs.",
	},
}

type Call struct {
	StepID      string `json:"step_id,omitempty" jsonschema:"Optional pending update_plan step assigned to this role. Omit for direct delegation."`
	Description string `json:"description" jsonschema:"A short (3-5 word) description of the task, shown to the user."`
	Prompt      string `json:"prompt" jsonschema:"Self-contained task with inputs, constraints, stopping point and expected report."`
}

func (Call) Constrain(s *jsonschema.Schema) {
	s.Properties["description"].MinLength, s.Properties["description"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(80)
	s.Properties["prompt"].MinLength, s.Properties["prompt"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(20000)
}

type Provider struct{}

func (Provider) Name() (string, string) { return agent.SubagentsProvider, "Launches subagents." }

const reporting = " Runs asynchronously in this workspace. Reply without tools to await the report."

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	specs := make([]kit.Spec, 0, len(kinds))
	for name, k := range kinds {
		schema := kit.InputSchema[Call]()
		// Validate explicit links on new launches without changing historical calls.
		step := schema.Properties["step_id"]
		step.Pattern = `^\S{1,64}$`
		specs = append(specs, kit.Spec{
			Name:        string(name),
			Description: k.description + reporting,
			InputSchema: schema,
			Annotations: tool.Annotations{Title: k.title, ReadOnlyHint: true, OpenWorldHint: new(false)},
		})
	}
	return specs, nil
}

func (Provider) Invoke(_ context.Context, c tool.Call) (kit.Result, error) {
	args, _ := kit.DecodeArguments[Call](c.Arguments)
	if strings.TrimSpace(args.Prompt) == "" || strings.TrimSpace(args.Description) == "" {
		return kit.Result{}, fmt.Errorf("description and prompt must not be blank")
	}
	return kit.Result{Launch: &tool.Launch{Role: c.Tool, Title: strings.TrimSpace(args.Description), Task: args.Prompt}}, nil
}
