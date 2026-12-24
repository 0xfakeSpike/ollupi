package subagent

import (
	"context"
	"fmt"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
	"github.com/google/jsonschema-go/jsonschema"
)

// kind is what the tool menu says about a role. Whether it reports back comes from agent.Reporting,
// so the role table stays the one place that decides it.
type kind struct {
	title, description string
}

var kinds = map[agent.Name]kind{
	agent.GeneralSub: {
		title: "Subagent",
		description: "Assign one independent deliverable that needs action, such as implementing a module against an agreed interface. " +
			"Name the files it owns and the checks to run. Keep shared edits with one owner. " +
			"Launch independent work together only when inputs are ready and write sets are disjoint. Only one agent may operate the browser at a time. " +
			"For research use " + string(agent.ExploreSub) + ", for independent verification use " + string(agent.VerifySub) + ".",
	},
	agent.VerifySub: {
		title: "Verify subagent",
		description: "Independently check finished work, for example whether cancellation actually stops queued work. " +
			"Give the version or paths, original criteria and whether you need a focused check or full audit. " +
			"It reports evidence and a verdict per criterion, including unchecked cases. It cannot make repairs. Finish the changes before launching it.",
	},
	agent.ExploreSub: {
		title: "Explore subagent",
		description: "Extract evidence from extensive code, documents or web sources, for example tracing a request across modules. " +
			"Handle a few reads yourself. Give one question, the sources to check and when to stop. " +
			"It only reads and returns cited findings, inferences and unknowns. An inconclusive search within scope is a valid report.",
	},
}

type Call struct {
	StepID      string `json:"step_id,omitempty" jsonschema:"The id of your pending step in update_plan."`
	Description string `json:"description" jsonschema:"A short (3-5 word) description of the task, shown to the user."`
	Prompt      string `json:"prompt" jsonschema:"The complete task for the subagent, self-contained."`
}

func (Call) Constrain(s *jsonschema.Schema) {
	s.Properties["description"].MinLength, s.Properties["description"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(80)
	s.Properties["prompt"].MinLength, s.Properties["prompt"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(20000)
}

type Provider struct{}

func (Provider) Name() (string, string) { return agent.SubagentsProvider, "Launches subagents." }

const reporting = "First call update_plan with this role as owner and a stable id. Pass that id as step_id. Name the deliverable in description. In prompt, give inputs, use, boundaries, when to stop and what to report if blocked. " +
	"The call returns immediately. Work only on your part or reply without tools to await the report. "

const elsewhere = "It works in this conversation's workspace. Subagents cannot launch subagents."

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	specs := make([]kit.Spec, 0, len(kinds))
	for name, k := range kinds {
		// Old timeline entries have no step_id. Require it for new calls only.
		schema := kit.InputSchema[Call]()
		schema.Required = append(schema.Required, "step_id")
		description := k.description + " " + elsewhere
		if agent.Reporting(string(name)) {
			description = k.description + " " + reporting + elsewhere
		}
		specs = append(specs, kit.Spec{
			Name:        string(name),
			Description: description,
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
