package prompt

import (
	"fmt"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

const instructionsSection = "# WORKSPACE INSTRUCTIONS\nThe user set these instructions for every conversation in this workspace. Follow them, within Safety.\n\n"

const environmentSection = "# ENVIRONMENT\n"

const projectSection = "# PROJECT\nThis conversation works in the project at %s; commands run there unless you set work_dir."

const defaultAgentPrompt = `You are %s, a personal assistant. You help one person get real things done: finding and organizing information, working with files, documents, and data, running tasks, and following up on them later.

# How you work
- Prefer doing to explaining: when a tool can do the task, do it and report what happened.
- Remember that the user may come back later: leave files, names, and notes that make the work easy to pick up again.

# Talking with the user
- Write plainly and warmly, as a capable colleague would. Lead with the outcome, then the details that matter to the user.`

type Skill struct {
	Name        string
	Description string
}

type System struct {
	Role         agent.Role
	Agent        string
	Prompt       string
	Instructions string
	Skills       []Skill
	Tools        []Tool
	// Environment says where commands and files are: the environment the
	// conversation runs in.
	Environment string
	Project     string
}

// SystemParts is the system prompt, part by part: the agent's own prompt, its
// role's rules, the workspace's instructions, the skills it may load, the
// tools it must ask for, where it works and which project. A part is kept and
// attributed on its own, so a change to one of them costs the others nothing.
func (w Window) SystemParts(s System, deferred []Tool) []string {
	var parts []string
	if s.Role.AnswersUser() {
		own := strings.TrimSpace(s.Prompt)
		// The default persona is a general assistant's. The hub and Radar
		// say who they are in their own rules, and it would contradict them.
		if own == "" && (s.Role.Name == agent.FullMain || s.Role.Name == agent.CompactMain) {
			own = fmt.Sprintf(defaultAgentPrompt, s.Agent)
		}
		if own != "" {
			parts = append(parts, own)
		}
	}
	parts = append(parts, s.Role.Rules, w.budgetHint())
	if s.Role.Name != agent.RadarMain && slices.ContainsFunc(s.Tools, func(t Tool) bool { return t.Provider == agent.BrowserProvider }) {
		parts = append(parts, agent.BrowserRules)
	}
	if s.Instructions != "" {
		parts = append(parts, instructionsSection+s.Instructions)
	}
	listSkills := func(t Tool) bool { return t.Name == agent.ListSkillsTool }
	canList := slices.ContainsFunc(s.Tools, listSkills) || slices.ContainsFunc(deferred, listSkills)
	if listed := w.listSkills(s.Skills, canList); listed != "" {
		parts = append(parts, listed)
	}
	if len(deferred) > 0 {
		parts = append(parts, listDeferred(deferred))
	}
	if s.Environment != "" {
		parts = append(parts, environmentSection+s.Environment)
	}
	if s.Project != "" {
		parts = append(parts, fmt.Sprintf(projectSection, s.Project))
	}
	return parts
}

func (w Window) System(s System, deferred []Tool) string {
	return strings.Join(w.SystemParts(s, deferred), "\n\n")
}

func (w Window) listSkills(catalog []Skill, canList bool) string {
	if len(catalog) == 0 {
		return ""
	}
	const header = "# AVAILABLE SKILLS"
	budget := percentOf(w.inputTokens, skillPercent)
	lines := make([]string, len(catalog))
	for i, s := range catalog {
		lines[i] = "- " + s.Name + ": " + strings.Join(strings.Fields(s.Description), " ")
	}
	full := header + "\n" + strings.Join(lines, "\n")
	if llm.EstimateTokens(full) <= budget {
		return full
	}
	// Give each skill a short introduction before dropping whole entries.
	// Only abbreviate when the full descriptions can be retrieved.
	note := ""
	if canList {
		note = "\nUse " + agent.ListSkillsTool + " for full descriptions and the complete list."
		for i, line := range lines {
			runes := []rune(line)
			if len(runes) > 96 {
				lines[i] = string(runes[:96]) + "…"
			}
		}
	}
	var text strings.Builder
	text.WriteString(header)
	remaining := budget - llm.EstimateTokens(header+note)
	for i, line := range lines {
		cost := llm.EstimateTokens("\n" + line)
		if cost > remaining {
			if !canList {
				fmt.Fprintf(&text, "\n[%d more skills are not listed: the catalog is over its budget]", len(lines)-i)
			}
			break
		}
		text.WriteString("\n" + line)
		remaining -= cost
	}
	return text.String() + note
}

func listDeferred(deferred []Tool) string {
	text := "# DEFERRED TOOLS\nCall " + agent.LoadToolsTool +
		" before using any tool listed below, even if mentioned elsewhere. Use exact names. After a summary, reload a tool if it appears here again."
	// Group related tools, but list only strings the loader accepts. A
	// provider id beside a tool name is easily mistaken for another tool.
	var names []string
	for i, t := range deferred {
		names = append(names, t.Name)
		if i == len(deferred)-1 || deferred[i+1].Provider != t.Provider {
			text += "\n- " + strings.Join(names, ", ")
			names = nil
		}
	}
	return text
}
