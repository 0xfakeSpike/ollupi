package prompt

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/skill"
)

const instructionsSection = "# WORKSPACE INSTRUCTIONS\nThe user set these instructions for every conversation in this workspace. Follow them, within Safety.\n\n"

const environmentSection = "# ENVIRONMENT\n"

const projectSection = "# PROJECT\nThis conversation works in the project at %s; commands run there unless you set work_dir."

const defaultAgentPrompt = `You are %s, a personal assistant. You help one person get real things done: finding and organizing information, working with files, documents, and data, running tasks, and following up on them later.

The user may come back later: leave files, names, and notes that make the work easy to pick up again. Write plainly and warmly, as a capable colleague would.`

type Skill = skill.Summary

type System struct {
	inline       bool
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
		if own == "" && (s.Role.Name == agent.FullMain || s.Role.Name == agent.CompactMain) {
			own = fmt.Sprintf(defaultAgentPrompt, s.Agent)
		}
		if own != "" {
			parts = append(parts, own)
		}
	}
	parts = append(parts, s.Role.Rules)
	if s.Role.AnswersUser() {
		available := func(provider, name string) bool {
			match := func(t Tool) bool { return t.Name == name && t.Provider == provider }
			return slices.ContainsFunc(s.Tools, match) || slices.ContainsFunc(deferred, match)
		}
		if available(agent.SubagentsProvider, string(agent.VerifySub)) {
			parts = append(parts, agent.VerificationGuidance)
		}
		if available(agent.ConversationsProvider, agent.FindConversationsTool) && available(agent.ConversationsProvider, agent.ReadTraceTool) {
			parts = append(parts, "For questions about another conversation, use "+agent.FindConversationsTool+" to identify it by workspace and "+agent.ReadTraceTool+" to check its recent actions or failures.")
		}
	}
	// Keep the prefix stable across tool calls. A large file can fill a small
	// output window even when the prompt fits.
	const smallOutput = 8_192
	if s.Role.Name != agent.VerifySub && w.limits.Answer(w.inputTokens) <= smallOutput {
		parts = append(parts, "Split longer work into small steps. Save a large file one section per call.")
	}
	if !s.Role.OwnBrowserRules && slices.ContainsFunc(s.Tools, func(t Tool) bool { return t.Provider == agent.BrowserProvider }) {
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
		parts = append(parts, listDeferred(deferred, s.inline))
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
	const header = "# AVAILABLE SKILLS\n"
	budget := percentOf(w.inputTokens, skillPercent)
	hint := ""
	if canList {
		hint = "\nSearch " + agent.ListSkillsTool + " for details."
	}

	// Keep every name ahead of spending the budget on descriptions.
	names := make([]string, len(catalog))
	for i, s := range catalog {
		names[i] = s.Name
	}
	compact := header + strings.Join(names, " ") + hint
	if llm.EstimateTokens(compact) > budget {
		// Reserve room for the omission notice and the search hint.
		partial := func(n int) string {
			return header + strings.Join(names[:n], " ") +
				fmt.Sprintf("\n[%d more skills]", len(names)-n) + hint
		}
		firstOver := sort.Search(len(names)+1, func(n int) bool {
			return llm.EstimateTokens(partial(n)) > budget
		})
		return partial(firstOver - 1)
	}

	// Keep descriptions whole. If necessary, drop the full descriptions
	// of older skills before giving up the authored summaries.
	lines := make([]string, len(catalog))
	var legacy []int
	for i, s := range catalog {
		words := strings.Fields(s.ShortDescription)
		if len(words) == 0 {
			words = strings.Fields(s.Description)
			legacy = append(legacy, i)
		}
		lines[i] = "- " + s.Name
		if len(words) > 0 {
			lines[i] += ": " + strings.Join(words, " ")
		}
	}
	summary := header + strings.Join(lines, "\n") + hint
	if llm.EstimateTokens(summary) <= budget {
		return summary
	}
	if len(legacy) > 0 {
		for _, i := range legacy {
			lines[i] = "- " + names[i]
		}
		summary = header + strings.Join(lines, "\n") + hint
		if llm.EstimateTokens(summary) <= budget {
			return summary
		}
	}
	return compact
}

func listDeferred(deferred []Tool, inline bool) string {
	hint := "Reload if listed again."
	if inline {
		hint = "This directory stays fixed. Call tools with declared signatures directly. Load only undeclared tools."
	}
	text := "# DEFERRED TOOLS\nCall " + agent.LoadToolsTool +
		" with names or a short query before using deferred tools. " + hint + " Search by intent if a name is omitted."
	// Group related tools, but list only strings the loader accepts. A
	// provider id beside a tool name is easily mistaken for another tool.
	var names []string
	for i, t := range deferred {
		if i >= 64 {
			if len(names) > 0 {
				text += "\n- " + strings.Join(names, ", ")
			}
			text += fmt.Sprintf("\n%d more searchable tools.", len(deferred)-i)
			break
		}
		names = append(names, t.Name)
		if i == len(deferred)-1 || deferred[i+1].Provider != t.Provider {
			text += "\n- " + strings.Join(names, ", ")
			names = nil
		}
	}
	return text
}
