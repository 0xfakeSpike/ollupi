package plan

import (
	"context"
	"fmt"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
	"github.com/google/jsonschema-go/jsonschema"
)

type Status string

const (
	Pending    Status = "pending"
	InProgress Status = "in_progress"
	Completed  Status = "completed"
)

var StatusValues = []Status{Pending, InProgress, Completed}

const maxSteps = 12

type Step struct {
	ID     string `json:"id,omitempty" jsonschema:"Stable ID, required for delegated steps. Reuse it as step_id."`
	Owner  string `json:"owner,omitempty" jsonschema:"Defaults to main. Set a subagent role before delegating."`
	Step   string `json:"step"`
	Status Status `json:"status"`
}

func (s Step) Delegated() bool { return s.Owner != "" && s.Owner != "main" }

type Plan struct {
	Explanation string `json:"explanation,omitempty"`
	Steps       []Step `json:"plan"`
}

func (p Plan) validate() error {
	inProgress := 0
	ids := map[string]bool{}
	for i, step := range p.Steps {
		if strings.TrimSpace(step.Step) == "" {
			return fmt.Errorf("plan step %d is empty", i+1)
		}
		if step.ID != "" {
			if ids[step.ID] {
				return fmt.Errorf("duplicate plan step id %q", step.ID)
			}
			ids[step.ID] = true
		}
		if step.Delegated() && step.ID == "" {
			return fmt.Errorf("delegated step %d needs an id", i+1)
		}
		if step.Delegated() && step.Status == InProgress {
			return fmt.Errorf("keep delegated step %q pending until you accept its report", step.ID)
		}
		if step.Status == InProgress {
			inProgress++
		}
	}
	if inProgress > 1 {
		return fmt.Errorf("at most one plan step can be in_progress")
	}
	return nil
}

func (Status) Constrain(s *jsonschema.Schema) {
	for _, v := range StatusValues {
		s.Enum = append(s.Enum, v)
	}
}

func (Step) Constrain(s *jsonschema.Schema) {
	s.Properties["id"].Pattern = `^\S{1,64}$`
	s.Properties["owner"].Enum = []any{"main", "general", "explore", "verify"}
	s.Properties["step"].MinLength, s.Properties["step"].MaxLength = jsonschema.Ptr(1), jsonschema.Ptr(200)
}

func (Plan) Constrain(s *jsonschema.Schema) {
	s.Properties["explanation"].MaxLength = jsonschema.Ptr(500)
	s.Properties["plan"].MinItems, s.Properties["plan"].MaxItems = jsonschema.Ptr(1), jsonschema.Ptr(maxSteps)
}

type Provider struct{}

func (Provider) Name() (string, string) {
	return agent.PlanProvider, "Keeps the task plan the user sees."
}

func (Provider) Tools(context.Context) ([]kit.Spec, error) {
	return []kit.Spec{{
		Name: agent.PlanTool,
		Description: "Plan multi-step work and all delegation. Skip simple solo tasks. Each call replaces the whole plan. " +
			"Give each delegated deliverable a unique id and owner before launch. Keep it pending until you check and accept its report, then mark it completed. " +
			"Keep active assignments unchanged. Mark at most one of your own steps in_progress. " +
			"For complex code, record the required interface and observable outcomes before editing. Keep these checks when updating their status.",
		InputSchema: kit.InputSchema[Plan](),
		Annotations: tool.Annotations{Title: "Plan", ReadOnlyHint: true, OpenWorldHint: new(false)},
	}}, nil
}

func (Provider) Invoke(_ context.Context, c tool.Call) (kit.Result, error) {
	p, _ := kit.DecodeArguments[Plan](c.Arguments)
	if err := p.validate(); err != nil {
		return kit.Result{}, fmt.Errorf("invalid plan: %w", err)
	}
	if c.Caller.Subagent {
		for _, step := range p.Steps {
			if step.Delegated() {
				return kit.Result{}, fmt.Errorf("subagents can only plan their own steps")
			}
		}
	}
	return kit.Result{Output: "Plan updated"}, nil
}
