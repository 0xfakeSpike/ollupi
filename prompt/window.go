package prompt

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

type Window struct {
	model       string
	inputTokens int
}

func NewWindow(model string, limits llm.Limits) Window {
	return Window{model: model, inputTokens: limits.Input()}
}

const (
	autoCompactPercent = 65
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
	toolPercent        = 10
	skillPercent       = 4
	memoryPercent      = 8
	maxMemoryTokens    = 4000
	userMessagePercent = 10
	sentLayout         = "Mon 2006-01-02 15:04 -07:00"
)

func percentOf(inputTokens, pct int) int { return max(minOutputTokens, inputTokens*pct/100) }

func (w Window) MemoryBudget() int { return min(maxMemoryTokens, w.inputTokens*memoryPercent/100) }

func (w Window) artifactBudget() int { return percentOf(w.inputTokens, artifactPercent) }

type Context struct {
	Items     []conversation.Item
	Responses []conversation.Response
	// Parts is the system prompt, as Window.SystemParts gives it: kept apart
	// so that the parts of a request can be stored and told apart by part.
	Parts []string
	Tools []llm.ToolSpec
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

func (w Window) Build(in Context) (Request, error) {
	compactable, natural := 0, 0
	obs := newObservations(in.Items, w.artifactBudget())
	natives := nativesOf(in.Responses)
	clipEnded, err := w.clipsEnded(obs, natives, in)
	if err != nil {
		return Request{}, err
	}
	r, err := w.fitted(w.inputTokens, func(limit int) (Request, error) {
		messages, fixed, err := w.transcript(obs, natives, in.Items, limit, clipEnded, false)
		if err != nil {
			return Request{}, err
		}
		r := Request{System: in.System(), SystemParts: in.Parts, Messages: messages}
		r.Stats = w.stats(in.System(), messages, in.Tools)
		if s := latestRecall(in.Items); s != nil {
			r.Stats.MemoryTokens = llm.EstimateTokens(s.Text)
			r.Stats.GlobalMemory, r.Stats.LocalMemory = memory.Section(s.Memories, true), memory.Section(s.Memories, false)
		}
		w.calibrate(&r.Stats, in.Items, in.Responses)
		if limit == maxObservationTokens {
			compactable, natural = scaled(r.Stats, r.Stats.MessagesTokens-fixed), r.Stats.CalibratedTokens
		}
		return r, nil
	})
	if err != nil {
		return Request{}, err
	}
	r.NeedsCompaction = natural > r.Stats.CompactAtTokens &&
		hasItemsAfterCompaction(in.Items) && compactable >= percentOf(w.inputTokens, compactMinPercent)
	if r.Stats.CalibratedTokens > w.inputTokens && !r.NeedsCompaction {
		return Request{}, fmt.Errorf("prompt: the request needs %d tokens even with the latest tool results clipped and nothing is left to compact; model %s allows %d", r.Stats.CalibratedTokens, w.model, w.inputTokens)
	}
	return r, nil
}

func (w Window) clipsEnded(obs *observations, natives map[string][]byte, in Context) (bool, error) {
	full, _, err := w.transcript(obs, natives, in.Items, maxObservationTokens, false, false)
	if err != nil {
		return false, err
	}
	clipped, _, err := w.transcript(obs, natives, in.Items, maxObservationTokens, true, false)
	if err != nil {
		return false, err
	}
	saved := w.stats(in.System(), full, in.Tools).MessagesTokens - w.stats(in.System(), clipped, in.Tools).MessagesTokens
	return saved >= percentOf(w.inputTokens, compactMinPercent), nil
}

// fitted shrinks what the transcript keeps of each tool result until the request
// fits cap, which is the whole window for a call that must go out and the
// summary's own budget for one that can be made smaller.
func (w Window) fitted(cap int, build func(limit int) (Request, error)) (Request, error) {
	for limit := maxObservationTokens; ; limit = max(minOutputTokens, limit/2) {
		r, err := build(limit)
		if err != nil || r.Stats.CalibratedTokens <= cap || limit == minOutputTokens {
			return r, err
		}
	}
}

func scaled(s conversation.ContextStats, tokens int) int {
	if s.EstimatedTokens > 0 && s.CalibratedTokens > s.EstimatedTokens {
		return tokens * s.CalibratedTokens / s.EstimatedTokens
	}
	return tokens
}

func (w Window) stats(system string, messages []llm.ChatMessage, tools []llm.ToolSpec) conversation.ContextStats {
	s := conversation.ContextStats{
		Model:           w.model,
		BudgetTokens:    w.inputTokens,
		CompactAtTokens: w.inputTokens * autoCompactPercent / 100,
		SystemTokens:    llm.EstimateTokens(system),
		MessagesTokens:  llm.EstimateTokens(prettyJSON(messages)) + partTokens(messages),
		ToolsTokens:     llm.EstimateTokens(prettyJSON(tools)),
	}
	s.EstimatedTokens = s.SystemTokens + s.MessagesTokens + s.ToolsTokens
	s.CalibratedTokens = s.EstimatedTokens
	return s
}

func (w Window) calibrate(s *conversation.ContextStats, items []conversation.Item, responses []conversation.Response) {
	compaction := latestCompaction(items)
	from := int64(0)
	if compaction >= 0 {
		from = items[compaction].Seq
		if items[compaction].ThroughSeq > 0 {
			from = items[compaction].ThroughSeq
		}
	}
	for i := len(responses) - 1; i >= 0; i-- {
		r := responses[i]
		if r.Usage.InputTokens <= 0 || r.Stats.EstimatedTokens <= 0 || r.Stats.Model != w.model {
			continue
		}
		if r.Seq > from && !r.Compaction {
			s.CalibratedTokens = max(0, int(r.Usage.InputTokens)+s.EstimatedTokens-r.Stats.EstimatedTokens)
		} else {
			s.CalibratedTokens = max(s.EstimatedTokens, int(int64(s.EstimatedTokens)*r.Usage.InputTokens/int64(r.Stats.EstimatedTokens)))
		}
		return
	}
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
