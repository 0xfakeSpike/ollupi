package prompt

import (
	"slices"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

// Inline keeps the authorized directory and core definitions at the head.
// Only the tools selected by Offer (including any explicit promotions) may
// be declared. Replay the event that made each available, never a schema
// supplied by a tool result. Do not split a parallel tool exchange.
func (w Window) Inline(in *Context, system System, visible []Tool, core []string) bool {
	head, directory := w.split(visible, core)
	if len(directory) == 0 || len(in.Items) == 0 {
		return false
	}
	declared := make(map[string]bool)
	browser := system.Role.OwnBrowserRules
	for _, t := range head {
		declared[t.Name] = true
		browser = browser || t.Provider == agent.BrowserProvider
	}
	extra := slices.DeleteFunc(slices.Clone(system.Tools), func(t Tool) bool { return declared[t.Name] })
	system.Tools, system.inline = head, true
	in.Tools = Specs(head)
	in.Parts = w.SystemParts(system, directory)
	in.declarations = make(map[string]llm.ChatMessage)
	if len(extra) == 0 {
		return true
	}
	start, _ := historyStart(in.Items)
	turn := in.Items[len(in.Items)-1].Turn
	var last string
	attach := func(id string, tools []Tool) {
		if len(tools) == 0 {
			return
		}
		m := in.declarations[id]
		m.Role = llm.RoleSystem
		m.Tools = append(m.Tools, Specs(tools)...)
		if !browser && slices.ContainsFunc(tools, func(t Tool) bool { return t.Provider == agent.BrowserProvider }) {
			m.Content = agent.BrowserRules
			browser = true
		}
		in.declarations[id] = m
	}
	for i := start; i < len(in.Items) && len(extra) > 0; i++ {
		it := in.Items[i]
		if it.Turn != turn || (it.Kind != conversation.ItemUserMessage && it.Kind != conversation.ItemToolCall) {
			continue
		}
		j := i
		if it.Kind == conversation.ItemToolCall {
			for j+1 < len(in.Items) && inResponse(in.Items[j+1], it.Response) {
				j++
			}
		}
		last = in.Items[j].ID
		event := in.Items[i : i+1]
		want := contextual(event)
		if completedCall(it) && it.Call != nil && it.Call.Tool == agent.LoadToolsTool {
			for _, name := range loaded(event) {
				want[name] = true
			}
		}
		for _, t := range extra {
			if want[t.Name] && t.Provider == agent.SubagentsProvider {
				want[agent.PlanTool] = true
			}
		}
		var added []Tool
		added, extra = partition(extra, func(t Tool) bool { return want[t.Name] })
		attach(last, added)
	}
	// A checkpoint can cover the load while its first invocation is pending.
	// Keep the definition available even when the triggering item is gone.
	if len(extra) > 0 {
		if last == "" {
			in.declarations = nil
			return false
		}
		attach(last, extra)
	}
	return true
}
