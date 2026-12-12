package prompt

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

type Tool struct {
	Name        string
	Provider    string
	Description string
	Schema      map[string]any
}

func Specs(tools []Tool) []llm.ToolSpec {
	specs := make([]llm.ToolSpec, 0, len(tools))
	for _, t := range tools {
		specs = append(specs, llm.ToolSpec{Name: t.Name, Description: strings.TrimSpace(t.Description), Parameters: t.Schema})
	}
	return specs
}

func (w Window) Offer(visible []Tool, core []string, transcript []conversation.Item) (sent, deferred []Tool) {
	sent, deferred = w.split(visible, core)
	if len(deferred) == 0 {
		return sent, nil
	}
	for _, name := range loaded(transcript) {
		i := slices.IndexFunc(deferred, func(t Tool) bool { return t.Name == name })
		if i >= 0 {
			sent = append(sent, deferred[i])
			deferred = slices.Delete(deferred, i, i+1)
		}
	}
	if len(deferred) == 0 {
		sent = slices.DeleteFunc(sent, func(t Tool) bool { return t.Name == agent.LoadToolsTool })
	}
	return sent, deferred
}

// split sends every tool when the definitions fit toolPercent of the window, and
// otherwise only the role's core: the tools a turn cannot start without. The
// rest are deferred, named in the system prompt for what they are, and loaded
// with load_tools as the work needs them, so a long tail of tools costs names
// rather than their definitions. Without a loader, or without a core to fall
// back on, nothing is taken away: a tool left out then could never come back.
func (w Window) split(visible []Tool, core []string) (sent, deferred []Tool) {
	loader := func(t Tool) bool { return t.Name == agent.LoadToolsTool }
	all := slices.DeleteFunc(slices.Clone(visible), loader)
	if !slices.ContainsFunc(visible, loader) || len(core) == 0 || w.toolsFit(all) {
		return all, nil
	}
	sent, deferred = partition(visible, func(t Tool) bool { return loader(t) || slices.Contains(core, t.Name) })
	if len(deferred) == 0 {
		return all, nil
	}
	return sent, deferred
}

func partition(tools []Tool, keep func(Tool) bool) (kept, rest []Tool) {
	for _, t := range tools {
		if keep(t) {
			kept = append(kept, t)
		} else {
			rest = append(rest, t)
		}
	}
	return kept, rest
}

func (w Window) toolsFit(tools []Tool) bool {
	return llm.EstimateTokens(prettyJSON(Specs(tools))) <= percentOf(w.inputTokens, toolPercent)
}

func loaded(transcript []conversation.Item) []string {
	// Retain loads and uses in the replayed tail. A checkpoint can also
	// happen between load_tools and its first use, so protect the ongoing
	// turn back to the previous checkpoint, even if it was summarized.
	start, c := historyStart(transcript)
	if c >= 0 {
		start = min(c, start)
		turn := transcript[c].Turn
		for start > 0 && turn != "" && transcript[start-1].Turn == turn && transcript[start-1].Kind != conversation.ItemCompaction {
			start--
		}
	}
	var names []string
	active := make(map[string]bool)
	for i, it := range transcript {
		if !completedCall(it) {
			continue
		}
		if it.Call.Tool != agent.LoadToolsTool {
			if _, loaded := active[it.Call.Tool]; loaded && i >= start {
				active[it.Call.Tool] = true
			}
			continue
		}
		var out struct {
			Loaded []string `json:"loaded"`
		}
		if json.Unmarshal(it.Result.Output, &out) != nil {
			continue
		}
		for _, name := range out.Loaded {
			if _, seen := active[name]; !seen {
				names = append(names, name)
			}
			active[name] = i >= start
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return !active[name] })
}
