package radar

import (
	"slices"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/products/radar"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/builtin/conversations"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

func TestOnlyReviewProviderAddsArchive(t *testing.T) {
	base := conversations.New(nil)
	names := func(provider kit.Provider) []string {
		t.Helper()
		registry, err := kit.New(t.Context(), nil, provider)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, spec := range registry.Specs() {
			if spec.Provider == agent.ConversationsProvider {
				out = append(out, spec.Name)
			}
		}
		return out
	}
	ordinary := []string{agent.FindConversationsTool, agent.ReadTraceTool}
	if got := names(base); !slices.Equal(got, ordinary) {
		t.Errorf("base tools: %v", got)
	}
	if got := names(Reviews{base}); !slices.Equal(got, append([]string{radar.ArchiveSelfTool}, ordinary...)) {
		t.Errorf("review tools: %v", got)
	}
}

func TestArchiveSelfRequiresReasonAndCannotTargetAnotherThread(t *testing.T) {
	registry, err := kit.New(t.Context(), nil, Reviews{conversations.New(nil)})
	if err != nil {
		t.Fatal(err)
	}
	valid := registry.Invoke(t.Context(), tool.Call{Tool: radar.ArchiveSelfTool, Arguments: map[string]any{"reason": "Duplicate"}})
	if valid.Error != "" {
		t.Fatal(valid.Error)
	}
	for _, args := range []map[string]any{
		{}, {"reason": "  "}, {"reason": strings.Repeat("x", 501)},
		{"reason": "duplicate", "threadId": "other"},
	} {
		res := registry.Invoke(t.Context(), tool.Call{Tool: radar.ArchiveSelfTool, Arguments: args})
		if res.Error == "" {
			t.Fatalf("accepted archive request with %v", args)
		}
	}
}
