package prompt

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/redact"
)

const compactionInstructions = `You are performing a CONTEXT CHECKPOINT COMPACTION. Write a handoff summary for another language model that will resume this conversation. Include:
- the user's requests, preferences, and constraints, and the decisions made;
- current progress: what has been done, with the exact facts, ids, paths, and results it produced;
- what remains to be done, as clear next steps.
Carry forward the earlier checkpoint together with the new history. Be concise and structured. Write in the user's language. Do not call tools.`

// summarizerSystem is the whole system prompt of a summary request: the agent's
// own is written to make it work, and its rules, skills and project cost more
// than they say to a model that only writes a handoff. What it summarizes is
// asked for in compactionInstructions.
const summarizerSystem = "You write handoff summaries: a model that never saw this conversation reads yours and continues the work from it. " +
	"Nothing you write is shown to the user as an answer. Keep the facts, ids, paths and results as they were."

// Compaction builds the request that summarizes the history a turn no longer
// needs verbatim. The newest turns are left out of it: they stay in the
// transcript as they were, so the work in hand carries on without a round trip
// through the summary.
func (w Window) Compaction(in Context) (Request, error) {
	start, checkpoint := historyStart(in.Items)
	var pending []conversation.Item
	for _, it := range in.Items[start:] {
		if summaryItem(it) {
			pending = append(pending, it)
		}
	}
	if len(pending) == 0 {
		return Request{}, fmt.Errorf("prompt: no history left to summarize")
	}
	items := pending[:w.keepCut(pending)]
	// A boundary may fall inside a turn, but a provider's assistant response
	// and the tools it called must be replayed together.
	var ends []int
	for i := 0; i < len(items); {
		it := items[i]
		i++
		if inResponse(it, it.Response) {
			for i < len(items) && inResponse(items[i], it.Response) {
				i++
			}
		}
		ends = append(ends, i)
	}
	obs := newObservations(items, w.artifactBudget())
	target := min(w.inputTokens, percentOf(w.inputTokens, compactionPercent))
	build := func(end, limit int, excerpt bool) (Request, error) {
		messages, _, err := w.transcript(obs, nil, items[:end], limit, false, true)
		if err != nil {
			return Request{}, err
		}
		if excerpt {
			summaryExcerpts(messages, limit)
		}
		describeSummaryTools(messages)
		if checkpoint >= 0 {
			prior := llm.ChatMessage{Role: llm.RoleUser, Content: summaryPrefix + "\n\n" + in.Items[checkpoint].Text}
			messages = slices.Insert(messages, 0, prior)
		} else if len(messages) > 0 && messages[0].Role != llm.RoleUser {
			messages = slices.Insert(messages, 0, llm.ChatMessage{Role: llm.RoleUser, Content: "Conversation history to summarize:"})
		}
		messages = append(messages, llm.ChatMessage{Role: llm.RoleUser, Content: compactionInstructions})
		r := Request{System: summarizerSystem, Messages: messages}
		r.Stats = w.stats(r.System, messages, nil)
		// A summary has different system text, tools and message layout. An
		// additive correction measured on an ordinary request doesn't transfer.
		w.calibrate(&r.Stats, in.Items, in.Responses, true)
		last := items[end-1]
		r.Through, r.ThroughSeq = last.Updated, last.Seq
		return r, nil
	}
	// Choose a contiguous prefix. A subsequent checkpoint continues exactly
	// where this one stopped, including when both happen in the same turn.
	var best Request
	for lo, hi := 0, len(ends)-1; lo <= hi; {
		mid := lo + (hi-lo)/2
		r, err := build(ends[mid], maxObservationTokens, false)
		if err != nil {
			return Request{}, err
		}
		if r.Stats.CalibratedTokens <= target {
			best = r
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best.ThroughSeq != 0 {
		return best, nil
	}
	// One atomic exchange can itself exceed the budget, e.g. a write_file
	// payload or an attachment. Keep an identified excerpt of that exchange.
	r, err := w.fitted(target, func(limit int) (Request, error) { return build(ends[0], limit, true) })
	if err != nil {
		return Request{}, err
	}
	if r.Stats.CalibratedTokens > target {
		return Request{}, fmt.Errorf("prompt: smallest summary of item %s needs %d tokens; summary budget is %d", items[0].ID, r.Stats.CalibratedTokens, target)
	}
	return r, nil
}

// Describe past tools as history. A summary requests no tools, so it does
// not need to replay provider-specific signed function calls or arguments.
func describeSummaryTools(messages []llm.ChatMessage) {
	for i := range messages {
		m := &messages[i]
		if m.Role == llm.RoleTool {
			m.Role = llm.RoleUser
			m.Content = "Tool result for " + m.ToolCallID + ":\n" + m.Content
			m.ToolCallID = ""
		}
		if len(m.ToolCalls) > 0 {
			var text strings.Builder
			text.WriteString(m.Content)
			for _, c := range m.ToolCalls {
				fmt.Fprintf(&text, "\nTool call %s (%s): %s", c.Name, c.ID, c.Arguments)
			}
			m.Content = text.String()
			m.ToolCalls = nil
		}
	}
}

// summaryExcerpts bounds a single exchange without changing the stored conversation.
func summaryExcerpts(messages []llm.ChatMessage, limit int) {
	for i := range messages {
		m := &messages[i]
		m.Content = clip(m.Content, limit, redact.Spans, omitted)
		m.ReasoningContent = clip(m.ReasoningContent, limit, redact.Spans, omitted)
		for j := range m.ToolCalls {
			call := &m.ToolCalls[j]
			if llm.EstimateTokens(call.Arguments) <= limit {
				continue
			}
			var location struct {
				Path string `json:"path,omitempty"`
			}
			_ = json.Unmarshal([]byte(call.Arguments), &location)
			outline := map[string]string{"arguments_excerpt": clip(call.Arguments, limit, redact.Spans, omitted)}
			if location.Path != "" {
				outline["path"] = clip(location.Path, limit, redact.Spans, omitted)
			}
			encoded, _ := json.Marshal(outline)
			call.Arguments = string(encoded)
		}
		var parts []llm.ContentPart
		for _, p := range m.Parts {
			if p.Tokens > limit {
				if p.Type == llm.PartImage {
					m.Content += fmt.Sprintf("\n[image %q omitted from summary; estimated %d tokens]", p.Name, p.Tokens)
					continue
				}
				p.TextBudget, p.Tokens = limit, limit
			}
			parts = append(parts, p)
		}
		m.Parts = parts
	}
}

// keepCut is where the summary stops: the newest turns stay in the transcript as
// they were, up to keepPercent of the window, so a compaction does not take the
// work in hand away from the model. A turn too big to keep on its own is
// summarized instead, clipped to what a summary may take.
func (w Window) keepCut(items []conversation.Item) int {
	budget := percentOf(w.inputTokens, keepPercent)
	cut, used, newest := len(items), 0, -1
	for i := len(items) - 1; i >= 0; {
		turn := items[i].Turn
		cost, first := 0, i
		for ; first >= 0 && items[first].Turn == turn; first-- {
			cost += itemCost(items[first])
		}
		if newest < 0 {
			newest = first + 1
		}
		if used+cost > budget {
			break
		}
		used += cost
		cut = first + 1
		i = first
	}
	if cut == 0 {
		// Every turn fits what a tail may take, so a summary would summarize
		// nothing: hold the newest turn back and cover the rest.
		if cut = newest; cut == 0 {
			return len(items)
		}
	}
	return cut
}

func itemCost(it conversation.Item) int {
	text := it.Text
	if it.Result != nil {
		text += OutputText(it.Result.Output)
	}
	if it.Call != nil {
		text += it.Call.Arguments
	}
	cost := llm.EstimateTokens(text) + 8
	for _, att := range it.Attachments {
		cost += att.Tokens
	}
	return cost
}

// Transcript order groups queued messages by turn; their sequence numbers
// can interleave. Resume after the exact item stored in the checkpoint.
func historyStart(items []conversation.Item) (start, checkpoint int) {
	c := latestCompaction(items)
	if c < 0 {
		return 0, -1
	}
	if seq := items[c].ThroughSeq; seq > 0 {
		if i := slices.IndexFunc(items[:c], func(it conversation.Item) bool { return it.Seq == seq }); i >= 0 {
			return i + 1, c
		}
		// A missing boundary cannot establish coverage of any visible item.
		return 0, c
	}
	// Older checkpoint records covered everything before the marker.
	return c + 1, c
}

func summaryItem(it conversation.Item) bool {
	return it.Kind != conversation.ItemCompaction && it.Kind != conversation.ItemMemory && it.Kind != conversation.ItemError
}

func latestCompaction(items []conversation.Item) int {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == conversation.ItemCompaction {
			return i
		}
	}
	return -1
}

func hasItemsAfterCompaction(items []conversation.Item) bool {
	start, _ := historyStart(items)
	return slices.ContainsFunc(items[start:], summaryItem)
}

const summaryPrefix = "Another language model started this conversation and produced the summary below. Use it to continue the work without repeating what was already done."

func (w Window) compactedHistory(before []conversation.Item, summary string) string {
	var b strings.Builder
	for i := len(before) - 1; i >= 0; i-- {
		if it := before[i]; it.Kind == conversation.ItemUserMessage {
			b.WriteString("Latest user message before this summary: " + sentLine(it) + "\n\n")
			break
		}
	}
	if users := recentUserMessages(before, percentOf(w.inputTokens, userMessagePercent)); len(users) > 0 {
		b.WriteString("Earlier messages from the user:\n")
		for _, text := range users {
			b.WriteString("- " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n  ") + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(summaryPrefix + "\n\n" + strings.TrimSpace(summary))
	kept, dropped := recentArtifacts(activeArtifacts(before), w.artifactBudget())
	for _, artifact := range kept {
		fmt.Fprintf(&b, "\n\n--- active %s: %s ---\n%s", artifact.Kind, artifact.Name, artifact.Content)
	}
	for _, artifact := range dropped {
		fmt.Fprintf(&b, "\n\n--- %s %s was active earlier; its content no longer fits here, so load it again if it is still needed ---", artifact.Kind, artifact.Name)
	}
	return b.String()
}

func recentUserMessages(items []conversation.Item, budget int) []string {
	var out []string
	used := 0
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind != conversation.ItemUserMessage {
			continue
		}
		text := items[i].Text
		if from := items[i].From; from != nil {
			text = "(sent" + onBehalf(from) + ") " + text
		}
		cost := llm.EstimateTokens(text) + 4
		if used+cost > budget {
			break
		}
		used += cost
		out = append([]string{text}, out...)
	}
	return out
}
