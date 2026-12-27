package run

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/google/uuid"
)

const (
	maxConsecutiveRecoveries = 3
	maxTurnRecoveries        = 6
	recoveryOutputWindows    = 4
)

// Rebuild from committed responses, so a checkpoint or a runner restart
// cannot reset the allowance. A new user instruction supersedes a fragment.
type recovery struct {
	kind, text, item, response         string
	consecutive, stalled, total, calls int
	remaining                          int64
	guard, stoppedEmpty                bool
	reasoningCuts                      int
}

func recoveryOf(s *step) recovery {
	var user int64
	for _, it := range slices.Backward(s.items) {
		if it.Kind == conversation.ItemUserMessage {
			user = it.Seq
			break
		}
	}
	b := recovery{remaining: recoveryOutputWindows * int64(s.window.OutputLimit())}
	for _, response := range s.v.Responses {
		if response.Turn != s.turn.ID || response.Compaction {
			continue
		}
		b.calls++
		if response.Recovery {
			b.total++
			// Missing usage consumes the full allowance for budgeting only.
			spent := response.Usage.OutputTokens
			if spent <= 0 {
				spent = int64(s.window.OutputLimit())
			}
			b.remaining -= spent
		}
		if response.Seq < user {
			continue
		}
		cut := response.Truncated
		if cut == nil {
			b.kind, b.text, b.item, b.response = "", "", "", ""
			b.consecutive, b.stalled, b.reasoningCuts, b.stoppedEmpty = 0, 0, 0, false
			continue
		}
		// An empty response interrupted no call, so repeating one later, such
		// as a test after an edit, is not a replay to refuse.
		b.stoppedEmpty = cut.StoppedEmpty
		b.guard = b.guard || !cut.StoppedEmpty
		b.kind, b.item, b.response = cut.Kind, cut.Item, response.ID
		b.consecutive++
		if cut.Kind == "reasoning" && !cut.StoppedEmpty {
			b.reasoningCuts++
		} else {
			b.reasoningCuts = 0
		}
		b.text += cut.Text
		if cut.Kind == "text" && strings.TrimSpace(cut.Text) != "" {
			b.stalled = 0
		} else {
			b.stalled++
		}
	}
	return b
}

// After two reasoning-only length stops, allow one small action instead
// of another full generation. Never extend empty stops or interrupted tools.
func (b recovery) shortRetry() bool {
	return b.reasoningCuts == 2 && b.stalled == 2 && b.text == ""
}

func (b recovery) limit(window int) int {
	if b.shortRetry() {
		window = min(window, 4096)
	}
	return int(min(int64(window), b.remaining))
}

func (b recovery) check(ctx context.Context, maxCalls int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, timed := ctx.Deadline()
	switch {
	case b.stalled >= 2 && b.stoppedEmpty:
		return errors.New("no progress: the model returned neither a tool call nor an answer after a retry")
	case b.stalled >= 2 && !b.shortRetry():
		return fmt.Errorf("no progress after %d truncated responses", b.stalled)
	case b.consecutive > maxConsecutiveRecoveries:
		return fmt.Errorf("consecutive recovery limit (%d)", maxConsecutiveRecoveries)
	case b.total >= maxTurnRecoveries:
		return fmt.Errorf("turn recovery limit (%d)", maxTurnRecoveries)
	case b.calls >= maxCalls:
		return fmt.Errorf("model call limit (%d)", maxCalls)
	case b.remaining <= 0:
		return errors.New("recovery output token budget exhausted")
	case timed && time.Until(deadline) < time.Second:
		return errors.New("insufficient time for another model call")
	}
	return nil
}

func (b recovery) tail(ctx context.Context, noTools bool, limit int) []llm.ChatMessage {
	var messages []llm.ChatMessage
	if b.text != "" {
		messages = append(messages, llm.ChatMessage{Role: llm.RoleAssistant, Content: b.text})
	}
	left := min(maxConsecutiveRecoveries-b.consecutive, maxTurnRecoveries-b.total-1)
	if b.stoppedEmpty || b.shortRetry() {
		left = 0
	}
	cause := "Output limit reached."
	if b.stoppedEmpty {
		cause = "The last response ended with neither a tool call nor an answer."
	}
	hint := fmt.Sprintf("[runtime] "+cause+" This response has at most %d tokens and %d further retries. ", limit, left)
	switch {
	case b.stoppedEmpty:
		hint += "Keep deliberation brief. "
	case b.shortRetry():
		hint += "Two generations ended before producing usable output. Skip planning and use the smallest independent step. "
	case b.kind == "reasoning" && !noTools:
		hint += "The last generation used the output budget without delivering an answer or tool call. Keep deliberation brief. Save the smallest useful result before continuing. "
	case b.kind == "tools":
		hint += "No call from the interrupted batch ran. Discard its arguments. Save a large file one section per call. "
	case b.kind == "reasoning" || b.kind == "empty":
		hint += "No usable answer in the last generation. Keep deliberation brief. "
	}
	if b.text != "" && b.kind != "tools" {
		hint += "Continue exactly at the last visible character. Preserve whitespace and open code blocks. Do not repeat the prefix. "
	}
	switch {
	case noTools:
		hint += "Finish concisely from existing evidence without tools."
	case b.stoppedEmpty:
		hint += "Use completed results. If work remains, make the next call now. Otherwise give the answer."
	default:
		hint += "Use completed results. Never repeat a command or write. If work remains, issue one small complete call now. Check the current file before resuming with a targeted edit. Otherwise finish concisely."
	}
	if deadline, ok := ctx.Deadline(); ok {
		hint += fmt.Sprintf(" At most %ds left in this run. Avoid repeated setup or exploration. Reserve time to verify and deliver.", max(0, int(time.Until(deadline).Seconds())))
	}
	return append(messages, llm.ChatMessage{Role: llm.RoleUser, Content: hint})
}

// Remove a replayed prefix or a substantial exact seam. Never trim short
// punctuation or indentation: repeated delimiters can be significant in code.
func novelText(previous, next string) string {
	if previous == "" || next == "" {
		return next
	}
	if strings.HasPrefix(next, previous) {
		return next[len(previous):]
	}
	if len(next) >= 16 && strings.Contains(previous, next) {
		return ""
	}
	if len(next) >= 4 && strings.HasSuffix(previous, next) && strings.TrimSpace(next) != "" {
		return ""
	}
	for n := min(len(previous), len(next), 4096); n >= 16; n-- {
		if previous[len(previous)-n:] == next[:n] {
			return next[n:]
		}
	}
	return next
}

func (b recovery) logCut(turn string, cut *conversation.Truncation, u conversation.Usage) {
	b.consecutive++
	b.log(turn, "truncated", cut.Kind, u, "requested_output", cut.RequestedOutput, "requested_thinking", cut.RequestedThinking, "reasoning_tokens", cut.ReasoningTokens,
		"reasoning_runes", cut.ReasoningRunes, "stopped_empty", cut.StoppedEmpty)
}

func (b recovery) log(turn, event, kind string, u conversation.Usage, details ...any) {
	slog.Info("run: output recovery", append([]any{"turn", turn, "event", event, "kind", kind,
		"recoveries", b.total, "consecutive", b.consecutive, "input_tokens", u.InputTokens, "output_tokens", u.OutputTokens}, details...)...)
}

// ModelResponded is also the usage ledger. Even a failed stream may have
// delivered usage before its error. Never synthesize missing counts.
func (r *Runner) modelFailure(ctx context.Context, s *step, b recovery, err error, record *conversation.ModelResponded) error {
	cause := fmt.Errorf("run: model call: %w", err)
	var entries []conversation.Entry
	if record != nil && (record.Recovery || record.Usage != (conversation.Usage{})) {
		entries = append(entries, conversation.Entry{Turn: s.turn.ID, Body: *record})
	}
	if b.kind != "" {
		cause = fmt.Errorf("run: output recovery (%s, %d attempts): %w", b.kind, b.total, err)
		var u conversation.Usage
		if record != nil {
			if record.Truncated != nil {
				b.logCut(s.turn.ID, record.Truncated, record.Usage)
			}
			u = record.Usage
		}
		b.log(s.turn.ID, "failed", b.kind, u)
		if b.text != "" {
			entries = append(entries, conversation.Entry{Turn: s.turn.ID, Item: b.item, Body: conversation.AgentMessage{Text: b.text, Response: b.response}})
		}
	}
	if ctx.Err() == nil {
		entries = append(entries, conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: conversation.ModelFailed{Error: cause.Error()}})
	} else if len(entries) > 0 {
		// No more model or tool work. Allow only a bounded accounting write.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
		defer cancel()
	}
	if len(entries) == 0 {
		return cause
	}
	committed, writeErr := r.commitGeneration(ctx, s, record, entries, false)
	if writeErr == nil && !committed {
		return nil
	}
	return errors.Join(cause, writeErr)
}
