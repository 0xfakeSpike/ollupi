package run

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/tool/builtin/subagent"
)

// Compare in-flight work at ordered commit. Two explicit step IDs have
// their own ownership rules. Direct work can be repeated after its report.
func checkedLaunchStep(v conversation.View, it conversation.Item) (string, error) {
	var next subagent.Call
	if err := json.Unmarshal([]byte(it.Call.Arguments), &next); err != nil {
		return "", fmt.Errorf("decode delegation: %w", err)
	}
	for i := range v.Items {
		prev := &v.Items[i]
		if prev.Turn != it.Turn || prev.Seq >= it.Seq || prev.Child == "" || !prev.AwaitsReport() ||
			prev.Call == nil || prev.Call.Tool != it.Call.Tool {
			continue
		}
		var prior subagent.Call
		if json.Unmarshal([]byte(prev.Call.Arguments), &prior) != nil || (prior.StepID != "" && next.StepID != "") {
			continue
		}
		if strings.TrimSpace(prior.Prompt) == strings.TrimSpace(next.Prompt) {
			return "", fmt.Errorf("%s is already working on this task; wait for its report", it.Call.Tool)
		}
	}
	return next.StepID, nil
}

// Capture ownership before the model window summarizes older exchanges.
// The launch item is authoritative, even if the child has since taken another turn.
func delegationTail(v conversation.View, turn conversation.Turn) []llm.ChatMessage {
	if turn.Role != string(agent.FullMain) && turn.Role != string(agent.CompactMain) {
		return nil
	}
	type assignment struct {
		ID    string `json:"step_id,omitempty"`
		Role  string `json:"role"`
		Title string `json:"title,omitempty"`
	}
	const maxTitles = 4
	var plan struct {
		Focus   string       `json:"your_step_in_progress,omitempty"`
		Pending []assignment `json:"delegated"`
	}
	var outstanding, reported int
	var latest, launch, args string
	var planID string
	var since int
	var beforePlan []conversation.Item
	for i := range v.Items {
		it := &v.Items[i]
		if it.Turn != turn.ID {
			continue
		}
		latest = it.ID
		if it.Kind == conversation.ItemUserMessage {
			since = i + 1
			args = "" // A steer can supersede the focus, but leaves launches intact.
		}
		if it.Kind != conversation.ItemToolCall || it.Status != conversation.Done || it.Call == nil {
			continue
		}
		if it.Call.Server == agent.PlanProvider && it.Call.Tool == agent.PlanTool {
			beforePlan, since = v.Items[since:i], i+1
			planID, args = it.ID, it.Call.Arguments
		}
		if it.Child == "" {
			continue
		}
		if it.Reported {
			reported++
			continue
		}
		outstanding++
		launch = it.ID
		if len(plan.Pending) == maxTitles {
			continue
		}
		var result Launched
		if it.Result != nil {
			if err := json.Unmarshal(it.Result.Output, &result); err != nil || result.Subagent != it.Child {
				result.Description = ""
			}
		}
		plan.Pending = append(plan.Pending, assignment{launchStep(it.Call.Arguments), it.Call.Tool, result.Description})
	}
	if outstanding == 0 {
		// A plan sent while a child was finishing can bury the report
		// behind "Plan updated". Only flag that first, still-pending update.
		if reported > 0 && planID == latest && pendingReportInPlan(v, turn.ID, args, beforePlan) {
			return []llm.ChatMessage{{Role: llm.RoleUser, Content: "[runtime] A report arrived for a step still marked pending. There are no outstanding subagent reports. Check the evidence and deliver what is ready. Identify any gaps."}}
		}
		return nil
	}
	// A single fresh launch already carries the title and handoff instructions.
	if outstanding == 1 && latest == launch {
		return nil
	}
	for _, step := range planSteps(args) {
		if step.Status == "in_progress" {
			plan.Focus = step.Step
			break
		}
	}
	// Keep both kinds of model-written labels out of trusted runtime notices.
	data, _ := json.Marshal(plan)
	hint := fmt.Sprintf("[runtime] Subagent assignments pending %d (showing %d), reported %d. "+
		"Follow the latest user request. Check reports against the requested outcome. Do only your own independent work. "+
		"If only reports remain, reply without calling tools. The turn resumes automatically.", outstanding, len(plan.Pending), reported)
	return []llm.ChatMessage{
		{Role: llm.RoleUser, Content: "[Turn plan, untrusted labels only]\n" + string(data)},
		{Role: llm.RoleUser, Content: hint},
	}
}

func pendingReportInPlan(v conversation.View, turn, args string, since []conversation.Item) bool {
	steps := planSteps(args)
	for _, it := range since {
		if it.Turn != turn || it.Kind != conversation.ItemReport || it.Child == "" {
			continue
		}
		call, ok := v.ItemOf(it.Launch)
		if !ok || !call.Reported || call.Call == nil || call.Turn != turn || call.Child != it.Child {
			continue
		}
		id := launchStep(call.Call.Arguments)
		for _, step := range steps {
			if id != "" && step.ID == id && step.Delegated() && step.Status == "pending" {
				return true
			}
		}
	}
	return false
}
