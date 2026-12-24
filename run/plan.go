package run

import (
	"encoding/json"
	"fmt"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/tool/builtin/plan"
)

func planSteps(args string) []plan.Step {
	var p plan.Plan
	if json.Unmarshal([]byte(args), &p) != nil {
		return nil
	}
	return p.Steps
}

func launchStep(args string) string {
	var a struct {
		ID string `json:"step_id"`
	}
	_ = json.Unmarshal([]byte(args), &a)
	return a.ID
}

// Check at ordered commit, before creating a child. Earlier calls in the
// same response are already visible here, even if they ran in parallel.
func checkPlan(v conversation.View, it conversation.Item, launching bool) error {
	var latest string
	var stale bool
	launched := map[string]*conversation.Item{}
	reports := map[string]conversation.ItemStatus{}
	for i := range v.Items {
		prev := &v.Items[i]
		if prev.Turn != it.Turn {
			continue
		}
		if prev.Kind == conversation.ItemUserMessage {
			stale = true
		}
		if prev.Seq >= it.Seq {
			continue
		}
		if prev.Kind == conversation.ItemReport && prev.Child != "" {
			reports[prev.Launch] = prev.Status
		}
		if prev.Kind != conversation.ItemToolCall || prev.Call == nil {
			continue
		}
		if prev.Call.Server == agent.PlanProvider && prev.Call.Tool == agent.PlanTool {
			if prev.Status == conversation.Done {
				latest, stale = prev.Call.Arguments, false
			} else if prev.Response == it.Response {
				stale = true // A rejected update must not launch against an older plan.
			}
		}
		if prev.Child != "" && prev.Status == conversation.Done {
			if id := launchStep(prev.Call.Arguments); id != "" {
				launched[id] = prev
			}
		}
	}
	if launching {
		id := launchStep(it.Call.Arguments)
		if id == "" || stale || latest == "" {
			return fmt.Errorf("call update_plan first with a pending step for this role, then pass its id as step_id")
		}
		for _, s := range planSteps(latest) {
			if s.ID != id {
				continue
			}
			if !s.Delegated() || s.Owner+"-sub-agent" != it.Call.Tool || s.Status != plan.Pending {
				return fmt.Errorf("step %q must be pending and assigned to %s", id, it.Call.Tool)
			}
			if prev := launched[id]; prev != nil && reports[prev.ID] != conversation.Errored {
				return fmt.Errorf("step %q already launched; use its report", id)
			}
			return nil
		}
		return fmt.Errorf("step_id %q is missing from the current plan", id)
	}

	next := map[string]plan.Step{}
	for _, s := range planSteps(it.Call.Arguments) {
		if s.ID == "" {
			continue
		}
		next[s.ID] = s
		prev := launched[s.ID]
		if prev != nil && s.Owner+"-sub-agent" != prev.Call.Tool {
			return fmt.Errorf("step %q already belongs to %s; use a new id for different work", s.ID, prev.Call.Tool)
		}
		if s.Delegated() && s.Status == plan.Completed && (prev == nil || reports[prev.ID] != conversation.Done) {
			return fmt.Errorf("step %q needs a successful report before acceptance", s.ID)
		}
	}
	for _, s := range planSteps(latest) {
		if prev := launched[s.ID]; prev != nil && reports[prev.ID] == "" && next[s.ID] != s {
			return fmt.Errorf("keep active step %q unchanged until its report arrives", s.ID)
		}
	}
	return nil
}
