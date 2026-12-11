package host

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/gateway"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

// window is the model the user runs at home: a 65k window served by llama.cpp.
var window = llm.Limits{Context: 65_536, Output: 8_000}

type turnModel struct {
	mu      sync.Mutex
	tools   []llm.ToolSpec
	systems []string
}

func (m *turnModel) Limits(string) (llm.Limits, error) { return window, nil }

func (m *turnModel) Chat(_ context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	system := req.Messages[0].Content
	if system == memory.Instructions {
		return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: `{"operations":[]}`}, FinishReason: "stop"}, nil
	}
	if strings.Contains(system, "You are Ollupi") {
		m.tools, m.systems = req.Tools, append(m.systems, system)
	}
	return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: "done"}, FinishReason: "stop"}, nil
}

// firstTurn runs one turn of a main agent and gives back the tools and the
// system prompt of the call it made.
func firstTurn(t *testing.T) ([]llm.ToolSpec, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m := &turnModel{}
	h, err := New(ctx, Config{
		Home: t.TempDir(), Name: "Ollupi",
		Dial:      func(account.ModelProvider, account.ProviderModel) (llm.Client, error) { return m, nil },
		Tools:     []kit.Provider{},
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
		called := m.systems != nil
		m.mu.Unlock()
		if called {
			break
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.systems) == 0 {
		t.Fatal("the model was never called")
	}
	return m.tools, m.systems[0]
}

// A tool list that does not fit the window costs what a turn needs and the names
// of the rest: a 26-tool main agent on a 65k window left half its window to the
// tools it might never call, which is what progressive disclosure is for.
func TestAMainAgentsToolsStayWithinTheWindow(t *testing.T) {
	tools, system := firstTurn(t)
	role, _ := agent.RoleOf(agent.FullMain)
	for _, name := range role.Core {
		if !slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == name }) {
			t.Errorf("a core tool was not sent: %s", name)
		}
	}
	if !slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == agent.LoadToolsTool }) {
		t.Error("the loader was not sent, so a deferred tool could never come back")
	}
	raw, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if cost, cap := llm.EstimateTokens(string(raw)), window.Input()*10/100; cost > cap {
		t.Errorf("the tools cost %d tokens, more than the %d a tenth of the window allows", cost, cap)
	}
	for _, name := range []string{"create_scheduled_job", "explore-sub-agent", "find_conversations", "memory_search", "web_fetch"} {
		if slices.ContainsFunc(tools, func(s llm.ToolSpec) bool { return s.Name == name }) {
			t.Errorf("%s was sent though it is not core", name)
		}
		if !strings.Contains(system, name) {
			t.Errorf("the system prompt does not name the deferred %s", name)
		}
	}
	if !strings.Contains(system, "# DEFERRED TOOLS") {
		t.Error("the system prompt has no list of the deferred tools")
	}
}
