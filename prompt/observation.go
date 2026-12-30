package prompt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/redact"
)

type observations struct {
	texts    map[string]string
	spans    map[string][][2]int
	rendered map[observationKey]string
	active   map[[2]string]activeArtifact
}

type activeArtifact struct {
	item  string
	shown bool
}

type observationKey struct {
	id     string
	budget int
}

func newObservations(items []conversation.Item, budget int) *observations {
	o := &observations{texts: map[string]string{}, spans: map[string][][2]int{}, rendered: map[observationKey]string{}, active: map[[2]string]activeArtifact{}}
	// Select once across both sides of a checkpoint. A reload supersedes the
	// old version even if there is no space for the new content.
	for _, it := range slices.Backward(items) {
		if !completedCall(it) {
			continue
		}
		for _, a := range slices.Backward(it.Result.Artifacts) {
			key := [2]string{a.Kind, a.Name}
			if _, seen := o.active[key]; seen {
				continue
			}
			cost := llm.EstimateTokens(renderArtifact(a))
			o.active[key] = activeArtifact{item: it.ID, shown: cost <= budget}
			if cost <= budget {
				budget -= cost
			}
		}
	}
	return o
}

func completedCall(it conversation.Item) bool {
	return it.Kind == conversation.ItemToolCall && it.Status == conversation.Done && it.Result != nil
}

func (o *observations) artifacts(it conversation.Item, checkpoint bool) string {
	var parts []string
	for _, a := range it.Result.Artifacts {
		active := o.active[[2]string{a.Kind, a.Name}]
		switch {
		case active.item != it.ID:
			if !checkpoint {
				parts = append(parts, fmt.Sprintf("--- %s %s reloaded later ---", a.Kind, a.Name))
			}
		case active.shown:
			parts = append(parts, renderArtifact(a))
		default:
			parts = append(parts, fmt.Sprintf("--- %s %s omitted; reload if needed ---", a.Kind, a.Name))
		}
	}
	return strings.Join(parts, "\n\n")
}

func (o *observations) callResult(it conversation.Item, outputBudget int) string {
	switch {
	case it.Result != nil:
		key := observationKey{it.ID, outputBudget}
		if text, ok := o.rendered[key]; ok {
			return text
		}
		text := o.render(it, outputBudget)
		o.rendered[key] = text
		return text
	case it.Status == conversation.Errored || it.Status == conversation.Declined:
		return "error: " + clip(it.Error, outputBudget, redact.Spans, omitted)
	}
	return "error: the call did not finish"
}

const (
	maxObservationTokens   = 6000
	endedObservationTokens = 512
	minOutputTokens        = 256
)

func (o *observations) render(it conversation.Item, budget int) string {
	text, ok := o.texts[it.ID]
	if !ok {
		text = OutputText(it.Result.Output)
		o.texts[it.ID] = text
	}
	spans := func(string) [][2]int {
		spans, ok := o.spans[it.ID]
		if !ok {
			spans = redact.Spans(text)
			o.spans[it.ID] = spans
		}
		return spans
	}
	artifacts := o.artifacts(it, false)
	if text == "" {
		text = "(no output)"
	} else {
		text = clip(text, max(minOutputTokens, budget-llm.EstimateTokens(artifacts)), spans, readable(it.ID))
	}
	if artifacts != "" {
		text += "\n\n" + artifacts
	}
	return text
}

func decoded(raw json.RawMessage) any {
	if len(raw) == 0 {
		return ""
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return string(raw)
	}
	return v
}

func omitted(from, to int) string {
	return fmt.Sprintf("\n[... %d characters omitted ...]\n", to-from)
}

func readable(id string) func(from, to int) string {
	return func(from, to int) string {
		return fmt.Sprintf("\n[... omitted %d characters [%d,%d). Read with %s using output_id %q and offset %d ...]\n", to-from, from, to, agent.ReadOutputTool, id, from)
	}
}

// AttachmentText renders the same bounded excerpt the summary budget counted.
func AttachmentText(name, text string, budget int) string {
	text = "--- file: " + name + " ---\n" + text
	if budget <= 0 {
		return text
	}
	return clip(text, budget, redact.Spans, omitted)
}

func clip(s string, budget int, spans func(string) [][2]int, marker func(from, to int) string) string {
	if s == "" || budget <= 0 || llm.EstimateTokens(s) <= budget {
		return s
	}
	runes := []rune(s)
	lo, hi := 0, len(runes)/2
	for lo < hi {
		mid := (lo + hi + 1) / 2
		head, tail := 2*mid/3, len(runes)-(2*mid-2*mid/3)
		if llm.EstimateTokens(string(runes[:head])+marker(head, tail)+string(runes[tail:])) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	head, tail := redact.Cuts(s, spans(s), 2*lo/3, len(runes)-(2*lo-2*lo/3))
	return string(runes[:head]) + marker(head, tail) + string(runes[tail:])
}

const minReadReferenceBytes = 320

// fileReads belongs to one rendering of the visible transcript. Never cache a
// reference on the item: a checkpoint or a smaller budget can hide its source.
type fileReads map[string]*llm.ChatMessage

func (reads fileReads) observe(it conversation.Item, result *llm.ChatMessage, full string, shorter map[*llm.ChatMessage]string) {
	if !completedCall(it) || it.Call.Server != agent.WorkspaceProvider || it.Call.Call == "" ||
		len(it.Attachments) != 0 || len(it.Result.Artifacts) != 0 || full != result.Content {
		return
	}
	var file struct {
		Path, Version, Text                                        string
		StartLine, EndLine, TotalLines, NextOffset, ShortenedLines int
		Binary, TotalLinesAtLeast, Truncated                       bool
	}
	if json.Unmarshal(it.Result.Output, &file) != nil || file.Path == "" || file.Version == "" || file.Text == "" ||
		file.Binary || file.TotalLinesAtLeast || file.Truncated || file.ShortenedLines != 0 || file.NextOffset != 0 ||
		file.StartLine != 1 || file.EndLine < 1 || file.EndLine != file.TotalLines {
		return
	}

	first := reads[file.Path]
	if first == nil || first.Content != full {
		reads[file.Path] = result
		return
	}
	// Keep small results verbatim. Match the whole observation, including
	// version, numbering and line endings, before referencing the first call.
	if len(full) < minReadReferenceBytes || first.ToolCallID == result.ToolCallID {
		return
	}
	ref, _ := json.Marshal(map[string]string{
		"path": file.Path, "version": file.Version, "same_result_as": first.ToolCallID,
	})
	if len(ref) < len(full) {
		result.Content = string(ref)
		// The optional old-turn trim must not clip the source of a reference.
		delete(shorter, first)
	}
}
