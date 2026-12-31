package host

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/products"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/loader"
	"github.com/ollupi/ollupi/tool/kit"
)

// Exercise the schemas as published by the host, including background and
// the nested constraints. No provider side effects are needed for validation.
func TestBuiltInToolContracts(t *testing.T) {
	ctx := t.Context()
	h, err := New(ctx, Config{Home: t.TempDir(), Name: "Ollupi", Sandboxes: thisMachine(t), Sandbox: "local", Hub: true})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	specs, err := h.App.Tools(ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]tool.Spec{}
	for _, s := range specs {
		byName[s.Name] = s
		if strings.TrimSpace(s.Description) == "" {
			t.Errorf("%s has no description", s.Name)
		}
		// Include nested conditions. Local validation accepts multi-character
		// values for a bare \S, but some model servers generate just one character.
		raw, err := json.Marshal(s.Schema)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"pattern":"\\S"`) {
			t.Errorf("%s: use minLength and reject whitespace at runtime", s.Name)
		}
		properties, _ := s.Schema["properties"].(map[string]any)
		for field, v := range properties {
			p := v.(map[string]any)
			description, _ := p["description"].(string)
			if p["enum"] == nil && strings.TrimSpace(description) == "" {
				t.Errorf("%s.%s needs a description or choices", s.Name, field)
			}
		}
	}
	for _, tc := range []struct {
		name           string
		valid, invalid []string
	}{
		{
			"load_tools",
			[]string{
				`{"names":["read_file"]}`,
				`{"query":"验收"}`,
			},
			[]string{
				`{}`,
				`{"query":""}`,
				`{"names":["read_file"],"query":"test"}`,
			},
		},
		{
			"edit_file",
			[]string{
				`{"path":"a","edits":[{"old_text":"x","new_text":""},{"old_text":"y","new_text":"z"}]}`,
				`{"path":"a","version":"v","edits":[{"start_line":1,"end_line":2,"new_text":"y"}]}`,
			},
			[]string{
				`{"path":"a","edits":[{"new_text":"y"}]}`,
				`{"path":"a","edits":[{"start_line":1,"new_text":"x"}]}`,
				`{"path":"a","version":"v","edits":[{"old_text":"x","start_line":1,"new_text":"y"}]}`,
				`{"path":"a","version":"v","edits":[{"start_line":1,"new_text":"y"},{"start_line":2,"new_text":"z"}]}`,
			},
		},
		{
			"run_command",
			[]string{
				`{"program":"python3","args":["-m","unittest"]}`,
				`{"program":"sh","interactive":true,"background":true}`,
				`{"program":"git","sandbox_permissions":"require_escalated","justification":"reason"}`,
			},
			[]string{
				`{"program":""}`,
				`{"program":"python3","args":"-V"}`,
				`{"program":"sh","interactive":true}`,
				`{"program":"sh","interactive":true,"background":false}`,
				`{"program":"sh","sandbox_permissions":"require_escalated"}`,
				`{"program":"sh","sandbox_permissions":"require_escalated","justification":""}`,
			},
		},
		{
			"command_session",
			[]string{
				`{"task":"t","action":"status"}`,
				`{"task":"t","action":"write","input":"x"}`,
			},
			[]string{
				`{"task":"t","action":"write"}`,
				`{"task":"t","action":"write","input":""}`,
			},
		},
		{
			"update_plan",
			[]string{
				`{"plan":[{"step":"check","status":"in_progress"}]}`,
				`{"plan":[{"owner":"verify","id":"a","step":"check","status":"pending"}]}`,
			},
			[]string{
				`{"plan":[{"owner":"verify","step":"check","status":"pending"}]}`,
				`{"plan":[{"owner":"verify","id":"a","step":"check","status":"in_progress"}]}`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema, err := kit.ResolveSchema(byName[tc.name].Schema)
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range slices.Concat(tc.valid, tc.invalid) {
				var args map[string]any
				if err := json.Unmarshal([]byte(raw), &args); err != nil {
					t.Fatal(err)
				}
				if err := schema.Validate(args); (err == nil) != slices.Contains(tc.valid, raw) {
					t.Errorf("unexpected validation for %s: %v", raw, err)
				}
			}
		})
	}
	// Use each role's actual catalog so another tool mentioning a keyword
	// cannot silently outrank the one that implements the action.
	for _, r := range []agent.Name{agent.FullMain, products.HubMain} {
		role, _ := products.RoleOf(r)
		c := tool.Call{Tool: agent.LoadToolsTool, Caller: tool.Caller{DeferredInfo: map[string]string{}}}
		for _, s := range specs {
			if !policy.Kept(role.Own, policy.Tool{Name: s.Name, Provider: s.Provider, Content: s.Content}) {
				continue
			}
			if slices.Contains(role.Core, s.Name) || s.Name == agent.LoadToolsTool {
				c.Offered = append(c.Offered, s.Name)
				continue
			}
			c.Deferred = append(c.Deferred, s.Name)
			c.DeferredInfo[s.Name] = s.Provider + " " + s.Description
		}
		for _, name := range role.Core {
			if !slices.Contains(c.Offered, name) {
				t.Errorf("%s names unregistered core tool %s", r, name)
			}
		}
		queries := map[string]string{
			"列出定时任务":         "list_scheduled_jobs",
			"show reminders": "list_scheduled_jobs",
			"恢复定时任务":         "pause_scheduled_job",
			"暂停提醒":           "pause_scheduled_job",
			"取消提醒":           "delete_scheduled_job",
			"列出技能":           "list_skills",
			"加载技能":           "activate_skill",
			"skill resource": "read_skill_resource",
			"搜索记忆":           "memory_search",
			"查看日志":           "command_session",
			"read logs":      "command_session",
			"网页搜索":           "web_search",
			"网页抓取":           "web_fetch",
		}
		if r == agent.FullMain {
			queries["搜索历史会话"] = "find_conversations"
			queries["会话详情"] = "read_conversation_trace"
			queries["独立审查"] = "verify-sub-agent"
			queries["review code"] = "verify-sub-agent"
			queries["问用户"] = "request_user_input"
			queries["search files"] = ""
		} else {
			queries["查看待办"] = "list_todos"
			queries["列出工作区"] = "list_workspaces"
			queries["读取会话"] = "read_conversation"
			queries["review code"] = ""
		}
		for q, want := range queries {
			c.Arguments = map[string]any{"query": q}
			res, err := (loader.Provider{}).Invoke(ctx, c)
			if want == "" {
				if err == nil {
					t.Errorf("%s: %q unexpected %v", r, q, res.Output)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %q: %v", r, q, err)
				continue
			}
			if got := res.Output.(map[string]any)["loaded"].([]string); !slices.Equal(got, []string{want}) {
				t.Errorf("%s: %q got %v want %s", r, q, got, want)
			}
		}
	}
}
