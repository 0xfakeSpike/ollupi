package main

import "github.com/0xfakeSpike/ollupi/conversation"

// taskCost counts recorded responses, including compactions and responses
// with no visible item. The original turn and items remain root-only.
type taskCost struct {
	Children  int   `json:"children"`
	Responses int   `json:"responses"`
	Calls     int   `json:"calls"`
	Input     int64 `json:"input"`
	Cached    int64 `json:"cached"`
	Output    int64 `json:"output"`
	Complete  bool  `json:"complete"`
}

func measureTask(root conversation.View, turns []string, view func(string) (conversation.View, error)) taskCost {
	cost := taskCost{Complete: true}
	selected := make(map[string]bool, len(turns))
	for _, id := range turns {
		selected[id] = true
	}
	seen := map[string]bool{}
	var visit func(conversation.View, bool)
	visit = func(v conversation.View, main bool) {
		if len(v.Turns) == 0 {
			cost.Complete = false
		}
		for _, t := range v.Turns {
			if (!main || selected[t.ID]) && t.Ended == nil {
				cost.Complete = false
			}
		}
		for _, r := range v.Responses {
			if main && !selected[r.Turn] {
				continue
			}
			cost.Responses++
			cost.Input += r.Usage.InputTokens
			cost.Cached += r.Usage.CachedInputTokens
			cost.Output += r.Usage.OutputTokens
			if r.Usage.InputTokens == 0 {
				cost.Complete = false
			}
		}
		for _, it := range v.Items {
			if it.Kind != conversation.ItemToolCall || (main && !selected[it.Turn]) {
				continue
			}
			cost.Calls++
			// Follow launches only. The later report also names the child.
			if it.Child == "" || seen[it.Child] {
				continue
			}
			seen[it.Child] = true
			cost.Children++
			child, err := view(it.Child)
			if err != nil {
				cost.Complete = false
				continue
			}
			visit(child, false)
		}
	}
	visit(root, true)
	return cost
}
