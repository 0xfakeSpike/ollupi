package schedule

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

type blockedCall struct {
	tool.Call
	release chan struct{}
}
type poolProbe struct {
	tool.Set
	calls chan blockedCall
	model chan string
}

func (p *poolProbe) Specs() []tool.Spec {
	return []tool.Spec{
		{Name: agent.ReadFileTool, Provider: agent.WorkspaceProvider, Schema: map[string]any{"type": "object"}, Annotations: tool.Annotations{ReadOnlyHint: true}, Background: tool.BackgroundOptional},
		{Name: agent.WriteFileTool, Provider: agent.WorkspaceProvider, Schema: map[string]any{"type": "object"}},
	}
}

func (p *poolProbe) Invoke(ctx context.Context, c tool.Call) tool.Result {
	call := blockedCall{c, make(chan struct{})}
	p.calls <- call
	select {
	case <-ctx.Done():
		return tool.Result{Error: ctx.Err().Error()}
	case <-call.release:
		return tool.Result{Output: []byte(`"ok"`)}
	}
}

type probeClient struct{ p *poolProbe }

func (probeClient) Limits(string) (llm.Limits, error) {
	return llm.Limits{Context: 100000, Output: 4000}, nil
}
func (c probeClient) Chat(_ context.Context, r llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	c.p.model <- r.Model.Name
	return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: "done"}, FinishReason: "stop"}, nil
}
func (p *poolProbe) Limits(string, llm.Model) (llm.Limits, error) { return probeClient{p}.Limits("") }
func (p *poolProbe) Client(string, llm.Model) (llm.Client, error) { return probeClient{p}, nil }

func runPool(t *testing.T, st store.Store, slots, perUser int) (*poolProbe, *ToolPool, func()) {
	p := &poolProbe{calls: make(chan blockedCall, 16), model: make(chan string, 16)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	pool := &ToolPool{}
	tasks := New(st, Tools(r.Task, pool), slots, perUser, time.Minute)
	threads := New(st, Agents(r, p.resolve, pool), 1, 1, time.Minute)
	stopPool, stopThreads := start(t, tasks), start(t, threads)
	stop := sync.OnceFunc(func() { stopThreads(); stopPool() })
	t.Cleanup(stop)
	return p, pool, stop
}

// Seed exactly the pending items a committed model response leaves behind.
func queueCalls(t *testing.T, st store.Store, id string, names ...string) {
	t.Helper()
	queueUserCalls(t, st, "u", id, names...)
}

func queueUserCalls(t *testing.T, st store.Store, user, id string, names ...string) {
	t.Helper()
	now := time.Now().UTC()
	if err := st.Update(t.Context(), func(tx store.Tx) error {
		if err := tx.EnsureUser(user, account.NewEnvironment("local", "local", nil)); err != nil {
			return err
		}
		scratch, err := scratchOf(tx, user)
		if err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: user, Thread: account.Thread{ID: id, Workspace: scratch, Created: now, Updated: now}}); err != nil {
			return err
		}
		turn := "t" + id
		entries := []conversation.Entry{
			{Turn: turn, Body: conversation.TurnQueued{Model: llm.Model{Name: id, Connection: id}, Role: string(agent.FullMain)}},
			{Turn: turn, Item: "m" + id, Body: conversation.UserMessage{Text: "go"}},
		}
		if len(names) > 0 {
			entries = append(entries, conversation.Entry{Turn: turn, Body: conversation.ModelResponded{Response: "r" + id}})
		}
		for i, name := range names {
			item := fmt.Sprintf("%s%d", id, i)
			args := "{}"
			if name == "background" {
				name = agent.ReadFileTool
				args = `{"background":true}`
			}
			entries = append(entries, conversation.Entry{Turn: turn, Item: item, Body: conversation.ToolCall{Call: item, Tool: name, Server: agent.WorkspaceProvider, Response: "r" + id, Arguments: args}})
		}
		return tx.Advance(id, entries...)
	}); err != nil {
		t.Fatal(err)
	}
}

func waitPending(t *testing.T, pool *ToolPool, n int) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got := int(pool.waiting.Load())
		if got == n {
			return
		}
	}
	t.Fatalf("expected %d waiting calls", n)
}

func TestForegroundHoldsThreadButReleasesAgent(t *testing.T) {
	st := open(t)
	p, pool, _ := runPool(t, st, 2, 1)
	queueCalls(t, st, "a", agent.ReadFileTool, agent.ReadFileTool)
	first := receive(t, p.calls)
	waitPending(t, pool, 1)
	queueCalls(t, st, "b")
	if got := receive(t, p.model); got != "b" {
		t.Fatalf("premature model call for %s", got)
	}
	if first.Item != "a0" || first.Role != string(agent.FullMain) {
		t.Fatal(first.Call)
	}
	close(first.release)
	second := receive(t, p.calls)
	if second.Item != "a1" {
		t.Fatal(second.Call)
	}
	close(second.release)
	if got := receive(t, p.model); got != "a" {
		t.Fatal(got)
	}
}

func TestBackgroundReleasesAgentForPeer(t *testing.T) {
	st := open(t)
	p, _, _ := runPool(t, st, 1, 1)
	queueCalls(t, st, "a", "background")
	bg := receive(t, p.calls)
	defer close(bg.release)
	if got := receive(t, p.model); got != "a" {
		t.Fatalf("expected background caller to resume, got %s", got)
	}
	// Keep the only tool slot occupied until another user reaches the model.
	queueUserCalls(t, st, "peer", "b")
	if got := receive(t, p.model); got != "b" {
		t.Fatalf("expected peer's model call, got %s", got)
	}
}

func TestSharedToolSlotAndQueuedCancellation(t *testing.T) {
	st := open(t)
	p, pool, _ := runPool(t, st, 1, 2)
	queueCalls(t, st, "a", "background")
	bg := receive(t, p.calls)
	if got := receive(t, p.model); got != "a" {
		t.Fatal(got)
	}
	queueCalls(t, st, "b", agent.ReadFileTool)
	waitPending(t, pool, 1)
	if err := end(st, "b", conversation.Interrupted, "stop"); err != nil {
		t.Fatal(err)
	}
	waitPending(t, pool, 0)
	queueCalls(t, st, "c", agent.ReadFileTool)
	waitPending(t, pool, 1)
	close(bg.release)
	next := receive(t, p.calls)
	if next.Thread != "c" {
		t.Fatal(next.Call)
	}
	close(next.release)
}

func TestIndependentReadsFinishBeforeSerialWrite(t *testing.T) {
	st := open(t)
	p, _, _ := runPool(t, st, 3, 3)
	queueCalls(t, st, "a", agent.ReadFileTool, agent.ReadFileTool, agent.WriteFileTool, agent.ReadFileTool)
	a, b := receive(t, p.calls), receive(t, p.calls)
	if a.Tool != agent.ReadFileTool || b.Tool != agent.ReadFileTool || a.Item == b.Item {
		t.Fatal(a, b)
	}
	close(b.release)
	close(a.release)
	write := receive(t, p.calls)
	if write.Item != "a2" {
		t.Fatal(write)
	}
	close(write.release)
	last := receive(t, p.calls)
	if last.Item != "a3" {
		t.Fatal(last)
	}
	close(last.release)
	if got := receive(t, p.model); got != "a" {
		t.Fatal(got)
	}
}

func TestRestartRunsOnlyUnstartedForegroundItems(t *testing.T) {
	st := open(t)
	p, pool, stop := runPool(t, st, 1, 1)
	queueCalls(t, st, "a", agent.ReadFileTool, agent.ReadFileTool)
	if first := receive(t, p.calls); first.Item != "a0" {
		t.Fatal(first)
	}
	waitPending(t, pool, 1)
	stop()
	p, _, _ = runPool(t, st, 1, 1)
	second := receive(t, p.calls)
	if second.Item != "a1" {
		t.Fatalf("replayed %s", second.Item)
	}
	close(second.release)
	receive(t, p.model)
	if err := st.Read(t.Context(), func(r store.Reader) error {
		v, err := r.View("a")
		if err != nil {
			return err
		}
		if v.Items[1].Status != conversation.Errored || v.Items[2].Status != conversation.Done {
			return fmt.Errorf("unexpected statuses: %v", v.Items)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTurnEndCancelsOnlyTheMatchingRun(t *testing.T) {
	s := New(nil, Threads(nil), 1, 1, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{job: store.Runnable{ID: "th", Turn: "old"}, ctx: ctx, cancel: cancel}
	s.runs["th"] = w
	s.change(notice{seq: 1, job: w.job, runnable: true})
	if ctx.Err() != nil {
		t.Fatal("active run stopped")
	}
	next := store.Runnable{ID: "th", Turn: "next"}
	s.change(notice{seq: 2, job: next, runnable: true})
	if ctx.Err() == nil || len(s.ready.index) != 0 {
		t.Fatal("old turn still running or overlap")
	}
	s.receive(t.Context(), event{owner: w})
	if jobs := s.policy.candidates(&s.ready, nil); len(jobs) != 1 || jobs[0] != next {
		t.Fatal(jobs)
	}
}
func (p *poolProbe) Unavailable() []string { return nil }

func TestWaitingForInputDoesNotRequireAnotherAgentSlot(t *testing.T) {
	st := open(t)
	ask(t, st, "th")
	if err := st.Update(t.Context(), func(tx store.Tx) error {
		return tx.Advance("th",
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "resp"}},
			conversation.Entry{Turn: "t1", Item: "ask", Body: conversation.ToolCall{Call: "ask", Tool: "ask", Response: "resp", Arguments: "{}"}},
			conversation.Entry{Turn: "t1", Item: "ask", Body: conversation.ToolStarted{}},
			conversation.Entry{Turn: "t1", Item: "ask", Body: conversation.InputAsked{Request: []byte(`{}`)}},
		)
	}); err != nil {
		t.Fatal(err)
	}
	s := New(st, Threads(nil), 1, 1, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{execution: run.New(st, nil, nil, nil, run.Deployment{}).Execution("th", "t1"), job: store.Runnable{ID: "th", Turn: "t1"}, ctx: ctx, cancel: cancel}
	s.runs["th"] = w
	s.active["busy"] = store.Runnable{ID: "busy"}
	s.returnToAgent(t.Context(), w, nil)
	s.receive(t.Context(), receive(t, s.inbox))
	if s.runs["th"] != nil || len(s.resumes.index) != 0 || ctx.Err() == nil {
		t.Fatal("waiting thread kept a deadline or a slot request")
	}
}

func (p *poolProbe) resolve(string, llm.Model) (*ModelRequest, error) {
	return &ModelRequest{Client: probeClient{p}, Slots: llm.NewCallSlots(1)}, nil
}

func TestFinalAnswerCompletesWhileOnlyAgentSlotIsBusy(t *testing.T) {
	st := open(t)
	queueCalls(t, st, "a")
	p := &poolProbe{model: make(chan string, 1)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	x := r.Execution("a", "ta")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if req, err := x.Advance(ctx); err != nil || req == nil || req.Model == nil {
		t.Fatal(req, err)
	}
	if err := x.Infer(ctx, probeClient{p}); err != nil {
		t.Fatal(err)
	}
	s := New(st, Agents(r, p.resolve, &ToolPool{}), 1, 1, time.Minute)
	w := &worker{execution: x, job: store.Runnable{ID: "a", Turn: "ta"}, ctx: ctx, cancel: cancel}
	s.runs["a"] = w
	s.active["busy"] = store.Runnable{ID: "busy"}
	s.returnToAgent(t.Context(), w, nil)
	s.receive(t.Context(), receive(t, s.inbox))
	if end := ended(t, st, "a"); end == nil || end.Status != conversation.Completed || s.runs["a"] != nil || len(s.resumes.index) > 0 {
		t.Fatalf("final answer stalled: %+v", end)
	}
}

type blockingEnd struct{ entered, release chan struct{} }

func (*blockingEnd) TurnStarted(context.Context, store.Thread, account.Workspace, string) error {
	return nil
}
func (h *blockingEnd) TurnEnded(ctx context.Context, th store.Thread, _ account.Workspace, _ string, _ conversation.End) error {
	if th.ID == "a" {
		close(h.entered)
		select {
		case <-ctx.Done():
		case <-h.release:
		}
	}
	return nil
}

func TestModelPermitReleasedBeforeTurnEnd(t *testing.T) {
	st := open(t)
	p := &poolProbe{model: make(chan string, 2)}
	h := &blockingEnd{make(chan struct{}), make(chan struct{})}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{
		Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}, Lifecycle: h,
	})
	slots := llm.NewCallSlots(1)
	work := Agents(r, func(string, llm.Model) (*ModelRequest, error) {
		return &ModelRequest{Slots: slots, Client: probeClient{p}}, nil
	}, &ToolPool{})
	stop := start(t, New(st, work, 2, 2, time.Minute))
	defer stop()
	defer close(h.release)
	queueCalls(t, st, "a")
	receive(t, h.entered)
	queueCalls(t, st, "b")
	for _, want := range []string{"a", "b"} {
		if got := receive(t, p.model); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

type blockingStart struct{ entered, release chan struct{} }

func (h *blockingStart) TurnStarted(ctx context.Context, th store.Thread, _ account.Workspace, _ string) error {
	if th.ID == "a" {
		close(h.entered)
		select {
		case <-ctx.Done():
		case <-h.release:
		}
	}
	return nil
}
func (*blockingStart) TurnEnded(context.Context, store.Thread, account.Workspace, string, conversation.End) error {
	return nil
}

type gatedClient struct {
	probeClient
	release chan struct{}
}

func (c gatedClient) Chat(ctx context.Context, r llm.ChatRequest, delta func(llm.Delta)) (llm.ChatResponse, error) {
	response, err := c.probeClient.Chat(ctx, r, delta)
	select {
	case <-ctx.Done():
		return llm.ChatResponse{}, ctx.Err()
	case <-c.release:
		return response, err
	}
}

func TestWorkspacePreparationLeavesPermitForAnotherThread(t *testing.T) {
	st := open(t)
	p := &poolProbe{model: make(chan string, 2)}
	h := &blockingStart{make(chan struct{}), make(chan struct{})}
	client := gatedClient{probeClient{p}, make(chan struct{})}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{
		Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}, Lifecycle: h,
	})
	slots := llm.NewCallSlots(1)
	work := Agents(r, func(string, llm.Model) (*ModelRequest, error) {
		return &ModelRequest{Slots: slots, Client: client}, nil
	}, &ToolPool{})
	s := New(st, work, 2, 2, time.Minute)
	stop := start(t, s)
	stop = sync.OnceValue(stop)
	defer stop()
	queueCalls(t, st, "a")
	receive(t, h.entered)
	queueCalls(t, st, "b")
	if got := receive(t, p.model); got != "b" {
		t.Fatal(got)
	}
	close(h.release)
	for until := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		got := s.Stats()
		if got.RunningModel == 1 && got.WaitingModel == 1 && got.Active == 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("model depths %+v", got)
		}
	}
	close(client.release)
	if got := receive(t, p.model); got != "a" {
		t.Fatal(got)
	}
	stop()
	if got := s.Stats(); got.Active+got.WaitingResume+got.WaitingModel+got.RunningModel+got.Owned != 0 {
		t.Fatal(got)
	}
}
