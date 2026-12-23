package run

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/prompt"
)

// Keep the first pre-edit plan as a reference even if a subsequent update
// drops steps. Never interpolate model-written step text into runtime notices.
type reviewPlan struct {
	original      map[string]bool
	open, missing int
}

func (p *reviewPlan) update(args string, beforeEdit bool) {
	var in struct {
		Plan []struct{ Step, Status string }
	}
	if json.Unmarshal([]byte(args), &in) != nil || len(in.Plan) == 0 {
		return
	}
	current := make(map[string]bool, len(in.Plan))
	p.open = 0
	for _, step := range in.Plan {
		current[step.Step] = true
		if step.Status != "completed" {
			p.open++
		}
	}
	if beforeEdit && p.original == nil && len(current) > 1 {
		p.original = current
	}
	p.missing = 0
	for step := range p.original {
		if !current[step] {
			p.missing++
		}
	}
}

// Tool completion says nothing about the command's exit status.
type commandOutcome struct {
	Exit    *int   `json:"exit_code"`
	Timeout int    `json:"timed_out_after_sec"`
	Signal  string `json:"signal"`
}

func (c commandOutcome) failed() bool {
	return c.Timeout != 0 || c.Signal != "" || c.Exit != nil && *c.Exit != 0
}

// Reconstruct one-shot reminders from committed calls. Steers start a
// fresh review. No extra model step or new conversation event is needed.
func (s *step) acceptanceReminder() string {
	if s.role.Name != agent.FullMain && s.role.Name != agent.CompactMain {
		return ""
	}
	items := s.items
	for i, it := range slices.Backward(items) {
		if it.Turn != s.turn.ID || it.Kind == conversation.ItemUserMessage {
			items = items[i+1:]
			if it.Turn == s.turn.ID && checkLatestWrite(it.Text, items) {
				return "[runtime] The request mentions an async signature, but the latest change appears to declare the same name without async. Check the requested calling convention before continuing. If callers must await it, test that exact call inside an existing event loop and verify its result. Do not change the caller to fit the implementation."
			}
			break
		}
	}
	var plan reviewPlan
	var firstFile, prepare, failure, review, latest string
	for _, it := range items {
		if it.Kind == conversation.ItemReport {
			latest = ""
		}
		if it.Kind != conversation.ItemToolCall {
			continue
		}
		latest = it.Response
		c := it.Call
		if review != "" && failure != "" && latest != review && latest != failure {
			return ""
		}
		if c == nil {
			continue
		}
		if c.Server == agent.SubagentsProvider && c.Tool == string(agent.VerifySub) {
			return ""
		}
		if it.Status != conversation.Done || it.Result == nil {
			continue
		}
		switch {
		case c.Server == agent.PlanProvider && c.Tool == agent.PlanTool:
			plan.update(c.Arguments, firstFile == "")
		case c.Server == agent.WorkspaceProvider && (c.Tool == agent.EditFileTool || c.Tool == agent.WriteFileTool):
			var file struct{ Path string }
			if prepare != "" || json.Unmarshal(it.Result.Output, &file) != nil || file.Path == "" {
				continue
			}
			if firstFile == "" {
				firstFile = file.Path
			}
			if plan.original != nil || firstFile != file.Path {
				prepare = it.Response
			}
		case c.Server == agent.WorkspaceProvider && c.Tool == agent.RunCommandTool:
			var cmd commandOutcome
			if prepare == "" || it.Task != "" || json.Unmarshal(it.Result.Output, &cmd) != nil {
				continue
			}
			if cmd.failed() {
				if failure == "" {
					failure = it.Response
				}
			} else if cmd.Exit != nil && review == "" {
				review = it.Response
			}
		}
	}
	if latest == "" {
		return ""
	}
	if failure == latest {
		return "[runtime] A command exited unsuccessfully, timed out or received a signal. Check the actual exit status and assertions before claiming success. If interruption is expected, use a separate caller to trigger it and verify the effects, including completed cleanup while other work is queued. Rerun affected checks."
	}
	if review == latest {
		return s.reviewHint(plan)
	}
	if prepare == latest {
		return "[runtime] Test the requested interface as an external caller. Derive expected results from the user's requirements before adapting any tests to the implementation."
	}
	return ""
}

func (s *step) reviewHint(plan reviewPlan) string {
	hint := "[runtime] Compare the result with the original request, criterion by criterion. Check the caller's exact interface and an interaction your own tests might miss. Recheck any fixes and report remaining gaps."
	if plan.open > 0 {
		hint += fmt.Sprintf(" Open plan steps: %d.", plan.open)
	}
	if plan.missing > 0 {
		hint += " Some original plan steps were renamed or removed. Check their requirements are still covered."
	}
	available := func(t prompt.Tool) bool {
		return t.Provider == agent.SubagentsProvider && t.Name == string(agent.VerifySub)
	}
	if slices.ContainsFunc(s.sent, available) || slices.ContainsFunc(s.deferred, available) {
		hint += " For complex code with interacting constraints, if delegation is allowed and useful, use " + string(agent.VerifySub) + " once before finishing. Give it the original requirements and paths. Ask for a focused check of the riskiest interaction."
	}
	return hint
}
