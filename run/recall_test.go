package run

import (
	"context"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/store"
)

type testRecall func(context.Context, memory.RecallRequest) (conversation.Recalled, error)

func (f testRecall) Recall(ctx context.Context, req memory.RecallRequest) (conversation.Recalled, error) {
	return f(ctx, req)
}

func TestRunnerUsesInjectedRecallSnapshot(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "write release notes")
	var workspace string
	f.update(func(tx store.Tx) error {
		th, err := tx.Thread("th")
		workspace = th.Workspace
		return err
	})
	const snapshot = "Use English for overseas customers."
	calls := 0
	recall := testRecall(func(ctx context.Context, req memory.RecallRequest) (conversation.Recalled, error) {
		calls++
		if req.User != "u" || req.Workspace != workspace || req.Query != "write release notes" || req.TokenBudget <= 0 {
			t.Fatalf("unexpected request: %+v", req)
		}
		return conversation.Recalled{Text: snapshot, Memories: []conversation.MemoryRef{
			{ID: "external", Scope: "global", Text: snapshot},
		}}, nil
	})
	f.r = New(f.st, f.r.models, f.r.tools, f.r.attachments, Deployment{
		Memory: recall, Name: f.r.name, Permissions: f.r.deployment,
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if len(req.Messages) < 2 || req.Messages[1].Content != snapshot {
			t.Fatal("missing injected context")
		}
		return answer("done")
	}
	f.run("th")
	if calls != 1 {
		t.Fatalf("got %d recall calls, want one", calls)
	}
}

func TestSteerDuringRecallDiscardsStaleSnapshot(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "first")
	calls := 0
	f.r.memory = testRecall(func(_ context.Context, req memory.RecallRequest) (conversation.Recalled, error) {
		calls++
		if calls == 1 {
			f.append("th", conversation.Entry{Turn: "t1", Item: "m2", Body: conversation.UserMessage{Text: "second"}})
		}
		return conversation.Recalled{Text: "notes for " + req.Query, Memories: []conversation.MemoryRef{
			{ID: "n", Scope: "global", Text: req.Query},
		}}, nil
	})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		if len(req.Messages) < 2 || req.Messages[1].Content != "notes for second" {
			t.Fatal("model did not receive the new snapshot")
		}
		return answer("done")
	}
	f.run("th")
	snapshots := 0
	for _, item := range f.view("th").Items {
		if item.Kind == conversation.ItemMemory {
			snapshots++
			if item.Text != "notes for second" {
				t.Fatalf("stale snapshot persisted: %s", item.Text)
			}
		}
	}
	if calls != 2 || snapshots != 1 {
		t.Fatalf("got %d retrievals and %d snapshots", calls, snapshots)
	}
}
