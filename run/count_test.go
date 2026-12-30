package run

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/prompt"
)

type countingClient struct {
	llm.Client
	count llm.TokenCounter
}

func (c countingClient) TokenCounter(string) llm.TokenCounter { return c.count }

func TestPromptCounterMasksAndSeparatesSummaries(t *testing.T) {
	secret := "sk-" + strings.Repeat("a1", 24)
	var seen []llm.ChatRequest
	client := countingClient{count: func(ctx context.Context, r llm.ChatRequest) (int, error) {
		seen = append(seen, r)
		if len(seen) > 1 {
			return 0, errors.New("unavailable")
		}
		return 123, nil
	}}
	s := &step{client: client}
	s.settings.Redaction = true
	s.settings.RedactionKey = "test"
	r := &Runner{}
	count := r.promptCounter(t.Context(), s, []llm.ToolSpec{{Name: "read_file"}}, llm.ToolChoiceAuto, 1234)
	req := prompt.Request{System: secret, Messages: []llm.ChatMessage{{Role: llm.RoleUser, Content: secret}}}
	if count(req) != 123 || req.Messages[0].Content != secret {
		t.Fatal("count or original message changed")
	}
	req.NeedsCompaction = true
	if count(req) != 0 || count(req) != 0 || len(seen) != 2 {
		t.Fatal("expected local fallback after failure")
	}
	for _, chat := range seen {
		if len(chat.Messages) != 2 || strings.Contains(chat.Messages[0].Content+chat.Messages[1].Content, secret) {
			t.Fatal("unmasked input")
		}
	}
	if len(seen[0].Tools) != 1 || seen[0].OutputLimit != 1234 || !seen[0].Recovery || seen[0].ToolChoice != llm.ToolChoiceAuto {
		t.Fatal("wrong agent parameters")
	}
	if len(seen[1].Tools) != 0 || seen[1].OutputLimit != 0 || seen[1].Recovery || seen[1].ToolChoice != llm.ToolChoiceNone {
		t.Fatal("wrong summary parameters")
	}
}
