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
		title:       "General subagent",
		description: "Delegate one independent deliverable or investigation. For implementation, specify owned files, interfaces and checks. For research, specify the question and sources. Expect cited findings and unknowns. Avoid overlapping writes and concurrent browser use.",
	},
	agent.VerifySub: {
		title:       "Verify subagent",
		description: "Independently check finished work for missed requirements or counterexamples. Returns PASS, FAIL or INCONCLUSIVE with key evidence. Cannot create test files, edit the project, install dependencies or repair defects.",
	},
}

type Call struct {
	Background  bool   `json:"background,omitempty" jsonschema:"Set true only to continue independent work while this subagent runs. Default false waits for its report."`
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

const reporting = " Runs in this workspace. Waits by default. Launch independent subagents together in one response."

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	specs := make([]kit.Spec, 0, len(kinds))
	for name, k := range kinds {
		schema := kit.InputSchema[Call]()
		if name == agent.VerifySub {
			schema.Properties["prompt"].Description = "Target and question to check, paths, baseline if available, and any missing original constraints. Let Verify derive expectations and select checks."
		}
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
	return kit.Result{Launch: &tool.Launch{Role: c.Tool, Title: strings.TrimSpace(args.Description), Task: args.Prompt, Background: args.Background}}, nil
}
