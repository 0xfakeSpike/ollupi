package prompt

import (
	"fmt"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

const compactionInstructions = `You are performing a CONTEXT CHECKPOINT COMPACTION. Write a handoff summary for another language model that will resume this conversation. Include:
- the user's requests, preferences, and constraints, and the decisions made;
- current progress: what has been done, with the exact facts, ids, paths, and results it produced;
- what remains to be done, as clear next steps.
Be concise and structured. Write in the user's language. Do not call tools.`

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
	summarized := in.Items[:w.keepCut(in.Items)]
	instructions := llm.ChatMessage{Role: llm.RoleUser, Content: compactionInstructions}
	keep := 0
	if latestCompaction(summarized) >= 0 {
		keep = 1
	}
	obs := newObservations(summarized, w.artifactBudget())
	natives := nativesOf(in.Responses)
	rendered := map[int][]llm.ChatMessage{}
	render := func(limit int) ([]llm.ChatMessage, error) {
		if messages, ok := rendered[limit]; ok {
			return messages, nil
		}
		messages, _, err := w.transcript(obs, natives, summarized, limit, false, true)
		rendered[limit] = messages
		return messages, err
	}
	full, err := render(maxObservationTokens)
	if err != nil {
		return Request{}, err
	}
	target := percentOf(w.inputTokens, compactionPercent)
	for from := keep; ; {
		build := func(limit int) (Request, error) {
			messages, err := render(limit)
			if err != nil {
				return Request{}, err
			}
			r := Request{System: summarizerSystem, Messages: slices.Concat(messages[:keep], messages[from:], []llm.ChatMessage{instructions})}
			// A summarizer needs no tools, and the request is smaller without them;
			// the arguments of the calls in the history still have to be JSON the
			// server can parse, which the providers make sure of.
			r.Stats = w.stats(summarizerSystem, r.Messages, nil)
			w.calibrate(&r.Stats, summarized, in.Responses)
			r.Through, r.ThroughSeq = through(summarized)
			return r, nil
		}
		r, err := w.fitted(w.inputTokens, build)
		if err != nil {
			return Request{}, err
		}
		if r.Stats.CalibratedTokens <= target {
			return r, nil
		}
		next := nextUserMessage(full, from)
		if next < 0 {
			// Every turn but one is gone and the request still costs more than a
			// summary may take. Clipping the results it carries is the only lever
			// left, and a summarizer that sees the last turn in outline is worth
			// more than one that never runs at all.
			r, err = w.fitted(target, build)
			if err != nil {
				return Request{}, err
			}
			if r.Stats.CalibratedTokens <= target || r.Stats.CalibratedTokens <= w.inputTokens {
				// A request that still fits the window is better than none.
				return r, nil
			}
			return Request{}, fmt.Errorf("prompt: the compaction request needs %d tokens even with every tool result clipped; model %s allows %d", r.Stats.CalibratedTokens, w.model, w.inputTokens)
		}
		from = next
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
	return llm.EstimateTokens(text) + 8
}

// through says how far a summary reaches: the moment of its last item, and the
// seq after which the transcript keeps what the log holds.
func through(items []conversation.Item) (at, seq int64) {
	if len(items) > 0 {
		last := items[len(items)-1]
		return last.Updated, last.Seq
	}
	return 0, 0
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
	for _, it := range items[latestCompaction(items)+1:] {
		if it.Kind != conversation.ItemCompaction && it.Kind != conversation.ItemMemory {
			return true
		}
	}
	return false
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

func nextUserMessage(messages []llm.ChatMessage, from int) int {
	for i := from + 1; i < len(messages); i++ {
		if messages[i].Role == llm.RoleUser {
			return i
		}
	}
	return -1
}
