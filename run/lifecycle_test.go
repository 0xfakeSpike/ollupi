package run

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
)

type recordLifecycle struct {
	mu    sync.Mutex
	calls []string
}

func (l *recordLifecycle) TurnStarted(context.Context, store.Thread, account.Workspace, string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, "start")
	return nil
}

func (l *recordLifecycle) TurnEnded(_ context.Context, _ store.Thread, _ account.Workspace, _ string, status conversation.End) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, "end:"+string(status))
	return nil
}

func (l *recordLifecycle) heard() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

func TestAProjectTurnTellsTheLifecycleWhenItStartsAndEnds(t *testing.T) {
	f := setup(t, nil)
	now := time.Now().UTC()
	f.update(func(tx store.Tx) error {
		if err := tx.EnsureUser("u", account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		if err := tx.PutWorkspace("u", account.Workspace{ID: "proj", Name: "proj", Kind: account.ProjectWorkspace, Root: t.TempDir(), Created: now, Updated: now}); err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: "u", Thread: account.Thread{ID: "th", Workspace: "proj", Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err := tx.Append("th",
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{Model: llm.Model{Name: "m"}, Role: string(agent.FullMain)}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "hi"}})
		return err
	})
	f.m.answer = func(llm.ChatRequest) llm.ChatResponse { return answer("done") }
	lifecycle := &recordLifecycle{}
	f.r.lifecycle = lifecycle
	f.run("th")
	if got := lifecycle.heard(); !slices.Equal(got, []string{"start", "end:completed"}) {
		t.Errorf("lifecycle heard %v", got)
	}
}

// The runtime does not decide what is worth keeping: a custom workspace, a scratch folder
// and a subagent all reach the lifecycle, and the lifecycle (the workspace
// history) decides. This is what keeps bench policy out of the agent loop.
func TestTheRuntimeDoesNotDecideWhatIsWorthKeeping(t *testing.T) {
	lifecycle := &recordLifecycle{}
	r := &Runner{lifecycle: lifecycle}
	steps := []*step{
		{th: store.Thread{Thread: account.Thread{ID: "th"}}, workspace: account.Workspace{Kind: "custom"}, turn: conversation.Turn{ID: "t1"}},
		{th: store.Thread{Thread: account.Thread{ID: "th"}}, workspace: account.Workspace{Kind: account.ScratchWorkspace}, turn: conversation.Turn{ID: "t2"}},
		{th: store.Thread{Thread: account.Thread{ID: "th", Parent: "p"}}, workspace: account.Workspace{Kind: account.ProjectWorkspace}, turn: conversation.Turn{ID: "t3"}},
		{th: store.Thread{Thread: account.Thread{ID: "th"}}, workspace: account.Workspace{Kind: account.ProjectWorkspace}, turn: conversation.Turn{ID: "t4"}},
	}
	for _, s := range steps {
		r.turnStarted(context.Background(), s)
		r.turnEnded(context.Background(), s, conversation.Completed)
	}
	if got := lifecycle.heard(); len(got) != len(steps)*2 {
		t.Errorf("lifecycle heard %v", got)
	}
}

type steerOnEnd struct {
	recordLifecycle
	once sync.Once
	f    *fixture
}

func (l *steerOnEnd) TurnEnded(_ context.Context, th store.Thread, _ account.Workspace, turn string, _ conversation.End) error {
	l.once.Do(func() {
		l.f.append(th.ID, conversation.Entry{Turn: turn, Item: "late", Body: conversation.UserMessage{Text: "also test it"}})
	})
	return nil
}
func TestSteerDuringEndSnapshotResumesSameTurn(t *testing.T) {
	f := setup(t, nil)
	f.ask("th", "build it")
	f.r.lifecycle = &steerOnEnd{f: f}
	calls := 0
	f.m.answer = func(req llm.ChatRequest) llm.ChatResponse {
		calls++
		if calls == 2 && !strings.Contains(req.Messages[len(req.Messages)-1].Content, "also test it") {
			t.Fatal("steer missing from prompt")
		}
		return answer("done")
	}
	f.run("th")
	v := f.view("th")
	if calls != 2 || len(v.Turns) != 1 || !v.Answered("t1") || v.Turns[0].Ended == nil || v.Turns[0].Ended.Status != conversation.Completed {
		t.Fatalf("calls=%d turn=%+v", calls, v.Turns)
	}
}
