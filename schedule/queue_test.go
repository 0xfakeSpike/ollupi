package schedule

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

func TestReadyAndOwnerLimits(t *testing.T) {
	for _, tc := range []struct{ slots, ready, owners int }{
		{32, 1024, 1280}, {1100, 1100, 1280}, {1500, 1500, 1500},
	} {
		s := New(nil, Threads(nil), tc.slots, 1, time.Minute)
		if got := s.Stats(); got.ReadyLimit != tc.ready || got.OwnerLimit != tc.owners {
			t.Errorf("slots=%d: %+v", tc.slots, got)
		}
	}
}

func TestLiveQueueReadsOnlyStartupSnapshot(t *testing.T) {
	st := open(t)
	const n = 64
	done := make(chan string, n)
	work := Threads(func(ctx context.Context, id string) error {
		if err := end(st, id, conversation.Completed, ""); err != nil {
			return err
		}
		done <- id
		return nil
	})
	var reads atomic.Int64
	started := make(chan struct{})
	work.Queue = func(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
		if reads.Add(1) == 1 {
			close(started)
		}
		return threadQueue(r, limit, full)
	}
	s := New(st, work, 4, 4, time.Minute)
	stop := start(t, s)
	defer stop()
	receive(t, started)
	for i := range n {
		ask(t, st, fmt.Sprint(i))
	}
	seen := map[string]bool{}
	for range n {
		id := receive(t, done)
		if seen[id] {
			t.Fatalf("duplicate %s", id)
		}
		seen[id] = true
	}
	if reads.Load() != 1 {
		t.Fatalf("live changes triggered %d queue reads", reads.Load())
	}
}

// Hold the first snapshot open. The first update fits, the interrupt
// and subsequent submission do not. None may block SQLite's commit.
func TestFullInboxRestoresLatestState(t *testing.T) {
	st := open(t)
	ran := make(chan string, 3)
	work := Threads(func(ctx context.Context, id string) error {
		ran <- id
		return end(st, id, conversation.Completed, "")
	})
	held, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int64
	work.Queue = func(r store.Reader, limit int, full []string) ([]store.Runnable, error) {
		if reads.Add(1) == 1 {
			close(held)
			<-release
		}
		return threadQueue(r, limit, full)
	}
	s := New(st, work, 1, 1, time.Minute)
	s.inbox = make(chan event, 1)
	stop := start(t, s)
	defer stop()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	receive(t, held)
	ask(t, st, "gone")
	if err := end(st, "gone", conversation.Interrupted, "cancelled"); err != nil {
		t.Fatal(err)
	}
	ask(t, st, "live")
	if !s.overflow.Load() {
		t.Fatal("the full inbox did not request a snapshot")
	}
	close(release)
	if id := receive(t, ran); id != "live" || reads.Load() < 2 {
		t.Fatal(id, reads.Load())
	}
}

func TestRestoreCancelsEndedOwnersAndKeepsSuccessor(t *testing.T) {
	st := open(t)
	ask(t, st, "th")
	s := New(st, Threads(nil), 1, 1, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{ctx: ctx, cancel: cancel, job: store.Runnable{ID: "th", Turn: "t1"}}
	s.runs["th"] = w
	if err := st.Update(t.Context(), func(tx store.Tx) error {
		if err := run.EndTurn(tx, "th", "t1", conversation.Interrupted, ""); err != nil {
			return err
		}
		return tx.Advance("th", conversation.Entry{Turn: "t2", Body: conversation.TurnQueued{}}, conversation.Entry{Turn: "t2", Item: "m2", Body: conversation.UserMessage{Text: "new"}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.change(notice{seq: s.watermark, job: w.job, runnable: true})
	if ctx.Err() == nil || w.next.Turn != "t2" || len(s.ready.index) > 0 {
		t.Fatal(ctx.Err(), w.next)
	}
	s.receive(t.Context(), event{owner: w})
	if jobs := s.policy.candidates(&s.ready, nil); len(jobs) != 1 || jobs[0].Turn != "t2" {
		t.Fatal(jobs)
	}
}

func TestTinyHandoffBuffersDrainAllBatches(t *testing.T) {
	const n = 24
	st := open(t)
	for i := range n {
		queueCalls(t, st, fmt.Sprintf("call-%d", i), agent.ReadFileTool, agent.ReadFileTool)
	}
	p := &poolProbe{calls: make(chan blockedCall, 4), model: make(chan string, n)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	pool := &ToolPool{}
	tasks := New(st, Tools(r.Task, pool), 4, 4, time.Minute)
	threads := New(st, Agents(r, p.resolve, pool), 8, 8, time.Minute)
	// Every owner must be able to resume after the batch, even when
	// later conversations are waiting outside the window.
	threads.ownerLimit = 8
	tasks.inbox = make(chan event, 1)
	threads.inbox = make(chan event, 1)
	pool.requests = make(chan *submission, 1)
	stopTasks := start(t, tasks)
	defer stopTasks()
	stopAgents := start(t, threads)
	defer stopAgents()
	seen := map[string]bool{}
	for range n * 2 {
		c := receive(t, p.calls)
		if seen[c.Item] {
			t.Fatal("replayed tool", c.Item)
		}
		seen[c.Item] = true
		close(c.release)
	}
	replies := map[string]bool{}
	for range n {
		id := receive(t, p.model)
		if replies[id] {
			t.Fatal("duplicate model", id)
		}
		replies[id] = true
	}
}

func TestQueuedToolDeadlineWhileAllSlotsBusy(t *testing.T) {
	st := open(t)
	p := &poolProbe{calls: make(chan blockedCall, 1)}
	r := run.New(st, p, func(context.Context, string) (tool.Set, error) { return p, nil }, nil, run.Deployment{Name: "Ollupi", Permissions: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}})
	pool := &ToolPool{}
	tasks := New(st, Tools(r.Task, pool), 1, 1, time.Minute)
	// Keep the only slot occupied throughout the test. No completion
	// will wake the task scheduler to clean up the expired call.
	tasks.active["busy"] = store.Runnable{ID: "busy"}
	threads := New(st, Agents(r, p.resolve, pool), 1, 1, 500*time.Millisecond)
	stopTasks := start(t, tasks)
	defer stopTasks()
	stopAgents := start(t, threads)
	defer stopAgents()
	queueCalls(t, st, "queued", agent.ReadFileTool)
	waitPending(t, pool, 1)
	waitPending(t, pool, 0)
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if end := ended(t, st, "queued"); end != nil {
			if end.Status != conversation.Failed || len(p.calls) > 0 {
				t.Fatalf("ending=%+v calls=%d", end, len(p.calls))
			}
			return
		}
	}
	t.Fatal("queued tool did not expire")
}

func TestBoundedRestoreDrainsWithoutNewSubmissions(t *testing.T) {
	const window, n = 4, 17
	for _, tasks := range []bool{false, true} {
		t.Run(fmt.Sprintf("tasks=%t", tasks), func(t *testing.T) {
			st := open(t)
			for i := range n {
				id := fmt.Sprintf("%02d", i)
				ask(t, st, id)
				if tasks {
					launch(t, st, id, "task-"+id)
				}
			}
			ran := make(chan string, n)
			work := Threads(func(ctx context.Context, id string) error {
				if err := end(st, id, conversation.Completed, ""); err != nil {
					return err
				}
				ran <- id
				return nil
			})
			if tasks {
				work = Tasks(func(ctx context.Context, id string) error {
					err := st.Update(ctx, func(tx store.Tx) error { return run.ReportTask(tx, id, tool.Result{}) })
					if err == nil {
						ran <- id
					}
					return err
				})
			}
			var reads atomic.Int64
			query := work.Queue
			work.Queue = func(rd store.Reader, limit int, full []string) ([]store.Runnable, error) {
				reads.Add(1)
				if limit <= 0 || limit > window+2 {
					return nil, fmt.Errorf("unbounded query: %d", limit)
				}
				return query(rd, limit, full)
			}
			s := New(st, work, 1, 1, time.Minute)
			s.readyLimit = window
			stop := start(t, s)
			defer stop()
			for i := range n {
				want := fmt.Sprintf("%02d", i)
				if tasks {
					want = "task-" + want
				}
				if id := receive(t, ran); id != want {
					t.Fatalf("ran %s, want %s", id, want)
				}
			}
			if got := reads.Load(); got < 2 || got > n/(window/2)+1 {
				t.Fatalf("%d reads for %d jobs", got, n)
			}
		})
	}
}

func TestTruncatedSnapshotKeepsOwnerUntilInterrupted(t *testing.T) {
	st := open(t)
	for i := range 6 {
		id := fmt.Sprint(i)
		ask(t, st, id)
		launch(t, st, id, "task-"+id)
	}
	s := New(st, Tasks(nil), 1, 1, time.Minute)
	s.readyLimit = 2
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{ctx: ctx, cancel: cancel, job: store.Runnable{ID: "task-5", Thread: "5", User: "u"}}
	s.runs[w.job.ID] = w
	if err := s.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || !s.more || len(s.ready.index) != s.readyLimit {
		t.Fatalf("live owner lost: %v, more=%t ready=%d", ctx.Err(), s.more, len(s.ready.index))
	}
	if err := end(st, "5", conversation.Interrupted, "stop"); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || w.next.ID != "" {
		t.Fatal("interrupted task retained")
	}
}

func TestPeerTriggersOverflowAndPreservesOlderWork(t *testing.T) {
	s := New(nil, Agents(&run.Runner{}, nil, nil), 2, 2, time.Minute)
	s.readyLimit = 4
	for _, id := range []string{"a1", "a2", "a3", "a4", "b1", "b2", "b3"} {
		s.offer(store.Runnable{ID: id, User: id[:1]})
	}
	if !s.more || len(s.ready.index) != 4 || !s.spilled["a"] || !s.spilled["b"] {
		t.Fatalf("mixed backlog: more=%t ready=%d spill=%v", s.more, len(s.ready.index), s.spilled)
	}
	for _, id := range []string{"a1", "a2", "b1", "b2"} {
		if s.ready.index[id] == nil {
			t.Fatal("lost", id)
		}
	}
	s.ready.remove("b1")
	s.offer(store.Runnable{ID: "b4", User: "b"})
	if s.ready.index["b4"] != nil {
		t.Fatal("b4 jumped b3 on disk")
	}
}
