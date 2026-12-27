package llm

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestOpenAIReasoningEffort(t *testing.T) {
	efforts := []string{"high", "", "none", "minimal", "low", "medium", "xhigh", "max", "default"}
	fake := &fakeOpenAI{}
	for range efforts {
		fake.streams = append(fake.streams, openAITurn())
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": {Context: 65536, Output: 8192}})
	req := ChatRequest{Model: Model{Name: "local"}, Messages: []ChatMessage{{Role: RoleUser, Content: "hello"}}}
	for i, effort := range efforts {
		ctx, err := WithReasoningEffort(context.Background(), effort)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Chat(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
		body := fake.bodies[i]
		if effort == "" || effort == "default" {
			if _, ok := body["reasoning_effort"]; ok {
				t.Errorf("unexpected override for %q", effort)
			}
		} else if body["reasoning_effort"] != effort || body["thinking_token_budget"] != nil || body["enable_thinking"] != nil {
			t.Errorf("wrong effort settings for %q: %v", effort, body)
		}
	}
	if _, err := WithReasoningEffort(context.Background(), "invalid"); err == nil {
		t.Fatal("accepted an invalid effort")
	}
}
