package run

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
)

func TestResumingAfterCommittedInference(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "hello")
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { return answer("done") }
	x := f.r.Execution("th", "t1")
	if m, err := x.Advance(t.Context()); err != nil || m == nil {
		t.Fatal(m, err)
	}
	if err := x.Infer(t.Context(), f.m); err != nil {
		t.Fatal(err)
	}
	if v := f.view("th"); v.Turns[0].Ended != nil || len(v.Responses) != 1 {
		t.Fatal(v.Turns)
	}
	// Discard all in-memory execution state between committing and finishing.
	next := f.r.Execution("th", "t1")
	if m, err := next.Advance(t.Context()); err != nil || m != nil {
		t.Fatal(m, err)
	}
	v := f.view("th")
	if end := v.Turns[0].Ended; end == nil || end.Status != conversation.Completed || len(v.Responses) != 1 {
		t.Fatal(v.Turns)
	}
}

// A fresh execution must pick up the evidence from a committed call and the
// user's revised goal together, without submitting the operation a second time.
func TestResumeWithCommittedToolAndNewInstruction(t *testing.T) {
	invoked := 0
	f := setup(t, func(tool.Call) tool.Result {
		invoked++
		return tool.Result{Output: []byte(`"stock: 17"`)}
	})
	f.ask("th", "read inventory.txt and prepare a report")
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		return reply("", llm.ToolCall{ID: "inventory", Name: agent.ReadFileTool, Arguments: `{"path":"inventory.txt"}`})
	}
	x := f.r.Execution("th", "t1")
	if req, err := x.Advance(t.Context()); err != nil || req == nil || req.Model == nil {
		t.Fatal(req, err)
	}
	if err := x.Infer(t.Context(), f.m); err != nil {
		t.Fatal(err)
	}
	req, err := x.Advance(t.Context())
	if err != nil || req == nil || req.Tools == nil {
		t.Fatal(req, err)
	}
	if err := req.Tools.Invoke(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if err := req.Tools.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.append("th", conversation.Entry{Turn: "t1", Item: "revision", Body: conversation.UserMessage{Text: "only give me the count"}})
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		evidence, revision := -1, -1
		for i, msg := range req.Messages {
			if msg.Role == llm.RoleTool && strings.Contains(msg.Content, "stock: 17") {
				if evidence >= 0 {
					t.Fatal("duplicated the committed observation")
				}
				evidence = i
			}
			if msg.Role == llm.RoleUser && strings.Contains(msg.Content, "only give me the count") {
				revision = i
			}
		}
		if evidence < 0 || revision <= evidence {
			t.Fatalf("observation at %d, revision at %d", evidence, revision)
		}
		return answer("17")
	}
	f.run("th")
	if v := f.view("th"); invoked != 1 || len(v.Responses) != 2 || len(v.Items) == 0 || v.Items[len(v.Items)-1].Text != "17" {
		t.Fatalf("tool ran %d times, items %s", invoked, kinds(v))
	}
}

func TestQueuedInferenceCannotTakeTheNextTurn(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "first")
	x := f.r.Execution("th", "t1")
	if m, err := x.Advance(t.Context()); err != nil || m == nil {
		t.Fatal(m, err)
	}
	f.update(func(tx store.Tx) error {
		if err := EndTurn(tx, "th", "t1", conversation.Interrupted, ""); err != nil {
			return err
		}
		return tx.Advance("th",
			conversation.Entry{Turn: "t2", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t2", Item: "m2", Body: conversation.UserMessage{Text: "second"}})
	})
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		t.Fatal("stale inference reached the model")
		return answer("")
	}
	if err := x.Infer(t.Context(), f.m); err != nil {
		t.Fatal(err)
	}
	if m, err := x.Advance(t.Context()); err != nil || m != nil {
		t.Fatal(m, err)
	}
	if turn, ok := f.view("th").Active(); !ok || turn.ID != "t2" {
		t.Fatal(turn)
	}
}

func TestAdvanceHandsOffPendingToolBeforeStartingIt(t *testing.T) {
	invoked := 0
	f := setup(t, func(tool.Call) tool.Result { invoked++; return tool.Result{Output: []byte(`"hello"`)} })
	f.ask("th", "read a file")
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse {
		return reply("", llm.ToolCall{ID: "read", Name: agent.ReadFileTool, Arguments: `{"path":"a.txt"}`})
	}
	x := f.r.Execution("th", "t1")
	if m, err := x.Advance(t.Context()); err != nil || m == nil {
		t.Fatal(m, err)
	}
	if err := x.Infer(t.Context(), f.m); err != nil || invoked != 0 {
		t.Fatal(err, invoked)
	}
	req, err := x.Advance(t.Context())
	if err != nil || req == nil || req.Tools == nil || invoked != 0 || f.view("th").Items[1].Status != conversation.Pending {
		t.Fatal(req, err, invoked)
	}
	if err := req.Tools.Invoke(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if err := req.Tools.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m, err := x.Advance(t.Context()); err != nil || m == nil || m.Model == nil || invoked != 1 {
		t.Fatal(m, err, invoked)
	}
}

func TestBackgroundInterruptDuringToolSetupPreventsInvoke(t *testing.T) {
	invoked := false
	f := setup(t, func(tool.Call) tool.Result { invoked = true; return tool.Result{} })
	f.m.answer = backgroundRead
	task := f.background()
	tools := f.r.tools
	f.r.tools = func(ctx context.Context, user string) (tool.Set, error) {
		f.update(func(tx store.Tx) error {
			item, err := tx.Task(task)
			if err != nil {
				return err
			}
			if item.Started != nil {
				return errors.New("task started before tool setup completed")
			}
			return EndTurn(tx, "th", "t1", conversation.Interrupted, "stop")
		})
		return tools(ctx, user)
	}
	if err := f.r.Task(t.Context(), task); err != nil || invoked || len(f.tasks()) != 0 {
		t.Fatal(err, invoked, f.tasks())
	}
}

func TestCommittedAnswerWinsDeadline(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "hello")
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { return answer("done") }
	x := f.r.Execution("th", "t1")
	if _, err := x.Advance(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := x.Infer(t.Context(), f.m); err != nil {
		t.Fatal(err)
	}
	f.update(func(tx store.Tx) error { return x.Timeout(tx, "timeout") })
	if end := f.view("th").Turns[0].Ended; end == nil || end.Status != conversation.Completed {
		t.Fatal(end)
	}
}

func TestSteeringBeforeBackgroundStartSkipsInvocation(t *testing.T) {
	f := setup(t, func(tool.Call) tool.Result { t.Fatal("stale background tool ran"); return tool.Result{} })
	f.m.answer = backgroundRead
	task := f.background()
	f.append("th", conversation.Entry{Turn: "t1", Item: "late", Body: conversation.UserMessage{Text: "cancel that operation"}})
	if err := f.r.Task(t.Context(), task); err != nil || len(f.tasks()) != 0 {
		t.Fatal(err)
	}
}
