package host

import (
	"context"
	"fmt"
	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/device"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"slices"
	"strings"
	"testing"
	"time"
)

type radarModel struct {
	calls   chan llm.ChatRequest
	project string
}

func (*radarModel) Limits(string) (llm.Limits, error) { return window, nil }
func (m *radarModel) Chat(ctx context.Context, r llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	select {
	case m.calls <- r:
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	}
	result := llm.ChatResponse{FinishReason: "stop", Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: "reviewed"}}
	if !strings.Contains(r.Messages[0].Content, "You are Radar") {
		return result, nil
	}
	last := r.Messages[len(r.Messages)-1]
	call := llm.ToolCall{ID: "feed", Name: "browser_x_feed", Arguments: `{"action":"home"}`}
	if last.Role == llm.RoleTool {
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
	t.Run("text", func(t *testing.T) { testRadarScan(t, false) })
	t.Run("vision", func(t *testing.T) { testRadarScan(t, true) })
}

func testRadarScan(t *testing.T, vision bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	m := &radarModel{calls: make(chan llm.ChatRequest, 10)}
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
	project := account.Workspace{ID: "me", Kind: account.ProjectWorkspace, Environment: radar.Environment, Name: "me", Root: t.TempDir(), Created: time.Now(), Updated: time.Now()}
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
	th, err := h.App.StartThread(ctx, "u", radar.ID, "", "scan")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.App.Send(ctx, "u", th.ID, app.Input{Text: "scan", Device: "mac"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	defer func() { cancel(); <-done }()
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
			var offered []string
			for _, spec := range req.Tools {
				if slices.Contains(reads, spec.Name) && scan {
					offered = append(offered, spec.Name)
					continue
				}
				switch spec.Name {
				case "radar_decide", "radar_projects", "browser_x_feed":
					if !scan {
						t.Fatal(spec.Name)
					}
				case "read_file", "glob", "grep", "read_tool_output", "load_tools":
					if scan {
						t.Fatal(spec.Name)
					}
				default:
					t.Fatalf("unexpected tool %s", spec.Name)
				}
			}
			slices.Sort(reads)
			slices.Sort(offered)
			if scan && !slices.Equal(offered, reads) {
				t.Fatalf("Radar reading tools: %v", offered)
			}
			if !scan {
				reviewed = true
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
				return
			}
		}
	}
	t.Fatal("Radar did not reach project review")
}
