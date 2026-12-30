package host

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/auth"
	"github.com/ollupi/ollupi/gateway"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/tool/kit"
)

// window is the model the user runs at home: a 65k window served by llama.cpp.
var window = llm.Limits{Context: 65_536, Output: 8_000}

type turnModel struct {
	mu       sync.Mutex
	requests []llm.ChatRequest
}

func (m *turnModel) Limits(string) (llm.Limits, error) { return window, nil }

func (m *turnModel) Chat(_ context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	system := req.Messages[0].Content
	if system == memory.Instructions || system == memory.ReviewInstructions {
		return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: `{"operations":[]}`}, FinishReason: "stop"}, nil
	}
	if strings.Contains(system, "You are Ollupi") {
		m.requests = append(m.requests, req)
		var call llm.ToolCall
		switch len(m.requests) {
		case 1:
			call = llm.ToolCall{ID: "load", Name: agent.LoadToolsTool, Arguments: `{"names":["weather","find_conversations","read_conversation_trace"]}`}
		case 2:
			call = llm.ToolCall{ID: "forecast", Name: "weather", Arguments: "{}"}
		}
		if call.ID != "" {
			return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}, FinishReason: "tool_calls"}, nil
		}
	}
	return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: "done"}, FinishReason: "stop"}, nil
}

// firstTurn loads a deferred tool and calls it through the running host.
func firstTurn(t *testing.T) []llm.ChatRequest {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m := &turnModel{}
	h, err := New(ctx, Config{
		Home: t.TempDir(), Name: "Ollupi",
		Dial:      func(account.ModelProvider, account.ProviderModel) (llm.Client, error) { return m, nil },
		Tools:     []kit.Provider{weather{}},
		Sandboxes: thisMachine(t), Sandbox: "local",
		Gateway: &gateway.Options{Authenticate: func(context.Context, string) (auth.Identity, error) { return auth.Identity{User: "u"}, nil }},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	catalog := account.ModelProvider{ID: "main", API: account.OpenAI, APIKey: "sk-main",
		Models: []account.ProviderModel{{Name: "m", Limits: window}}}
	if err := h.App.SetCatalog(ctx, []account.ModelProvider{catalog}); err != nil {
		t.Fatal(err)
	}
	go func() { _ = h.Run(ctx) }()
	if err := h.App.EnsureUser(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	th, err := h.App.StartThread(ctx, "u", "", "", "tools")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.App.Send(ctx, "u", th.ID, app.Input{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		m.mu.Lock()
		called := len(m.requests) >= 3
		m.mu.Unlock()
		if called {
			break
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requests) != 3 {
		t.Fatalf("expected a load, a call and an answer, got %d requests", len(m.requests))
	}
	return slices.Clone(m.requests)
}

// A tool list that does not fit the window costs what a turn needs and the names
// of the rest: a 26-tool main agent on a 65k window left half its window to the
// tools it might never call, which is what progressive disclosure is for.
func TestAMainAgentsToolsStayWithinTheWindow(t *testing.T) {
	requests := firstTurn(t)
	tools, system := requests[0].Tools, requests[0].Messages[0].Content
	weatherTool := func(s llm.ToolSpec) bool { return s.Name == "weather" }
	if slices.ContainsFunc(tools, weatherTool) || !strings.Contains(system, "- weather") {
		t.Error("weather should start in the deferred list only")
	}
	if !slices.ContainsFunc(requests[1].Tools, weatherTool) || strings.Contains(requests[1].Messages[0].Content, "- weather") {
		t.Error("the loaded weather tool should appear in the callable list only")
	}
	messages := requests[2].Messages
	if result := messages[len(messages)-1]; result.ToolCallID != "forecast" || result.Content != "rain" {
		t.Errorf("the loaded tool returned %+v", result)
	}
	role, _ := agent.RoleOf(agent.FullMain)
	for _, name := range role.Core {
		if !slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == name }) {
			t.Errorf("a core tool was not sent: %s", name)
		}
	}
	if !slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == agent.LoadToolsTool }) {
		t.Error("the loader was not sent, so a deferred tool could never come back")
	}
	for _, name := range []string{agent.FindConversationsTool, agent.ReadTraceTool} {
		if !slices.ContainsFunc(requests[1].Tools, func(t llm.ToolSpec) bool { return t.Name == name }) {
			t.Fatalf("load_tools did not expose %s", name)
		}
	}
	raw, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if cost, cap := llm.EstimateTokens(string(raw)), window.Input()*10/100; cost > cap {
		t.Errorf("the tools cost %d tokens, more than the %d a tenth of the window allows", cost, cap)
	}
	for _, name := range []string{"create_scheduled_job", "general-sub-agent", agent.FindConversationsTool, agent.ReadTraceTool, "memory_search", "web_fetch"} {
		if slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == name }) {
			t.Errorf("%s was sent though it is not core", name)
		}
		_, directory, ok := strings.Cut(system, "# DEFERRED TOOLS\n")
		if !ok || !strings.Contains(directory, name) {
			t.Errorf("the system prompt does not name the deferred %s", name)
		}
	}
	if !strings.Contains(system, "# DEFERRED TOOLS") {
		t.Error("the system prompt has no list of the deferred tools")
	}
}
