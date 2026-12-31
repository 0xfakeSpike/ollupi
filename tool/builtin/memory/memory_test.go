package memory

import (
	"context"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/tool"
)

type stubSearch struct{ request memory.SearchRequest }

func (s *stubSearch) Search(_ context.Context, req memory.SearchRequest) ([]memory.Memory, error) {
	s.request = req
	return []memory.Memory{{ID: "release", Place: memory.Local("w"), AppliesTo: "overseas", Text: "Use English."}}, nil
}

func TestSearchUsesCallerScopeAndReturnsReferences(t *testing.T) {
	s := &stubSearch{}
	got, err := New(s).Invoke(t.Context(), tool.Call{Caller: tool.Caller{User: "u", Workspace: "w"}, Arguments: map[string]any{"query": "buyers"}})
	if err != nil {
		t.Fatal(err)
	}
	want := memory.SearchRequest{User: "u", Workspace: "w", Query: "buyers", Limit: maxResults + 1}
	if s.request != want {
		t.Fatalf("got %+v, want %+v", s.request, want)
	}
	refs := got.Output.(map[string]any)["memories"].([]conversation.MemoryRef)
	if len(refs) != 1 || refs[0].ID != "release" || refs[0].WorkspaceID != "w" || refs[0].Text != "[overseas] Use English." {
		t.Fatalf("references: %+v", refs)
	}
}

type rankedNotes []memory.Memory

func (notes rankedNotes) Search(context.Context, memory.SearchRequest) ([]memory.Memory, error) {
	return notes, nil
}
func TestSearchSignalsAdditionalMatches(t *testing.T) {
	for _, n := range []int{maxResults, maxResults + 1} {
		got, err := New(make(rankedNotes, n)).Invoke(t.Context(), tool.Call{Arguments: map[string]any{"query": "docs"}})
		if err != nil {
			t.Fatal(err)
		}
		out := got.Output.(map[string]any)
		if out["more"] != (n > maxResults) || len(out["memories"].([]conversation.MemoryRef)) != maxResults {
			t.Fatal(n, out)
		}
	}
}
