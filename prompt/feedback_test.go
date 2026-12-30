package prompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/redact"
)

func TestToolFeedbackWhitespace(t *testing.T) {
	for _, text := range []string{"  a\r\n", " \n", "\t中文 \n\n"} {
		raw, _ := json.Marshal(text)
		o := newObservations(nil, 0)
		got := o.render(conversation.Item{ID: "tool", Result: &conversation.Result{Output: raw}}, 1000)
		if got != text {
			t.Errorf("rendered %q as %q", text, got)
		}
	}
}

func TestOmittedRangeReassemblesExactly(t *testing.T) {
	input := strings.Repeat("  字😀\r\n ", 10000)
	var a, b int
	got := clip(input, 512, redact.Spans, func(i, j int) string { a, b = i, j; return "[CUT]" })
	left, right, ok := strings.Cut(got, "[CUT]")
	if !ok || a >= b || left+string([]rune(input)[a:b])+right != input {
		t.Fatalf("cannot reassemble [%d,%d)", a, b)
	}
}
