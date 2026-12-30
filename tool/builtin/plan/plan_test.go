package plan

import (
	"context"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

func TestAPlanHasAtMostOneStepInProgress(t *testing.T) {
	r, err := kit.New(context.Background(), nil, Provider{})
	if err != nil {
		t.Fatal(err)
	}
	update := func(steps ...map[string]any) tool.Result {
		plan := make([]any, len(steps))
		for i, s := range steps {
			plan[i] = s
		}
		return r.Invoke(context.Background(), tool.Call{Tool: agent.PlanTool, Arguments: map[string]any{"plan": plan}})
	}
	step := func(text string, status Status) map[string]any {
		return map[string]any{"step": text, "status": string(status)}
	}
	if res := update(step("read", Completed), step("write", InProgress), step("test", Pending)); res.Error != "" {
		t.Fatalf("a plan in order: %v", res.Error)
	}
	steps := make([]map[string]any, 24)
	for i := range steps {
		steps[i] = step("check", Pending)
	}
	if res := update(steps...); res.Error != "" {
		t.Fatalf("24 steps: %v", res.Error)
	}
	for name, res := range map[string]tool.Result{
		"no steps":          update(),
		"25 steps":          update(append(steps, step("extra", Pending))...),
		"two in progress":   update(step("a", InProgress), step("b", InProgress)),
		"a blank step":      update(step(" ", Pending)),
		"an unknown status": update(step("a", "done")),
	} {
		if res.Error == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPlanOwners(t *testing.T) {
	r, err := kit.New(t.Context(), nil, Provider{})
	if err != nil {
		t.Fatal(err)
	}
	main := map[string]any{"step": "integrate", "status": "in_progress"}
	delegate := map[string]any{"id": "docs", "owner": "general", "step": "sources", "status": "pending"}
	for _, tc := range []struct {
		name         string
		steps        []any
		child, valid bool
	}{
		{"parallel", []any{main, delegate, map[string]any{"id": "tests", "owner": "verify", "step": "run tests", "status": "pending"}}, false, true},
		{"child checklist", []any{main}, true, true},
		{"child delegation", []any{delegate}, true, false},
		{"duplicate", []any{delegate, delegate}, false, false},
		{"no id", []any{map[string]any{"owner": "general", "step": "x", "status": "pending"}}, false, false},
		{"retired owner", []any{map[string]any{"id": "a", "owner": "explore", "step": "x", "status": "pending"}}, false, false},
		{"unknown owner", []any{map[string]any{"id": "a", "owner": "other", "step": "x", "status": "pending"}}, false, false},
		{"invalid id", []any{map[string]any{"id": " ", "owner": "general", "step": "x", "status": "pending"}}, false, false},
		{"invented progress", []any{map[string]any{"id": "a", "owner": "general", "step": "x", "status": "in_progress"}}, false, false},
	} {
		res := r.Invoke(t.Context(), tool.Call{Caller: tool.Caller{Subagent: tc.child}, Tool: agent.PlanTool, Arguments: map[string]any{"plan": tc.steps}})
		if (res.Error == "") != tc.valid {
			t.Errorf("%s: %q", tc.name, res.Error)
		}
	}
}
