package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type fakeOpenAI struct {
	mu      sync.Mutex
	streams [][]string
	bodies  []map[string]any
}

func (f *fakeOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	chunks := f.streams[0]
	f.streams = f.streams[1:]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
	}
}

func openAITurn() []string {
	return []string{
		`{"id":"x","object":"chat.completion.chunk","created":1,"model":"local","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":null}]}`,
		`{"id":"x","object":"chat.completion.chunk","created":1,"model":"local","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}
}

// ask records the max_tokens a request carries for one pair of limits and input.
func ask(t *testing.T, limits Limits, input int) any {
	t.Helper()
	fake := &fakeOpenAI{streams: [][]string{openAITurn()}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": limits})
	messages := []ChatMessage{{Role: RoleUser, Content: "hello"}}
	if _, err := c.Chat(context.Background(), ChatRequest{Model: Model{Name: "local"}, Messages: messages, InputTokens: input}, nil); err != nil {
		t.Fatal(err)
	}
	return fake.bodies[0]["max_tokens"]
}

func TestOpenAISendsTheAnswerBudget(t *testing.T) {
	limits := Limits{Context: 65536, Output: 8192}
	cases := []struct {
		name  string
		input int
	}{
		{"plenty of room", 1024},
		{"a long prompt", 46_500},
		{"the input nearly fills the window", 65_000},
	}
	for _, c := range cases {
		got, ok := ask(t, limits, c.input).(float64)
		if !ok {
			t.Fatalf("%s: max_tokens is missing from the request", c.name)
		}
		if want := limits.Answer(c.input); got != float64(want) {
			t.Errorf("%s: max_tokens %v, want Answer(%d) = %d", c.name, got, c.input, want)
		}
	}
	// With the input at the window's edge the budget is the reserve, and here that
	// is the output cap itself.
	if got := ask(t, limits, 65_000).(float64); got != 8192 || got != float64(limits.reserve()) {
		t.Errorf("max_tokens %v beside a full window, want the reserve %d", got, limits.reserve())
	}
}

func TestOpenAIShrinksTheBudgetWithTheInput(t *testing.T) {
	// A reserve below the output cap is what makes the budget follow the input:
	// the same model answers shorter as the prompt grows, instead of always asking
	// for the cap.
	limits := Limits{Context: 200_000, Output: 128_000}
	for input, want := range map[int]int{0: 128_000, 100_000: 100_000, 150_000: 50_000, 199_000: 50_000} {
		if got := limits.Answer(input); got != want {
			t.Fatalf("Answer(%d) = %d, want %d — the case no longer tests a shrinking budget", input, got, want)
		}
		if got := ask(t, limits, input).(float64); got != float64(want) {
			t.Errorf("max_tokens %v at input %d, want %d", got, input, want)
		}
	}
	if got := ask(t, limits, 199_000).(float64); got != float64(limits.reserve()) {
		t.Errorf("max_tokens %v beside a full window, want the reserve %d", got, limits.reserve())
	}
}

func TestOpenAINeverAsksForNothing(t *testing.T) {
	// Context under four tokens reserves nothing, so Answer() returns zero once the
	// input reaches the window; the request still has to ask for one token.
	limits := Limits{Context: 3, Output: 1}
	if got := limits.Answer(10); got != 0 {
		t.Fatalf("Answer(10) = %d, want the zero this test guards against", got)
	}
	if got, ok := ask(t, limits, 10).(float64); !ok || got != 1 {
		t.Errorf("max_tokens %v, want 1", got)
	}
}

func TestAReplayedCallSendsArgumentsTheServerCanParse(t *testing.T) {
	fake := &fakeOpenAI{streams: [][]string{openAITurn()}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": {Context: 200_000, Output: 8_000}})
	// A command cut off by the output limit ends mid-string: the call stays in
	// the history, and a server that parses tool calls reads it again with every
	// request.
	broken := `{"command":"for n in ThreadRow; do awk -v re="^public`
	history := []ChatMessage{
		{Role: RoleUser, Content: "check the types"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call_1", Name: "run_command", Arguments: broken}}},
		{Role: RoleTool, ToolCallID: "call_1", Content: "arguments are not a valid JSON object"},
	}
	if _, err := c.Chat(context.Background(), ChatRequest{Model: Model{Name: "local"}, Messages: history, ToolChoice: ToolChoiceAuto}, nil); err != nil {
		t.Fatal(err)
	}
	call := fake.bodies[0]["messages"].([]any)[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)
	if got := call["function"].(map[string]any)["arguments"]; got != "{}" {
		t.Errorf("the replayed arguments %v, want {}", got)
	}
	if call["id"] != "call_1" {
		t.Errorf("the replayed call %v keeps its id", call["id"])
	}
}

func TestAReplyKeepsArgumentsThatAreAlreadyJSON(t *testing.T) {
	if got := replayArguments(`{"path":"a.txt"}`); got != `{"path":"a.txt"}` {
		t.Errorf("valid arguments were rewritten: %s", got)
	}
}

func TestOpenAIHeartbeatsAroundData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range openAITurn() {
			fmt.Fprint(w, ":\n\n: keep-alive\r\n\r\n")
			w.(http.Flusher).Flush()
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
	}))
	defer srv.Close()
	c := NewOpenAI(srv.URL, "", 1, map[string]Limits{"local": {Context: 65536, Output: 16384}})
	resp, err := c.Chat(context.Background(), ChatRequest{Model: Model{Name: "local"}, Messages: []ChatMessage{{Role: RoleUser, Content: "hello"}}}, nil)
	if err != nil || resp.Message.Content != "done" {
		t.Fatalf("heartbeat interrupted response: %q, %v", resp.Message.Content, err)
	}
}

func TestInlineSplashToolsOnWire(t *testing.T) {
	fake := &fakeOpenAI{streams: [][]string{openAITurn()}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[{"id":"local","owned_by":"splash","later_tools":"in_place"},{"id":"old","owned_by":"splash"},{"id":"other","owned_by":"other","later_tools":"in_place"}]}`)
			return
		}
		fake.ServeHTTP(w, r)
	}))
	defer srv.Close()
	limits := Limits{Context: 65536, Output: 4096}
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": limits, "old": limits, "other": limits})
	if InlineTools(c, "local") {
		t.Fatal("discovery not complete")
	}
	c.ResolveLimits(context.Background(), "local", limits)
	if !InlineTools(c, "local") || InlineTools(c, "old") || InlineTools(c, "other") {
		t.Fatal("capabilities")
	}
	tool := func(n string) ToolSpec {
		return ToolSpec{Name: n, Description: "ok", Parameters: map[string]any{"type": "object"}}
	}
	messages := []ChatMessage{{Role: RoleUser, Content: "hi"}, {Role: RoleSystem, Content: "instructions", Tools: []ToolSpec{tool("new_tool")}}}
	_, err := c.Chat(context.Background(), ChatRequest{Model: Model{Name: "local"}, Messages: messages, Tools: []ToolSpec{tool("load_tools")}, ToolChoice: ToolChoiceAuto}, nil)
	if err != nil {
		t.Fatal(err)
	}
	body := fake.bodies[0]
	toolName := func(m map[string]any) string {
		tools := m["tools"].([]any)
		if len(tools) != 1 {
			t.Fatal(m)
		}
		return tools[0].(map[string]any)["function"].(map[string]any)["name"].(string)
	}
	late := body["messages"].([]any)[1].(map[string]any)
	if toolName(body) != "load_tools" || toolName(late) != "new_tool" || late["role"] != "system" || late["content"] != "instructions" {
		t.Fatal(body)
	}
}
