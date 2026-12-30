package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestSplashCountsTheChatBodyWithoutConsumingTheReservation(t *testing.T) {
	bodies := make(chan map[string]any, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Error("missing credentials")
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"local","owned_by":"splash"},{"id":"other","owned_by":"elsewhere"}]}`)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		switch r.URL.Path {
		case "/v1/chat/completions/count_tokens":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"input_tokens":1234}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			for _, chunk := range openAITurn() {
				fmt.Fprintf(w, "data: %s\n\n", chunk)
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	limits := Limits{Context: 8192, Output: 2048}
	c := NewOpenAI(srv.URL+"/v1", "key", 1, map[string]Limits{"local": limits, "other": limits})
	if CounterFor(c, "local") != nil {
		t.Fatal("undiscovered connection")
	}
	ResolveLimits(t.Context(), c, "local", limits)
	if CounterFor(c, "other") != nil {
		t.Fatal("vendor extension offered on another model")
	}
	count := CounterFor(c, "local")
	if count == nil {
		t.Fatal("missing counter")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ctx, err := WithReasoningEffort(ctx, "high")
	if err != nil {
		t.Fatal(err)
	}
	ctx, release, err := SlotsFor(c, nil).TryReserve(ctx, nil)
	if err != nil || release == nil {
		t.Fatal(err)
	}
	defer release()
	req := ChatRequest{Model: Model{Name: "local"}, OutputLimit: 777, Messages: []ChatMessage{
		{Role: RoleSystem, Content: "rules"}, {Role: RoleUser, Content: "hello"},
		{Role: RoleAssistant, ReasoningContent: "thought", ToolCalls: []ToolCall{{ID: "call", Name: "read_file", Arguments: "{"}}},
		{Role: RoleTool, ToolCallID: "call", Content: "result"}}, Tools: []ToolSpec{{Name: "read_file", Parameters: map[string]any{"type": "object"}}}, ToolChoice: ToolChoiceAuto}
	n, err := count(ctx, req)
	if err != nil || n != 1234 {
		t.Fatal(n, err)
	}
	req.InputTokens = n
	if _, err := c.Chat(ctx, req, nil); err != nil {
		t.Fatal(err)
	}
	first, second := <-bodies, <-bodies
	if !reflect.DeepEqual(first, second) || first["reasoning_effort"] != "high" || first["max_tokens"] != float64(777) {
		t.Fatal(first, second)
	}
}

func TestCountDoesNotRetryOrAcceptInvalidUsage(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":0}`)
	}))
	defer srv.Close()
	c := NewOpenAI(srv.URL, "", 1, map[string]Limits{"m": {}})
	c.discovery.observe("m", "Splash")
	count := CounterFor(c, "m")
	for i := int32(1); i <= 2; i++ {
		n, err := count(t.Context(), ChatRequest{Model: Model{Name: "m"}})
		if n != 0 || err == nil || calls.Load() != i {
			t.Fatal(n, err, calls.Load())
		}
	}
}
