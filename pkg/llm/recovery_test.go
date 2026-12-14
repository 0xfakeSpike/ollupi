package llm

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamOutputLimits(t *testing.T) {
	limits := map[string]Limits{"m": {Context: 16000, Output: 2000}}
	req := ChatRequest{Model: Model{Name: "m"}, Messages: []ChatMessage{{Role: RoleUser, Content: "go"}}, OutputLimit: 512}
	check := func(t *testing.T, c Client) {
		t.Helper()
		resp, err := c.Chat(context.Background(), req, nil)
		if err != nil || !resp.OutputLimited() || resp.RequestedOutput != 512 || resp.Usage.CompletionTokens != 20 || len(resp.Message.ToolCalls) != 1 || len(resp.Message.Native) != 0 {
			t.Fatalf("limited response %+v, %v", resp, err)
		}
	}
	t.Run("OpenAI", func(t *testing.T) {
		fake := &fakeOpenAI{streams: [][]string{{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]},"finish_reason":"length"}]}`,
			`{"choices":[],"usage":{"completion_tokens":20}}`, `[DONE]`,
		}}}
		srv := httptest.NewServer(fake)
		defer srv.Close()
		check(t, NewOpenAI(srv.URL, "key", 1, limits))
		if fake.bodies[0]["max_tokens"] != float64(512) {
			t.Fatal("ignored recovery cap")
		}
	})
	t.Run("Anthropic", func(t *testing.T) {
		stream := func(stop string) []string {
			events := anthropicTurn("sig", "call")
			events[6] = `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{"}}`
			events[8] = strings.Replace(events[8], "tool_use", stop, 1)
			return events
		}
		fake := &fakeAnthropic{streams: [][]string{stream("max_tokens"), stream("model_context_window_exceeded")}}
		srv := httptest.NewServer(fake)
		defer srv.Close()
		c := NewAnthropic(srv.URL, "key", 1, limits)
		check(t, c)
		if fake.bodies[0]["max_tokens"] != float64(512) {
			t.Fatal("ignored recovery cap")
		}
		resp, err := c.Chat(t.Context(), req, nil)
		if err == nil || resp.OutputLimited() || resp.Usage.CompletionTokens != 20 {
			t.Fatalf("context error: %+v %v", resp, err)
		}
	})
	t.Run("Gemini", func(t *testing.T) {
		fake := &fakeGemini{streams: [][]string{{
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup"}}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"candidatesTokenCount":18,"thoughtsTokenCount":2}}`,
		}}}
		srv := httptest.NewServer(fake)
		defer srv.Close()
		c, err := NewGemini(srv.URL, "key", 1, limits)
		if err != nil {
			t.Fatal(err)
		}
		check(t, c)
		if !strings.Contains(fake.bodies[0], `"maxOutputTokens":512`) {
			t.Fatal("ignored recovery cap")
		}
	})
}
