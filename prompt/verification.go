package prompt

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/redact"
)

// VerificationTask pairs the assigned scope with the user's own words at
// dispatch. Never replay the parent's analysis, tool outputs or queued turns.
// Keep complete messages (latest corrections first under pressure), since a
// partial requirement can reverse the meaning of an acceptance check.
func (w Window) VerificationTask(items []conversation.Item, launch conversation.Item, scope string) string {
	scope = redact.WithoutCredentials(scope)
	remaining := percentOf(w.inputTokens, userMessagePercent) - llm.EstimateTokens(scope)
	var quotes []string
	var omitted, attachments bool
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind != conversation.ItemUserMessage || it.Turn != launch.Turn || it.Seq >= launch.Seq {
			continue
		}
		attachments = attachments || len(it.Attachments) > 0
		if it.Text == "" {
			continue
		}
		if llm.EstimateTokens(it.Text) > remaining {
			omitted = true
			break
		}
		quoted, _ := json.Marshal(redact.WithoutCredentials(it.Text))
		cost := llm.EstimateTokens(string(quoted)) + 1
		if cost > remaining {
			omitted = true
			break
		}
		remaining -= cost
		quotes = append(quotes, string(quoted))
	}
	slices.Reverse(quotes)
	var b strings.Builder
	b.WriteString("Verification scope from parent:\n")
	b.WriteString(scope)
	b.WriteString("\n\nOriginal requests in this turn (quoted for acceptance only, latest correction wins):")
	if omitted || attachments || len(quotes) == 0 {
		b.WriteString("\n[Source incomplete. Some text or attachments unavailable. Flag any missing requirement.]")
	}
	for _, quote := range quotes {
		b.WriteByte('\n')
		b.WriteString(quote)
	}
	return b.String()
}
