package loader

import (
	"slices"
	"testing"

	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

func TestDiscoveryIsLimitedToAuthorizedTools(t *testing.T) {
	r, err := kit.New(t.Context(), nil, Provider{})
	if err != nil {
		t.Fatal(err)
	}
	c := tool.Call{Tool: "load_tools", Caller: tool.Caller{
		Offered:      []string{"read_file"},
		Deferred:     []string{"web_search", "project_xyz", "update_plan"},
		DeferredInfo: map[string]string{"project_xyz": "ticket management", "hidden": "ticket"},
	}}
	for _, tc := range []struct {
		args map[string]any
		name string
	}{
		{map[string]any{"query": "搜索互联网获取最新资料"}, "web_search"},
		{map[string]any{"query": "ticket"}, "project_xyz"},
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
