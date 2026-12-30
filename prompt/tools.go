package prompt

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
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
	needed := contextual(transcript)
	for _, name := range loaded(transcript) {
		needed[name] = true
	}
	var extra []Tool
	extra, deferred = partition(deferred, func(t Tool) bool { return needed[t.Name] })
	sent = append(sent, extra...)
	if len(deferred) == 0 {
		sent = slices.DeleteFunc(sent, func(t Tool) bool { return t.Name == agent.LoadToolsTool })
	}
	return sent, deferred
}

// Disclosure is independent of model size. Without a loader or a core,
// expose all authorized tools so that restricted toolsets remain usable.
func (w Window) split(visible []Tool, core []string) (sent, deferred []Tool) {
	loader := func(t Tool) bool { return t.Name == agent.LoadToolsTool }
	all := slices.DeleteFunc(slices.Clone(visible), loader)
	if !slices.ContainsFunc(visible, loader) || len(core) == 0 {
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

func loaded(transcript []conversation.Item) []string {
	// Retain loads in the current turn only. A checkpoint can also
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
	for i := len(transcript) - 1; i >= start; i-- {
		if transcript[i].Kind == conversation.ItemUserMessage && transcript[i].Turn == transcript[len(transcript)-1].Turn {
			start = i
			break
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

// contextual only proposes names. Offer intersects them with the live,
// policy-filtered tool set. No user or tool text can grant a capability.
func contextual(items []conversation.Item) map[string]bool {
	want := map[string]bool{}
	if len(items) == 0 {
		return want
	}
	turn := items[len(items)-1].Turn
	for i := len(items) - 1; i >= 0 && items[i].Turn == turn; i-- {
		it := items[i]
		if it.Kind == conversation.ItemUserMessage {
			text := strings.ToLower(it.Text)
			has := func(words ...string) bool {
				for _, word := range words {
					if strings.Contains(text, word) {
						return true
					}
				}
				return false
			}
			if has("https://", "http://", "web_fetch") {
				want["web_fetch"] = true
			}
			if has("搜索网页", "上网", "网上搜", "网上查", "网上找", "查一下最新", "查找资料", "搜索互联网", "查下最新", "搜索资料", "联网", "查资料", "调研", "调查", "web search", "search the web", "web_search") {
				want["web_search"] = true
			}
			if has("skill", "技能") {
				want["activate_skill"] = true
				want[agent.ListSkillsTool] = true
			}
			for _, role := range []agent.Name{agent.GeneralSub, agent.ExploreSub, agent.VerifySub} {
				if has(string(role)) {
					want[string(role)] = true
				}
			}
			// Expose the verifier for explicit independent checks. Ordinary tests
			// and self-checks should not carry a subagent schema.
			if has("独立验收", "独立复核", "独立验证", "验收子代理", "验证子代理",
				"independent verification", "independent acceptance check", "verification subagent", "verify subagent", "verify sub-agent") {
				want[string(agent.VerifySub)] = true
			}
			if has("计划", "规划", agent.PlanTool, "plan ", "分步骤", "多步骤", "分阶段", "分工", "implement and test") {
				want[agent.PlanTool] = true
			}
			if has("问我", "先确认", "ask me", "澄清", "request_user_input") {
				want[agent.AskTool] = true
			}
			if has("浏览器", "browser", "打开网页") {
				want["browser_tabs"] = true
				want["browser_snapshot"] = true
				want["browser_navigate"] = true
			}
		}
		if it.Kind != conversation.ItemToolCall || it.Call == nil {
			continue
		}
		name := it.Call.Tool
		// Keep auto-disclosed tools available for retries in the same turn.
		if it.Status == conversation.Done && name != agent.LoadToolsTool {
			want[name] = true
		}
		if it.Task != "" && name == agent.RunCommandTool {
			want["command_session"] = true
		}
		if completedCall(it) {
			if len(it.Result.Output) > minOutputTokens && llm.EstimateTokens(OutputText(it.Result.Output)) > endedObservationTokens || strings.Contains(string(it.Result.Output), `"truncated":true`) {
				want[agent.ReadOutputTool] = true
			}
			switch name {
			case "web_search":
				want["web_fetch"] = true
			case "activate_skill":
				want[agent.ReadSkillResourceTool] = true
			case "list_skills":
				want["activate_skill"] = true
			}
		}
	}
	return want
}

func Promote(sent, deferred []Tool, name string) ([]Tool, []Tool) {
	for i, t := range deferred {
		if t.Name == name {
			sent = append(sent, t)
			deferred = slices.Delete(deferred, i, i+1)
			if len(deferred) == 0 {
				sent = slices.DeleteFunc(sent, func(t Tool) bool { return t.Name == agent.LoadToolsTool })
			}
			break
		}
	}
	return sent, deferred
}
