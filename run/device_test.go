package run

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

// browser is a set with a device's tools: one it describes, one it runs
// as it is.
type browser struct{}

func (browser) Specs() []tool.Spec {
	return []tool.Spec{
		{Name: "browser_click", Provider: "browser", Schema: schema, Annotations: tool.Annotations{DestructiveHint: new(true)}, Content: true, Client: true, Serial: true},
		{Name: "browser_tabs", Provider: "browser", Schema: schema, Annotations: tool.Annotations{ReadOnlyHint: true}, Client: true, Serial: true},
		{Name: "browser_upload", Provider: "browser", Schema: schema, Annotations: tool.Annotations{ReadOnlyHint: true}, Client: true, Serial: true, Files: []string{"files"}},
	}
}
func (browser) Unavailable() []string { return nil }
func (browser) Content(context.Context, tool.Call) (policy.Content, error) {
	panic("a device describes its calls")
}
func (browser) Prepare(context.Context, tool.Call) (tool.Plan, error) { return tool.Plan{}, nil }
func (browser) Invoke(context.Context, tool.Call) tool.Result {
	panic("a device runs its calls")
}

// devices are the connected ones, the last connected last.
type devices []string

func (d *devices) Pick(_, _ string, prefer ...string) (string, string, bool) {
	for _, p := range prefer {
		if slices.Contains(*d, p) {
			return p, "Mac " + p, true
		}
	}
	if len(*d) == 0 {
		return "", "", false
	}
	last := (*d)[len(*d)-1]
	return last, "Mac " + last, true
}

func setupBrowser(t *testing.T, connected *devices) *fixture {
	f := setup(t, nil)
	tools := func(context.Context, string) (tool.Set, error) { return browser{}, nil }
	f.r = New(f.st, models{f.m}, tools, noFiles{}, Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}, Devices: connected})
	return f
}

// calls answers each tool result with the next call, then with done.
func calls(f *fixture, next ...llm.ToolCall) {
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		n := 0
		for _, m := range req.Messages {
			if m.Role == llm.RoleTool {
				n++
			}
		}
		if n < len(next) {
			return reply("", next[n])
		}
		return answer("done")
	}
}

func (f *fixture) append(thread string, entries ...conversation.Entry) {
	f.t.Helper()
	f.update(func(tx store.Tx) error {
		_, err := tx.Append(thread, entries...)
		return err
	})
}

func TestADescribedCallIsJudgedByTheDevicesDescriptionThenRunsThere(t *testing.T) {
	connected := &devices{"d1"}
	f := setupBrowser(t, connected)
	calls(f, llm.ToolCall{ID: "c1", Name: "browser_click", Arguments: `{"ref":"e3"}`})
	f.ask("th", "press the button")
	f.run("th")
	v := f.view("th")
	call := v.Items[1]
	if v.Status() != conversation.ThreadWaitingOnClient || call.Client == nil || call.Client.Stage != conversation.ClientDescribe || call.Client.Device != "d1" {
		t.Fatalf("status %s, the call %+v", v.Status(), call.Client)
	}
	// Run again, as after a restart: the wait is the device's, not cut off.
	f.run("th")
	if v := f.view("th"); !v.Items[1].WaitsForClient() {
		t.Fatalf("the wait was cut off: %s", kinds(v))
	}

	f.append("th", conversation.Entry{Turn: "t1", Item: call.ID, Body: conversation.ClientDescribed{Text: "Click Buy on shop.example", Match: "shop.example"}})
	f.run("th")
	v = f.view("th")
	call = v.Items[1]
	if v.Status() != conversation.ThreadWaitingOnApproval || call.Approval.Content != "Click Buy on shop.example" {
		t.Fatalf("status %s, the approval %+v", v.Status(), call.Approval)
	}

	f.append("th", conversation.Entry{Turn: "t1", Item: call.ID, Body: conversation.Decided{Decision: conversation.Accept, By: "u"}})
	f.run("th")
	v = f.view("th")
	call = v.Items[1]
	if !call.WaitsForClient() || call.Client.Stage != conversation.ClientCall || call.Client.Match != "shop.example" || call.Client.Described == nil {
		t.Fatalf("the call stage %+v", call.Client)
	}

	f.append("th", conversation.Entry{Turn: "t1", Item: call.ID, Body: conversation.ToolResult{Output: json.RawMessage(`"bought"`)}})
	f.run("th")
	if v := f.view("th"); v.Status() != conversation.ThreadIdle || v.Items[1].Status != conversation.Done {
		t.Fatalf("after the result: %s %s", v.Status(), kinds(v))
	}
}

func TestACallOfADeviceToolFailsAtOnceWhenNoDeviceIsConnected(t *testing.T) {
	f := setupBrowser(t, &devices{})
	calls(f, llm.ToolCall{ID: "c1", Name: "browser_click", Arguments: `{}`})
	f.ask("th", "press the button")
	f.run("th")
	v := f.view("th")
	if v.Status() != conversation.ThreadIdle || !strings.Contains(v.Items[1].Error, "none that runs it is connected") {
		t.Fatalf("status %s, the call %q", v.Status(), v.Items[1].Error)
	}
}

func TestADevicesCallsStayOnTheDeviceUntilItLeaves(t *testing.T) {
	connected := &devices{"d1"}
	f := setupBrowser(t, connected)
	calls(f, llm.ToolCall{ID: "c1", Name: "browser_tabs", Arguments: `{}`}, llm.ToolCall{ID: "c2", Name: "browser_tabs", Arguments: `{}`},
		llm.ToolCall{ID: "c3", Name: "browser_upload", Arguments: `{"files":["a.png","/tmp/b.png"]}`})
	f.ask("th", "look at the tabs")
	f.run("th")
	first := f.view("th").Items[1]
	if first.Client == nil || first.Client.Stage != conversation.ClientCall || first.Client.Device != "d1" {
		t.Fatalf("the first call %+v", first.Client)
	}
	f.append("th", conversation.Entry{Turn: "t1", Item: first.ID, Body: conversation.ToolResult{Output: json.RawMessage(`"1 tab"`)}})

	// A second device connects: the thread's calls stay where its tabs are.
	*connected = append(*connected, "d2")
	f.run("th")
	second := f.view("th").Items[2]
	if second.Client.Device != "d1" || second.Client.Moved != "" {
		t.Fatalf("the second call went to %+v", second.Client)
	}
	f.append("th", conversation.Entry{Turn: "t1", Item: second.ID, Body: conversation.ToolResult{Output: json.RawMessage(`"1 tab"`)}})

	// The first leaves: the next call goes to the other, which says so.
	*connected = devices{"d2"}
	f.run("th")
	third := f.view("th").Items[3]
	if third.Client.Device != "d2" || third.Client.Moved != "Mac d1" {
		t.Fatalf("the third call went to %+v", third.Client)
	}
	if want := []string{"a.png", "/tmp/b.png"}; !slices.Equal(third.Client.Files, want) {
		t.Fatalf("the files %v, want %v", third.Client.Files, want)
	}
}

func TestSteeringAfterDescriptionSuppressesStaleApproval(t *testing.T) {
	f := setupBrowser(t, &devices{"d1"})
	calls(f, llm.ToolCall{ID: "c1", Name: "browser_click", Arguments: `{"ref":"e3"}`})
	f.ask("th", "press the button")
	f.run("th")
	call := f.view("th").Items[1]
	f.append("th", conversation.Entry{Turn: "t1", Item: call.ID, Body: conversation.ClientDescribed{Text: "Click Buy", Match: "shop.example"}})
	f.append("th", conversation.Entry{Turn: "t1", Item: "steer", Body: conversation.UserMessage{Text: "cancel the click, just summarize"}})
	f.run("th")
	v := f.view("th")
	it, _ := v.ItemOf(call.ID)
	if it.Approval != nil || it.Status != conversation.Declined || v.Turns[0].Ended == nil {
		t.Fatalf("stale action blocked steering: %+v, %s", it, kinds(v))
	}
}
