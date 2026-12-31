package loader

import (
	"slices"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/builtin/plan"
	"github.com/ollupi/ollupi/tool/builtin/subagent"
	"github.com/ollupi/ollupi/tool/kit"
)

func TestLoadToolsRejectsWhitespaceQuery(t *testing.T) {
	for _, query := range []string{" ", "\t\n", "\u3000"} {
		c := tool.Call{Tool: agent.LoadToolsTool, Arguments: map[string]any{"query": query}}
		if _, err := (Provider{}).Invoke(t.Context(), c); err == nil || !strings.Contains(err.Error(), "supply names or query") {
			t.Errorf("query %q: expected a missing query error, got %v", query, err)
		}
	}
}

func TestDiscoveryIsLimitedToAuthorizedTools(t *testing.T) {
	r, err := kit.New(t.Context(), nil, Provider{})
	if err != nil {
		t.Fatal(err)
	}
	c := tool.Call{Tool: "load_tools", Caller: tool.Caller{
		Offered:      []string{"read_file"},
		Deferred:     []string{"web_search", "project_xyz", "update_plan", "verify-sub-agent"},
		DeferredInfo: map[string]string{"project_xyz": "ticket management", "hidden": "ticket"},
	}}
	for _, tc := range []struct {
		args map[string]any
		name string
	}{
		{map[string]any{"query": "搜索互联网获取最新资料"}, "web_search"},
		{map[string]any{"query": "ticket"}, "project_xyz"},
		{map[string]any{"query": "独立验收"}, "verify-sub-agent"},
		{map[string]any{"names": []any{"update_plan"}}, "update_plan"},
		{map[string]any{"names": []any{"read_file", "read_file"}}, "read_file"},
		{map[string]any{"names": []any{"read_file", "hidden", "web_search"}}, ""},
		{map[string]any{"query": "read_file"}, ""},
		{map[string]any{"names": []any{"hidden"}}, ""},
		{map[string]any{"query": "unknown"}, ""},
		{map[string]any{}, ""},
		{map[string]any{"query": "ticket", "names": []any{"project_xyz"}}, ""},
	} {
		c.Arguments = tc.args
		res := r.Invoke(t.Context(), c)
		if tc.name == "" {
			if res.Error == "" {
				t.Errorf("accepted %v", tc.args)
			}
			continue
		}
		if res.Error != "" || string(res.Output) != `{"loaded":["`+tc.name+`"]}` {
			t.Errorf("%v => %s %s", tc.args, res.Output, res.Error)
		}
	}
	if slices.Contains(search(c, "ticket"), "hidden") {
		t.Fatal("exposed filtered tool")
	}
}

func TestVerifierDiscoveryWithOtherRoles(t *testing.T) {
	// Use the real descriptions. A cross-reference in a different tool can
	// otherwise make it outrank the tool that actually performs the check.
	r, err := kit.New(t.Context(), nil, Provider{}, plan.Provider{}, subagent.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	c := tool.Call{Tool: agent.LoadToolsTool, Caller: tool.Caller{DeferredInfo: map[string]string{}}}
	for _, spec := range r.Specs() {
		if spec.Name != agent.LoadToolsTool {
			c.Deferred = append(c.Deferred, spec.Name)
			c.DeferredInfo[spec.Name] = spec.Provider + " " + spec.Description
		}
	}
	general, verify := string(agent.GeneralSub), string(agent.VerifySub)
	for _, query := range []string{"调查", "探索", "调研", "研究", "研究代码", "查一下代码", "explore", "investigate", "research", "explore-sub-agent", "实施功能"} {
		if got := search(c, query); !slices.Equal(got, []string{general}) {
			t.Errorf("%q: want only General, got %v", query, got)
		}
	}
	if got := search(c, "子代理"); !slices.Equal(got, []string{general, verify}) {
		t.Errorf("subagents: %v", got)
	}
	for _, query := range []string{"验收", "独立验收", "验收子代理", "验证", "跑测试", "交付物复核", "复测", "交叉检查", "回归检查", "verification", "independent verification", "acceptance tests", "regression tests", "verifier", "qa", "cross-check", "verify-sub-agent"} {
		if got := search(c, query); !slices.Equal(got, []string{verify}) {
			t.Errorf("%q: want only verifier, got %v", query, got)
		}
	}
	for _, query := range []string{"latest", "contest", "general-sub-agent", "计划"} {
		if got := search(c, query); slices.Contains(got, verify) {
			t.Errorf("%q: unrelated verifier match: %v", query, got)
		}
	}
	c.Deferred = slices.DeleteFunc(c.Deferred, func(name string) bool { return name == verify })
	if got := search(c, "verification"); len(got) != 0 {
		t.Errorf("unavailable verifier resolved to %v", got)
	}
}

func TestDiscoveryDoesNotSubstituteAnotherAction(t *testing.T) {
	c := tool.Call{Caller: tool.Caller{Deferred: []string{"create_scheduled_job", "web_search", "run_command"}, Offered: []string{"glob", "list_scheduled_jobs"}, DeferredInfo: map[string]string{"run_command": "run code"}}}
	for q, want := range map[string]string{"show reminders": "list_scheduled_jobs", "查找文件": "glob", "review code": "", "取消提醒": ""} {
		c.Arguments = map[string]any{"query": q}
		_, err := (Provider{}).Invoke(t.Context(), c)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: expected no load and hint %q, got %v", q, want, err)
		}
	}
}

func TestVerifyCannotDiscoverFileWriters(t *testing.T) {
	for _, args := range []map[string]any{{"names": []any{"write_file"}}, {"query": "edit_file"}} {
		c := tool.Call{Caller: tool.Caller{Role: string(agent.VerifySub)}, Arguments: args}
		if _, err := (Provider{}).Invoke(t.Context(), c); err == nil || !strings.Contains(err.Error(), "INCONCLUSIVE") {
			t.Errorf("unexpected hint: %v", err)
		}
	}
}
