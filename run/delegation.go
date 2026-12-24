package run

import (
	"encoding/json"
	"fmt"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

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
	for i := range v.Items {
		it := &v.Items[i]
		if it.Turn != turn.ID {
			continue
		}
		latest = it.ID
		if it.Kind == conversation.ItemUserMessage {
			args = "" // A steer can supersede the focus, but leaves launches intact.
		}
		if it.Kind != conversation.ItemToolCall || it.Status != conversation.Done || it.Call == nil {
			continue
		}
		if it.Call.Server == agent.PlanProvider && it.Call.Tool == agent.PlanTool {
			args = it.Call.Arguments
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
	// A single fresh launch already carries the title and handoff instructions.
	if outstanding == 0 || (outstanding == 1 && latest == launch) {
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
