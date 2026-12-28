package run

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
)

// Keep the first pre-edit plan as a reference even if a subsequent update
// drops steps. Never interpolate model-written step text into runtime notices.
type reviewPlan struct {
	original      map[string]bool
	open, missing int
}

func (p *reviewPlan) update(args string, beforeEdit bool) {
	steps := planSteps(args)
	if len(steps) == 0 {
		return
	}
	current := make(map[string]bool, len(steps))
	p.open = 0
	for _, step := range steps {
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
	verifiers := make(map[string]bool)
	var verificationFailed bool
	for _, it := range items {
		if it.Kind == conversation.ItemReport {
			latest = ""
			if it.Status == conversation.Errored && verifiers[it.Launch] {
				verificationFailed = true
			}
		}
		if it.Kind != conversation.ItemToolCall {
			continue
		}
		latest, verificationFailed = it.Response, false
		c := it.Call
		if c == nil {
			continue
		}
		if c.Server == agent.SubagentsProvider && c.Tool == string(agent.VerifySub) && it.Child != "" {
			verifiers[it.ID] = true
			continue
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
	if verificationFailed {
		return "[runtime] Independent verification is incomplete. Check affected requirements directly if possible and identify any remaining gaps."
	}
	if latest == "" {
		return ""
	}
	if failure == latest {
		return "[runtime] A command exited unsuccessfully, timed out or received a signal. Check the actual exit status and assertions before claiming success. Rerun affected checks."
	}
	if len(verifiers) > 0 {
		return "" // Avoid duplicating an independent review.
	}
	if review == latest {
		return reviewHint(plan)
	}
	if prepare == latest {
		return "[runtime] Test the requested interface as an external caller. Derive expected results from the user's requirements before adapting any tests to the implementation."
	}
	return ""
}

func reviewHint(plan reviewPlan) string {
	hint := "[runtime] Compare the result with the original request, criterion by criterion. Check the caller's exact interface and an interaction your own tests might miss. Recheck any fixes and report remaining gaps."
	if plan.open > 0 {
		hint += fmt.Sprintf(" Open plan steps: %d.", plan.open)
	}
	if plan.missing > 0 {
		hint += " Some original plan steps were renamed or removed. Check their requirements are still covered."
	}
	return hint
}
