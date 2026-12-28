package schedule

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
)

// ToolPool carries batches from agent workers to the task scheduler.
// Only the task loop owns the pending invocation queue.
type ToolPool struct {
	requests chan *submission
	signal   func()
	waiting  atomic.Int64
}

func Tools(task func(context.Context, string) error, pool *ToolPool) Work {
	w := Tasks(task)
	w.pool = pool
	return w
}

type submission struct {
	owner   *worker
	batch   *run.ToolBatch
	left    atomic.Int32
	failure atomic.Pointer[error]
	done    func(error)
}

type invocation struct {
	group *submission
	index int
}

// Slot workers send directly. Neither scheduler has to wait for the
// other scheduler to accept work before it can consume its own inbox.
func (s *Scheduler) submit(ctx context.Context, w *worker, batch *run.ToolBatch) {
	group := &submission{owner: w, batch: batch}
	group.left.Store(int32(batch.Len()))
	handedOff := make(chan struct{})
	defer close(handedOff)
	group.done = func(err error) {
		<-handedOff
		if ctx.Err() != nil {
			return
		}
		if w.ctx.Err() != nil {
			s.post(ctx, event{owner: w, resume: true})
			return
		}
		if err == nil {
			err = batch.Commit(w.ctx)
		}
		s.returnToAgent(ctx, w, err)
	}
	// Retain this agent slot while a full tool inbox applies backpressure.
	// Even an immediately completed batch must follow the release event.
	select {
	case s.work.foreground.requests <- group:
		s.post(ctx, event{owner: w, tools: true})
	case <-ctx.Done():
	}
}

// Every member, including a cancelled queued call, settles exactly once.
// The last worker sees all results before committing them in model order.
func (g *submission) settle(err error) {
	if err != nil {
		g.failure.CompareAndSwap(nil, &err)
	}
	if g.left.Add(-1) != 0 {
		return
	}
	if first := g.failure.Load(); first != nil {
		err = *first
	}
	g.done(err)
}

func (s *Scheduler) enqueue(g *submission) {
	owner := g.owner.job
	for i := range g.batch.Len() {
		if err := g.owner.ctx.Err(); err != nil {
			g.settle(err)
			continue
		}
		job := store.Runnable{ID: "foreground/" + owner.ID + "\x00" + g.batch.Item(i), Thread: owner.ID, User: owner.User, Turn: owner.Turn}
		s.pending.add(job)
		s.calls[job.ID] = invocation{group: g, index: i}
	}
}

// Only a cancellation or an expired deadline requires looking past the
// admission window while the tool slots are full.
func (s *Scheduler) pruneTools() {
	for id, c := range s.calls {
		if err := c.group.owner.ctx.Err(); err != nil {
			s.pending.remove(id)
			delete(s.calls, id)
			c.group.settle(err)
		}
	}
}

func (s *Scheduler) releaseTool(id string) {
	s.policy.history.observe(s.active[id].User, s.toolStart[id], time.Now())
	delete(s.toolStart, id)
	delete(s.active, id)
}

func (s *Scheduler) admitTools(ctx context.Context) {
	if len(s.calls) == 0 && len(s.ready.index) == 0 {
		s.policy.history = toolHistory{}
	} else if len(s.active) < s.policy.slots {
		running := s.running()
		// Include background peers beyond the first user's backlog.
		queued := make([]store.Runnable, 0, s.ready.roots.Len())
		for e := s.ready.roots.Front(); e != nil; e = e.Next() {
			queued = append(queued, e.Value.(store.Runnable))
		}
		for _, job := range s.policy.selectTools(queued, &s.pending, running) {
			s.toolStart[job.ID] = time.Now()
			if c, ok := s.calls[job.ID]; ok {
				s.pending.remove(job.ID)
				delete(s.calls, job.ID)
				s.startInvocation(ctx, job, c)
			} else {
				s.start(ctx, job)
			}
		}
		// A grace period must expire without any more calls or feed events.
		if s.alarm == nil && len(s.active) < s.policy.slots && !s.policy.history.until.IsZero() {
			s.alarm = time.After(time.Until(s.policy.history.until))
		}
	}
	s.work.pool.waiting.Store(int64(len(s.calls)))
}

func (s *Scheduler) startInvocation(pool context.Context, job store.Runnable, c invocation) {
	ctx, cancel := context.WithCancel(c.group.owner.ctx)
	s.active[job.ID] = job
	s.done.Go(func() {
		defer cancel()
		stop := context.AfterFunc(pool, cancel)
		defer stop()
		c.group.settle(c.group.batch.Invoke(ctx, c.index))
		s.post(pool, event{toolDone: job.ID})
	})
}
