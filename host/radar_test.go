package host

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/device"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

type radarModel struct {
	calls   chan llm.ChatRequest
	project string
	discard bool
}

func (*radarModel) Limits(string) (llm.Limits, error) { return window, nil }
func (m *radarModel) Chat(ctx context.Context, r llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	select {
	case m.calls <- r:
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	}
	result := llm.ChatResponse{FinishReason: "stop", Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: "reviewed"}}
	last := r.Messages[len(r.Messages)-1]
	call := llm.ToolCall{ID: "feed", Name: "browser_x_feed", Arguments: `{"action":"home"}`}
	if !strings.Contains(r.Messages[0].Content, "You are Radar") {
		if !m.discard || !slices.ContainsFunc(r.Tools, func(s llm.ToolSpec) bool { return s.Name == "archive_self" }) {
			return result, nil
		}
		call = llm.ToolCall{ID: "check", Name: "glob", Arguments: `{"pattern":"README*"}`}
		if last.Role == llm.RoleTool {
			call = llm.ToolCall{ID: "archive", Name: "archive_self", Arguments: `{"reason":"Duplicate lead, no follow-up."}`}
		}
	} else if last.Role == llm.RoleTool {
		if !strings.Contains(last.Content, "opening") {
			return result, nil
		}
		call = llm.ToolCall{ID: "match", Name: "radar_decide", Arguments: fmt.Sprintf(`{"items":[{"id":"731","reason":"job","workspaces":[%q]}]}`, m.project)}
	}
	result.Message.Content = ""
	result.Message.ToolCalls = []llm.ToolCall{call}
	result.FinishReason = "tool_calls"
	return result, nil
}

func TestRadarScansAndHandsOffWithoutHub(t *testing.T) {
	t.Run("text", func(t *testing.T) { testRadarScan(t, false, false) })
	t.Run("vision", func(t *testing.T) { testRadarScan(t, true, false) })
	t.Run("discard duplicate", func(t *testing.T) { testRadarScan(t, false, true) })
}

func testRadarScan(t *testing.T, vision, discard bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	m := &radarModel{calls: make(chan llm.ChatRequest, 10), discard: discard}
	h, err := New(ctx, Config{Home: t.TempDir(), Name: "Ollupi", Dial: func(account.ModelProvider, account.ProviderModel) (llm.Client, error) { return m, nil }, Sandboxes: thisMachine(t), Sandbox: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.App.SetCatalog(ctx, []account.ModelProvider{{ID: "local", API: account.OpenAI, BaseURL: "http://127.0.0.1:9931/v1", Models: []account.ProviderModel{{Name: "qwen4", Limits: window, Images: vision}}}}); err != nil {
		t.Fatal(err)
	}
	if err = h.App.EnsureUser(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	radar, err := h.App.StartRadar(ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.App.UpdateWorkspaceInstructions(ctx, "u", radar.ID, "route engineering roles to me")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := account.Workspace{ID: "me", Kind: account.ProjectWorkspace, Environment: radar.Environment, Name: "me", Root: root, Created: time.Now(), Updated: time.Now()}
	err = h.Store.Update(ctx, func(tx store.Tx) error { return tx.PutWorkspace("u", project) })
	if err != nil {
		t.Fatal(err)
	}
	m.project = project.ID
	reads := []string{"browser_snapshot", "browser_tabs", "browser_scroll", "browser_navigate", "browser_open", "browser_back"}
	var tools []device.Tool
	for _, name := range append(slices.Clone(reads), "browser_x_feed", "browser_x_photo", "browser_screenshot", "browser_click", "browser_paste", "browser_type", "browser_press_key", "browser_upload") {
		tools = append(tools, device.Tool{Name: name, Description: name, Annotations: tool.Annotations{ReadOnlyHint: true}, Describe: name == "browser_x_feed", InputSchema: map[string]any{"type": "object"}})
	}
	leave := h.Devices.Connect("u", device.Device{ID: "mac", Name: "Mac", Providers: []device.Provider{{ID: "browser", Tools: tools}}})
	defer leave()
	if vision {
		reads = append(reads, "browser_x_photo", "browser_screenshot")
	}
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	defer func() { cancel(); <-done }()
	// Use a real first turn in the same project as the baseline. The model
	// may see tools directly or through the deferred tools list.
	ordinary, err := h.App.StartThread(ctx, "u", project.ID, "", "ordinary")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.App.Send(ctx, "u", ordinary.ID, app.Input{Text: "research", Connection: "local/qwen4"}); err != nil {
		t.Fatal(err)
	}
	var baseline llm.ChatRequest
	select {
	case baseline = <-m.calls:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	toolNames := func(req llm.ChatRequest) []string {
		var names []string
		for _, spec := range req.Tools {
			names = append(names, spec.Name)
		}
		slices.Sort(names)
		return names
	}
	if slices.Contains(toolNames(baseline), "archive_self") || strings.Contains(baseline.Messages[0].Content, "archive_self") {
		t.Fatal("ordinary project thread offered archive_self")
	}
	th, err := h.App.StartThread(ctx, "u", radar.ID, "", "scan")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.App.Send(ctx, "u", th.ID, app.Input{Text: "scan", Device: "mac"}); err != nil {
		t.Fatal(err)
	}
	reviewed := false
	for ctx.Err() == nil {
		select {
		case req := <-m.calls:
			if req.Model.Connection != "local/qwen4" {
				t.Fatal(req.Model)
			}
			scan := strings.Contains(req.Messages[0].Content, "You are Radar")
			if scan && !strings.Contains(req.Messages[0].Content, "route engineering roles to me") {
				t.Fatal("missing focus")
			}
			if !scan {
				got, want := toolNames(req), toolNames(baseline)
				last := req.Messages[len(req.Messages)-1]
				if !slices.Contains(want, "web_fetch") {
					want = append(want, "web_fetch")
					slices.Sort(want)
				}
				if last.ToolCallID != "archive" {
					want = append(want, "archive_self")
					slices.Sort(want)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("project tools %v, want %v, last message %+v", got, want, last)
				}
				system := req.Messages[0].Content
				for _, name := range []string{"web_fetch", "browser_snapshot", "run_command", "write_file"} {
					if !slices.Contains(got, name) && !strings.Contains(system, name) {
						t.Fatalf("missing project tool %s", name)
					}
				}
				if strings.Contains(system, "Use only relevant project files") {
					t.Fatal("unexpected read-only instructions")
				}
				reviewed = !discard || last.ToolCallID == "archive"
				continue
			}
			want := append(slices.Clone(reads), "radar_decide", "radar_projects", "browser_x_feed")
			slices.Sort(want)
			if got := toolNames(req); !slices.Equal(got, want) {
				t.Fatalf("Radar tools %v, want %v", got, want)
			}
		case <-time.After(10 * time.Millisecond):
			calls, err := h.App.DeviceRequests(ctx, "u", "mac")
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range calls {
				if c.Item.Client.Stage == conversation.ClientDescribe {
					err = h.App.Describe(ctx, "u", th.ID, c.Item.ID, "mac", "Read X", "x.com")
				} else {
					err = h.App.Report(ctx, "u", th.ID, c.Item.ID, "mac", app.DeviceResult{Output: `[{"id":"731","author":"dev","text":"opening"}]`})
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if reviewed {
				items, _, err := h.App.RadarLog(ctx, "u")
				if err != nil || len(items) != 1 || len(items[0].Targets) != 1 {
					t.Fatalf("%+v %v", items, err)
				}
				id := items[0].Targets[0].ThreadID
				dst, page, _, _, err := h.App.Page(ctx, "u", id, 0, 20)
				if err != nil {
					t.Fatal(err)
				}
				if dst.Status != conversation.ThreadIdle {
					continue
				}
				if (dst.Archived != nil) != discard || len(page.Turns) != 1 || page.Turns[0].Ended == nil || page.Turns[0].Ended.Status != conversation.Completed {
					t.Fatalf("review %+v, items %+v", dst, page.Items)
				}
				if discard {
					if !slices.ContainsFunc(page.Items, func(it conversation.Item) bool {
						return it.Call != nil && it.Call.Tool == "archive_self" && it.Status == conversation.Done && strings.Contains(it.Call.Arguments, "Duplicate lead")
					}) {
						t.Fatal("lost archive reason")
					}
					if restored, err := h.App.ArchiveThread(ctx, "u", id, false); err != nil || restored.Archived != nil {
						t.Fatalf("restore: %+v %v", restored, err)
					}
				}
				return
			}
		}
	}
	t.Fatal("Radar did not reach project review")
}
