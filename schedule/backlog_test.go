package schedule

import (
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

func TestBlockedToolQueueScalesWithThreads(t *testing.T) {
	for _, n := range []int{32, 64, 128, 256} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			st := open(t)
			for i := range n {
				queueCalls(t, st, fmt.Sprintf("call-%06d", i), agent.ReadFileTool)
			}
			p := &poolProbe{calls: make(chan blockedCall, 16), model: make(chan string, 16)}
			r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
			pool := &ToolPool{}
			tasks := New(st, Tools(r.Task, pool), 1, 1, time.Minute)
			work := Agents(r, p.resolve, pool)
			var count, rows atomic.Int64
			work.Queue = func(rd store.Reader, limit int, full []string) ([]store.Runnable, error) {
				q, err := threadQueue(rd, limit, full)
				count.Add(1)
				rows.Add(int64(len(q)))
				return q, err
			}
			s := New(st, work, 1, 1, time.Minute)
			before := runtime.NumGoroutine()
			a, b := start(t, tasks), start(t, s)
			defer a()
			defer b()
			receive(t, p.calls)
			waitPending(t, pool, n-1)
			stats := tasks.Stats()
			if stats.WaitingTool != n-1 || stats.RunningTool != 1 {
				t.Fatalf("tool depths %+v", stats)
			}
			observed := stats.WaitingTool + stats.RunningTool
			delta := runtime.NumGoroutine() - before
			t.Logf("goroutine growth=%d", delta)
			if observed != n || rows.Load() != int64(n) || count.Load() > 2 || delta > 16 {
				t.Errorf("excess backlog overhead")
			}
			t.Logf("threads=%d queue reads=%d rows returned=%d queued and active calls=%d", n, count.Load(), rows.Load(), observed)
		})
	}
}

func TestSteeringInvalidatesQueuedWrite(t *testing.T) {
	st := open(t)
	p, pool, _ := runPool(t, st, 1, 1)
	queueCalls(t, st, "a", agent.ReadFileTool)
	busy := receive(t, p.calls)
	queueCalls(t, st, "b", agent.WriteFileTool)
	waitPending(t, pool, 1)
	if err := st.Update(t.Context(), func(tx store.Tx) error {
		return tx.Advance("b", conversation.Entry{Turn: "tb", Item: "late", Body: conversation.UserMessage{Text: "do not write"}})
	}); err != nil {
		t.Fatal(err)
	}
	close(busy.release)

	for range 2 {
		select {
		case call := <-p.calls:
			t.Fatalf("stale operation ran %s", call.Tool)
		case thread := <-p.model:
			if thread == "b" {
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no new inference")
		}
	}
	t.Fatal("steered thread did not resume")
}

// Hold the only permit outside the scheduler. All queued calls share a
// wake-up, and resolving each client happens just once on an agent slot.
func TestQueuedModelsWaitWithoutWorkers(t *testing.T) {
	const n = 96
	st := open(t)
	for i := range n {
		queueCalls(t, st, fmt.Sprintf("model-%03d", i))
	}
	p := &poolProbe{model: make(chan string, n)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	slots := llm.NewCallSlots(1)
	_, free, err := slots.TryReserve(t.Context(), nil)
	if err != nil || free == nil {
		t.Fatal(err)
	}
	var resolved atomic.Int64
	queued := make(chan struct{}, 1)
	work := Agents(r, func(_ string, m llm.Model) (*ModelRequest, error) {
		if resolved.Add(1) == n {
			queued <- struct{}{}
		}
		return &ModelRequest{Slots: slots, Client: probeClient{p}}, nil
	}, &ToolPool{signal: func() {}})
	s := New(st, work, 1, 1, time.Minute)
	before := runtime.NumGoroutine()
	stop := start(t, s)
	defer stop()
	receive(t, queued)
	delta := runtime.NumGoroutine() - before
	t.Logf("queued=%d goroutine growth=%d", resolved.Load(), delta)
	if delta > 12 || resolved.Load() != n || len(p.model) != 0 {
		t.Fatal("model queue exceeded its budget")
	}
	free()
	if got := receive(t, p.model); got != "model-000" {
		t.Fatalf("first call %s", got)
	}
}

func TestTwoAgentSlotsProgressIndependently(t *testing.T) {
	st := open(t)
	p := &poolProbe{model: make(chan string, 2)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	blocked, release := make(chan struct{}), make(chan struct{})
	work := Agents(r, func(user string, m llm.Model) (*ModelRequest, error) {
		if m.Name == "a" {
			close(blocked)
			<-release
		}
		return p.resolve(user, m)
	}, &ToolPool{signal: func() {}})
	stop := start(t, New(st, work, 2, 2, time.Minute))
	defer stop()
	defer close(release)
	queueCalls(t, st, "a")
	receive(t, blocked)
	queueCalls(t, st, "b")
	if got := receive(t, p.model); got != "b" {
		t.Fatal(got)
	}
}

func TestQueuedModelExpiresWithoutPermitRelease(t *testing.T) {
	st := open(t)
	p := &poolProbe{}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{})
	queued := make(chan struct{}, 1)
	slots := llm.NewCallSlots(1)
	_, free, err := slots.TryReserve(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	work := Agents(r, func(string, llm.Model) (*ModelRequest, error) {
		queued <- struct{}{}
		return &ModelRequest{Slots: slots, Client: probeClient{p}}, nil
	}, &ToolPool{signal: func() {}})
	queueCalls(t, st, "a")
	stop := start(t, New(st, work, 1, 1, 250*time.Millisecond))
	defer stop()
	receive(t, queued)
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if end := ended(t, st, "a"); end != nil {
			if end.Status != conversation.Failed {
				t.Fatal(end)
			}
			return
		}
	}
	t.Fatal("waiting model did not expire")
}

// Fill a window entirely with waiting models, then submit more work and
// interrupt one of the jobs still on disk. Nothing else will wake that job.
func TestModelWindowLimitsOwnersAndDrainsLiveBacklog(t *testing.T) {
	const window, n = 3, 14
	st := open(t)
	p := &poolProbe{model: make(chan string, n)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	slots := llm.NewCallSlots(1)
	_, free, err := slots.TryReserve(t.Context(), nil)
	if err != nil || free == nil {
		t.Fatal(err)
	}
	resolved := make(chan string, n)
	work := Agents(r, func(_ string, m llm.Model) (*ModelRequest, error) {
		resolved <- m.Name
		return &ModelRequest{Slots: slots, Client: probeClient{p}}, nil
	}, &ToolPool{})
	s := New(st, work, 2, 2, time.Minute)
	s.readyLimit, s.ownerLimit = 2, window
	stop := start(t, s)
	defer stop()
	// Fill all owners before creating the backlog. Otherwise admitting
	// the last owner can consume a ready entry just as refills stop.
	for i := range window {
		queueCalls(t, st, fmt.Sprint(i))
	}
	for range window {
		receive(t, resolved)
	}
	for i := window; i < n; i++ {
		queueCalls(t, st, fmt.Sprint(i))
	}
	if err := end(st, "10", conversation.Interrupted, "cancelled on disk"); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-resolved:
		t.Fatalf("admitted %s past the owner window", id)
	case <-time.After(50 * time.Millisecond):
	}
	if got := s.Stats(); got.Owned != window || got.Ready != 2 || got.WaitingModel != window || got.Active != 0 || !got.Backlog {
		t.Fatalf("unexpected depths while all owners wait: %+v", got)
	}
	free()
	seen := map[string]bool{}
	for range n - 1 {
		id := receive(t, p.model)
		if id == "10" || seen[id] {
			t.Fatalf("unexpected inference %s", id)
		}
		seen[id] = true
	}
}

// A peer outside the startup window must reach its own model before any
// of the heavy user's calls can run. Then drain every displaced thread.
func TestOwnerIsolationAcrossSnapshotAndLiveArrivals(t *testing.T) {
	const n = 12
	st := open(t)
	for i := range n {
		queueCalls(t, st, fmt.Sprintf("a%02d", i))
	}
	queueUserCalls(t, st, "peer", "b1")
	p := &poolProbe{model: make(chan string, n+2)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	slots := llm.NewCallSlots(1)
	_, free, err := slots.TryReserve(t.Context(), nil)
	if err != nil || free == nil {
		t.Fatal(err)
	}
	work := Agents(r, func(user string, m llm.Model) (*ModelRequest, error) {
		if user == "peer" {
			return p.resolve(user, m)
		}
		return &ModelRequest{Client: probeClient{p}, Slots: slots}, nil
	}, &ToolPool{})
	s := New(st, work, 2, 2, time.Minute)
	s.readyLimit, s.ownerLimit = 4, 3
	stop := start(t, s)
	defer stop()
	if id := receive(t, p.model); id != "b1" {
		t.Fatal(id)
	}
	for until := time.Now().Add(5 * time.Second); s.Stats().WaitingModel != 3; {
		if time.Now().After(until) {
			t.Fatalf("idle shares not lent back: %+v", s.Stats())
		}
		time.Sleep(time.Millisecond)
	}
	// An independent arrival cannot preempt an owner. Releasing just one
	// must suffice even though the heavy user has older work on disk.
	queueUserCalls(t, st, "peer", "b2")
	if err := end(st, "a00", conversation.Interrupted, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if id := receive(t, p.model); id != "b2" {
		t.Fatal(id)
	}
	free()
	seen := map[string]bool{}
	for range n - 1 {
		id := receive(t, p.model)
		if seen[id] || id == "a00" || id == "b1" || id == "b2" {
			t.Fatalf("unexpected call %s", id)
		}
		seen[id] = true
	}
}
