package prompt

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/redact"
)

type Window struct {
	model       string
	inputTokens int
	limits      llm.Limits
}

func (w Window) OutputLimit() int { return min(w.limits.Output, w.limits.Context) }

func NewWindow(model string, limits llm.Limits) Window {
	limits = limits.WithDefaults()
	return Window{model: model, inputTokens: limits.Input(), limits: limits}
}

const (
	// Applies to the input budget after output reservation and MaxInput.
	countAtPercent     = 60
	autoCompactPercent = 80
	compactMinPercent  = 10
	// compactionPercent is the part of the window a summary request may take.
	// A request that filled the window was the heaviest thing the engine asked
	// of a model, and the oldest turns are already in the summary it keeps.
	compactionPercent = 40
	// keepPercent is the part of the window the turns after a summary may take:
	// the newest work stays verbatim, and the summary has the rest.
	keepPercent        = 20
	responsePercent    = 25
	minPooledTokens    = 512
	artifactPercent    = 15
	skillPercent       = 4
	memoryPercent      = 2
	maxMemoryTokens    = 3200
	userMessagePercent = 10
	sentLayout         = "Mon 2006-01-02 15:04 -07:00"
)

func percentOf(inputTokens, pct int) int { return max(minOutputTokens, inputTokens*pct/100) }

func (w Window) MemoryBudget() int {
	return min(maxMemoryTokens, percentOf(w.inputTokens, memoryPercent))
}

func (w Window) artifactBudget() int { return percentOf(w.inputTokens, artifactPercent) }

type Context struct {
	// Later declarations follow a complete exchange. Summary requests omit them.
	declarations map[string]llm.ChatMessage
	// CountTokens measures a complete candidate with the active provider.
	// Nil or a nonpositive result leaves local calibration in effect.
	CountTokens func(Request) int `json:"-"`
	Connection  string
	OmitMemory  bool
	Items       []conversation.Item
	Responses   []conversation.Response
	// Parts is the system prompt, as Window.SystemParts gives it: kept apart
	// so that the parts of a request can be stored and told apart by part.
	Parts []string
	Tools []llm.ToolSpec
	// Tail is transient runtime guidance. Charge it to the window but never summarize it.
	Tail []llm.ChatMessage
}

// System is the system prompt as the model sees it.
func (c Context) System() string { return strings.Join(c.Parts, "\n\n") }

// Transcript groups items by turn for the model. A queued message can arrive
// before the active turn's answer, but belongs after that turn once it starts.
func Transcript(v conversation.View) []conversation.Item {
	active, _ := v.Active()
	byTurn := make(map[string][]int, len(v.Turns))
	for _, t := range v.Turns {
		if t.Ended != nil || t.ID == active.ID {
			byTurn[t.ID] = nil
		}
	}
	count := 0
	for i := range v.Items {
		turn := v.Items[i].Turn
		if indices, visible := byTurn[turn]; visible {
			byTurn[turn] = append(indices, i)
			count++
		}
	}
	if count == 0 {
		return nil
	}
	items := make([]conversation.Item, 0, count)
	for _, t := range v.Turns {
		for _, i := range byTurn[t.ID] {
			items = append(items, v.Items[i])
		}
	}
	return items
}

type Request struct {
	System          string
	SystemParts     []string
	Messages        []llm.ChatMessage
	NeedsCompaction bool
	Stats           conversation.ContextStats
	// Through and ThroughSeq are what a summary covers: the newest turns after
	// them stay in the transcript as they were.
	Through    int64
	ThroughSeq int64
}

// Build previews the agent request, including the work retained after a
// partial checkpoint. A request marked NeedsCompaction must not be sent.
func (w Window) Build(in Context) (Request, error) {
	return w.build(in, false)
}

// Next prepares the request to send, reusing the rendered agent history if
// a checkpoint is needed first.
func (w Window) Next(in Context) (Request, error) {
	return w.build(in, true)
}

func (w Window) build(in Context, automatic bool) (Request, error) {
	start, checkpoint := historyStart(in.Items)
	obs := newObservations(in.Items, w.artifactBudget())
	system := in.System()
	calibrate := w.calibration(in, false)
	measure := func(messages []llm.ChatMessage) conversation.ContextStats {
		stats := w.stats(system, messages, in.Tools)
		stats.Connection, stats.CalibratedTokens = in.Connection, calibrate(stats.EstimatedTokens)
		return stats
	}
	// The pressure view can fall below the counting threshold even when
	// it still exceeds the budget. Verify it once the regular view was counted.
	check := func(messages []llm.ChatMessage, stats *conversation.ContextStats, force bool) bool {
		if in.CountTokens == nil || (!force && stats.CalibratedTokens*100 < w.inputTokens*countAtPercent) {
			return false
		}
		n := in.CountTokens(Request{System: system, SystemParts: in.Parts, Messages: messages, Stats: *stats})
		if n <= 0 {
			return false
		}
		stats.CalibratedTokens = n
		return true
	}
	var recall *conversation.Item
	if !in.OmitMemory {
		recall = latestRecall(in.Items)
	}
	var prefix []llm.ChatMessage
	if recall != nil && recall.Text != "" {
		prefix = append(prefix, llm.ChatMessage{Role: llm.RoleUser, Content: recall.Text})
	}
	if checkpoint >= 0 {
		text := w.compactedHistory(obs, in.Items[:min(start, checkpoint)], in.Items[checkpoint].Text)
		prefix = append(prefix, llm.ChatMessage{Role: llm.RoleUser, Content: text})
	}
	for limit := maxObservationTokens; ; limit = max(minOutputTokens, limit/2) {
		history, err := w.transcript(in, start, obs, limit, false)
		if err != nil {
			return Request{}, err
		}
		join := func(history []exchange) []llm.ChatMessage {
			messages := make([]llm.ChatMessage, 0, len(prefix)+len(history))
			messages = append(messages, prefix...)
			for _, e := range history {
				messages = append(messages, e.messages...)
				if declaration, ok := in.declarations[e.last.ID]; ok {
					messages = append(messages, declaration)
				}
			}
			return append(messages, in.Tail...)
		}
		messages := join(history)
		stats := measure(messages)
		counted := check(messages, &stats, limit < maxObservationTokens)
		// A measured oversize prompt may still fit by shortening only old
		// results. Keep the old hard-limit fallback for estimate-only clients.
		if stats.CalibratedTokens > stats.CompactAtTokens && (counted || stats.CalibratedTokens <= w.inputTokens) && limit > endedObservationTokens {
			short, err := w.transcript(in, start, obs, limit, true)
			if err != nil {
				return Request{}, err
			}
			clipped := join(short)
			// Pressure changes tool and report text only.
			if !slices.EqualFunc(messages, clipped, func(a, b llm.ChatMessage) bool { return a.Content == b.Content }) {
				m := measure(clipped)
				verified := counted && check(clipped, &m, true)
				if m.CalibratedTokens <= m.CompactAtTokens && (verified || stats.CalibratedTokens <= w.inputTokens) {
					messages, stats = clipped, m
				}
			}
		}
		compact := false
		if stats.CalibratedTokens > stats.CompactAtTokens {
			older := w.olderHistory(history)
			compact = len(older) > 0 && (stats.CalibratedTokens > w.inputTokens || worthCompacting(older, stats))
			if compact && automatic {
				return w.summary(in, checkpoint, older)
			}
		}
		// If only the fresh input and fixed context remain, an unusually
		// long checkpoint can still crowd out a file that fits on its own.
		if !compact && stats.CalibratedTokens > w.inputTokens && checkpoint >= 0 {
			prior := in.Items[checkpoint].Text
			for budget := llm.EstimateTokens(prior) / 2; budget >= minOutputTokens && stats.CalibratedTokens > w.inputTokens; budget /= 2 {
				excerpt := clip(prior, budget, redact.Spans, omitted)
				messages[len(prefix)-1].Content = w.compactedHistory(obs, in.Items[:min(start, checkpoint)], excerpt)
				stats = measure(messages)
				if stats.CalibratedTokens <= w.inputTokens {
					check(messages, &stats, true)
				}
			}
		}
		if compact || stats.CalibratedTokens <= w.inputTokens {
			if recall != nil {
				stats.MemoryTokens = llm.EstimateTokens(recall.Text)
				stats.GlobalMemory, stats.LocalMemory = memory.Section(recall.Memories, true), memory.Section(recall.Memories, false)
			}
			return Request{System: system, SystemParts: in.Parts, Messages: messages, Stats: stats, NeedsCompaction: compact}, nil
		}
		shrinkable := slices.ContainsFunc(history, func(e exchange) bool {
			return e.last.Kind == conversation.ItemToolCall || e.last.Kind == conversation.ItemReport
		})
		if limit == minOutputTokens || !shrinkable {
			return Request{}, fmt.Errorf("prompt: current input and fixed context need %d tokens; model %s allows %d. Reduce the message or attachments", stats.CalibratedTokens, w.model, w.inputTokens)
		}
	}
}

// Count only what a checkpoint could replace, excluding the system, tools,
// memory, previous checkpoint and work the agent still needs to read.
func worthCompacting(older []exchange, stats conversation.ContextStats) bool {
	tokens := 0
	for _, e := range older {
		tokens += messageTokens(e.messages)
		if scaled(stats, tokens) >= percentOf(stats.BudgetTokens, compactMinPercent) {
			return true
		}
	}
	return false
}

func scaled(s conversation.ContextStats, tokens int) int {
	if s.EstimatedTokens > 0 && s.CalibratedTokens > s.EstimatedTokens {
		return tokens * s.CalibratedTokens / s.EstimatedTokens
	}
	return tokens
}

func messageTokens(messages []llm.ChatMessage) int {
	return llm.EstimateTokens(prettyJSON(messages)) + partTokens(messages)
}

func (w Window) stats(system string, messages []llm.ChatMessage, tools []llm.ToolSpec) conversation.ContextStats {
	s := conversation.ContextStats{
		Model:           w.model,
		BudgetTokens:    w.inputTokens,
		CompactAtTokens: w.inputTokens * autoCompactPercent / 100,
		SystemTokens:    llm.EstimateTokens(system),
		MessagesTokens:  messageTokens(messages),
		ToolsTokens:     llm.EstimateTokens(prettyJSON(tools)),
	}
	s.EstimatedTokens = s.SystemTokens + s.MessagesTokens + s.ToolsTokens
	s.CalibratedTokens = s.EstimatedTokens
	return s
}

// Find a comparable measurement once, even when sizing many candidate
// exchanges. Never let a correction discount new input. Only a growing
// agent transcript shares a prefix with the previous request.
func (w Window) calibration(in Context, summary bool) func(int) int {
	for _, r := range slices.Backward(in.Responses) {
		if r.Compaction != summary || r.Stats.Connection != in.Connection || r.Stats.Model != w.model ||
			r.Usage.InputTokens <= 0 || r.Stats.EstimatedTokens <= 0 {
			continue
		}
		actual, estimated := int(r.Usage.InputTokens), r.Stats.EstimatedTokens
		if actual <= estimated {
			break
		}
		c := latestCompaction(in.Items)
		samePrefix := !summary && (c < 0 || r.Seq > in.Items[c].Seq)
		return func(tokens int) int {
			if samePrefix && tokens >= estimated {
				return tokens + actual - estimated
			}
			return tokens * actual / estimated
		}
	}
	return func(tokens int) int { return tokens }
}

func nativesOf(responses []conversation.Response) map[string][]byte {
	out := map[string][]byte{}
	for _, r := range responses {
		if r.Native != nil {
			out[r.ID] = r.Native
		}
	}
	return out
}

func latestRecall(items []conversation.Item) *conversation.Item {
	for i := len(items) - 1; i >= 0; i-- {
		if it := &items[i]; it.Kind == conversation.ItemMemory {
			return it
		}
	}
	return nil
}

func prettyJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(fmt.Sprintf("prompt: render %T: %v", v, err))
	}
	return string(b)
}

func partTokens(messages []llm.ChatMessage) int {
	n := 0
	for _, m := range messages {
		for _, p := range m.Parts {
			n += p.Tokens
		}
	}
	return n
}
