package prompt

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
)

func TestInlineToolsFollowWholeExchangeAndKeepPrefix(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 65536, Output: 4096})
	core := []string{"read_file"}
	visible := []Tool{{Name: "load_tools", Provider: agent.LoaderProvider}, {Name: "read_file"}, {Name: "browser_click", Provider: agent.BrowserProvider}, {Name: "z_last"}}
	user := conversation.Item{ID: "user", Turn: "A", Kind: conversation.ItemUserMessage, Text: "Look up an item."}
	call := func(id, response, name, output string) conversation.Item {
		return conversation.Item{ID: id, Turn: "A", Kind: conversation.ItemToolCall, Response: response, Status: conversation.Done, Call: &conversation.ToolCall{Call: id, Tool: name, Arguments: "{}"}, Result: &conversation.Result{Output: json.RawMessage(output)}}
	}
	load := call("1", "a", "load_tools", `{"loaded":["browser_click","not_authorized"]}`)
	read := call("2", "a", "read_file", `{"loaded":["z_last"]}`)
	next := call("3", "b", "load_tools", `{"loaded":["z_last"]}`)
	build := func(items ...conversation.Item) (Request, []llm.ToolSpec) {
		t.Helper()
		sent, _ := w.Offer(visible, core, items)
		in := Context{Items: items}
		if !w.Inline(&in, System{Tools: sent}, visible, core) {
			t.Fatal("expected inline definitions")
		}
		req, err := w.Next(in)
		if err != nil {
			t.Fatal(err)
		}
		return req, in.Tools
	}
	a, at := build(user)
	b, bt := build(user, load, read)
	c, ct := build(user, load, read, next)
	if a.System != b.System || b.System != c.System || !reflect.DeepEqual(at, bt) || !reflect.DeepEqual(bt, ct) || len(at) != 2 {
		t.Fatal("head changed")
	}
	if len(b.Messages) != 5 || !reflect.DeepEqual(a.Messages, b.Messages[:1]) || !reflect.DeepEqual(b.Messages, c.Messages[:len(b.Messages)]) {
		t.Fatalf("history changed: %+v", b.Messages)
	}
	if b.Messages[2].Role != llm.RoleTool || b.Messages[3].Role != llm.RoleTool {
		t.Fatal("split a parallel call")
	}
	m := b.Messages[4]
	if m.Role != llm.RoleSystem || len(m.Tools) != 1 || m.Tools[0].Name != "browser_click" || m.Content != agent.BrowserRules || strings.Contains(b.System, agent.BrowserRules) {
		t.Fatalf("wrong declaration: %+v", m)
	}
	m = c.Messages[len(c.Messages)-1]
	if len(m.Tools) != 1 || m.Tools[0].Name != "z_last" || m.Content != "" {
		t.Fatalf("duplicate or missing declarations: %+v", m)
	}
	load.Status = conversation.Errored
	failed, _ := build(user, load)
	for _, m := range failed.Messages {
		if len(m.Tools) != 0 {
			t.Fatal("failed load enabled a tool")
		}
	}
}

func TestInlineDelegationAndPlanHaveIndependentDeclarations(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 131072, Output: 1024})
	core := []string{agent.ReadFileTool}
	visible := []Tool{
		{Name: agent.ReadFileTool}, {Name: agent.LoadToolsTool},
		{Name: agent.PlanTool, Provider: agent.PlanProvider},
		{Name: string(agent.VerifySub), Provider: agent.SubagentsProvider},
		{Name: "another_tool"},
	}
	in := Context{Items: []conversation.Item{
		{ID: "ask", Turn: "t", Kind: conversation.ItemUserMessage, Text: "Use a subagent to review this"},
		{ID: "verify", Turn: "t", Kind: conversation.ItemToolCall, Status: conversation.Done, Response: "one", Call: &conversation.ToolCall{Tool: agent.LoadToolsTool}, Result: &conversation.Result{Output: json.RawMessage(`{"loaded":["verify-sub-agent"]}`)}},
		{ID: "plan", Turn: "t", Kind: conversation.ItemToolCall, Status: conversation.Done, Response: "two", Call: &conversation.ToolCall{Tool: agent.LoadToolsTool}, Result: &conversation.Result{Output: json.RawMessage(`{"loaded":["update_plan"]}`)}},
	}}
	sent, _ := w.Offer(visible, core, in.Items)
	if !w.Inline(&in, System{Tools: sent}, visible, core) {
		t.Fatal("expected inline definitions")
	}
	if len(in.declarations["ask"].Tools) != 0 {
		t.Fatal("plan automatically offered for a subagent request")
	}
	for id, name := range map[string]string{"verify": string(agent.VerifySub), "plan": agent.PlanTool} {
		if tools := in.declarations[id].Tools; len(tools) != 1 || tools[0].Name != name {
			t.Errorf("at %s got %+v", id, tools)
		}
	}
}

func TestHistoryAdviceRequiresBothAuthorizedTools(t *testing.T) {
	w := NewWindow("m", llm.Limits{Context: 65536, Output: 4096})
	role, _ := agent.RoleOf(agent.FullMain)
	find := Tool{Name: agent.FindConversationsTool, Provider: agent.ConversationsProvider}
	trace := Tool{Name: agent.ReadTraceTool, Provider: agent.ConversationsProvider}
	if strings.Contains(w.System(System{Role: role}, []Tool{find}), trace.Name) {
		t.Fatal("recommended unavailable trace tool")
	}
	if !strings.Contains(w.System(System{Role: role, Tools: []Tool{find, trace}}, nil), trace.Name) {
		t.Fatal("missing advice for available history tools")
	}
}
