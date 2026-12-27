package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRequestMetrics(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After-Ms", "1")
			http.Error(w, "PRIVATE", 503)
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"reasoning_content":"PRIVATE"},"finish_reason":"length"}],"usage":{"prompt_tokens":111,"completion_tokens":21,"completion_tokens_details":{"reasoning_tokens":21}}}

data: [DONE]

`)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"type":"insufficient_quota","message":"PRIVATE","code":"insufficient_quota"}}`)
		}
	}))
	defer server.Close()
	c := NewOpenAI(server.URL, "PRIVATE", 1, map[string]Limits{"m": {Context: 1_000_000, Output: 32768}})
	var events []RequestMetrics
	ctx := WithRequestMetrics(t.Context(), func(m RequestMetrics) { events = append(events, m) })
	req := ChatRequest{Model: Model{Name: "m"}, Messages: []ChatMessage{{Role: RoleUser, Content: "PRIVATE"}}, InputTokens: 110}
	if _, err := c.Chat(ctx, req, nil); err != nil {
		t.Fatal(err)
	}
	req.Recovery = true
	req.OutputLimit = 4096
	if _, err := c.Chat(ctx, req, nil); err == nil {
		t.Fatal("expected quota error")
	}
	b, _ := json.Marshal(events)
	if len(events) != 4 || strings.Contains(string(b), "PRIVATE") {
		t.Fatalf("invalid events: %s", b)
	}
	a, last := events[1], events[3]
	if a.ID != events[0].ID || a.ID == last.ID || !slices.Equal(a.Attempts, []int{503, 200}) || a.FirstChunkMS == nil || a.Outcome != "cut_reasoning" || a.MaxTokens != 32768 || a.Output != 21 || a.Reasoning != 21 || a.Input != 111 || a.Recovery {
		t.Fatalf("first: %+v", a)
	}
	if last.Outcome != "quota" || !last.Recovery || last.MaxTokens != 4096 || !slices.Equal(last.Attempts, []int{403}) {
		t.Fatalf("last: %+v", last)
	}
}
func TestRequestOutcome(t *testing.T) {
	for err, want := range map[error]string{context.Canceled: "cancelled", context.DeadlineExceeded: "deadline", errIdle: "idle"} {
		if got := requestOutcome(ChatResponse{}, fmt.Errorf("wrapped: %w", err)); got != want {
			t.Errorf("%s != %s", got, want)
		}
	}
}
