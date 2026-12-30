package schedule

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/run"
	"github.com/ollupi/ollupi/store"
)

// ResolveModel runs on an agent slot. Activate preempts idle learning
// and returns a cleanup function, or nil if the catalog replaced the client.
type ResolveModel func(string, llm.Model) (*ModelRequest, error)
type ModelRequest struct {
	Client   llm.Client
	Slots    *llm.CallSlots
	Activate func() func()
}

func Agents(r *run.Runner, resolve ResolveModel, tools *ToolPool) Work {
	w := Threads(r.Run)
	w.runner, w.resolve, w.foreground = r, resolve, tools
	return w
}

// Each limiter has a ring of users. A blocked reservation keeps its
// position, and a successful dispatch rotates only that user's FIFO.
type modelQueue struct {
	users  list.List
	byUser map[string]*list.Element
}

func (q *modelQueue) push(w *worker) {
	u := w.job.User
	e := q.byUser[u]
	if e == nil {
		if q.byUser == nil {
			q.byUser = make(map[string]*list.Element)
		}
		e = q.users.PushBack(&list.List{})
		q.byUser[u] = e
	}
	w.waiter = e.Value.(*list.List).PushBack(w)
}

func (q *modelQueue) front() *worker {
	return q.users.Front().Value.(*list.List).Front().Value.(*worker)
}

func (q *modelQueue) remove(w *worker, served bool) {
	u := w.job.User
	e := q.byUser[u]
	group := e.Value.(*list.List)
	group.Remove(w.waiter)
	w.waiter = nil
	if group.Len() == 0 {
		q.users.Remove(e)
		delete(q.byUser, u)
	} else if served {
		q.users.MoveToBack(e)
	}
}

// Group by the actual limiter. Multiple names or users can share a
// connection, and clients with independent capacity must make progress.
func (s *Scheduler) queueModel(ctx context.Context, w *worker) {
	slots := w.model.Slots
	if w.ctx.Err() != nil {
		w.model = nil
		s.resumes.add(w.job)
		return
	}
	q := s.models[slots]
	if q == nil {
		if s.tryModel(ctx, w) {
			return
		}
		q = &modelQueue{}
		s.models[slots] = q
	}
	q.push(w)
	s.waitingModel.Add(1)
}

func (s *Scheduler) cancelModel(w *worker) {
	slots := w.model.Slots
	q := s.models[slots]
	q.remove(w, false)
	s.waitingModel.Add(-1)
	if q.users.Len() == 0 {
		delete(s.models, slots)
	}
	w.model = nil
	s.resumes.add(w.job)
}

func (s *Scheduler) dispatchModels(ctx context.Context) {
	for slots, q := range s.models {
		for q.users.Len() > 0 {
			w := q.front()
			if !s.tryModel(ctx, w) {
				break
			}
			q.remove(w, true)
			s.waitingModel.Add(-1)
		}
		if q.users.Len() == 0 {
			delete(s.models, slots)
		}
	}
}

func (s *Scheduler) tryModel(ctx context.Context, w *worker) bool {
	m := w.model
	done := func() {}
	if m.Activate != nil {
		if done = m.Activate(); done == nil {
			w.model = nil
			s.resumes.add(w.job)
			return true
		}
	}
	call, release, err := m.Slots.TryReserve(w.ctx, s.wake)
	if release == nil {
		done()
		if err == nil {
			return false
		}
		w.failure = err
		w.model = nil
		s.resumes.add(w.job)
		return true
	}
	w.model = nil
	s.done.Go(func() {
		// The admission check can decide not to call Chat at all (e.g.
		// a newer turn, a memory recall, or a preparation error).
		client := reservedClient{Client: m.Client, running: &s.runningModel,
			release: sync.OnceFunc(func() { release(); done() })}
		err := w.execution.Infer(call, client)
		client.release()
		s.returnToAgent(ctx, w, err)
	})
	return true
}

// A turn already waiting for approval, input, a device or a report must
// relinquish ownership immediately. Waiting for a free agent slot here
// would let its old execution deadline fail a suspended turn.
func (s *Scheduler) returnToAgent(ctx context.Context, w *worker, err error) {
	var resume bool
	if err == nil {
		resume, err = w.execution.Settle(w.ctx)
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		}
	}
	if err != nil || !resume {
		s.finish(ctx, w, err)
		return
	}
	s.post(ctx, event{owner: w, resume: true})
}

// reservedClient returns the permit as soon as the provider is done, before
// answer processing, SQLite writes and end-of-turn lifecycle callbacks.
type reservedClient struct {
	llm.Client
	running *atomic.Int64
	release func()
}

func (c reservedClient) Chat(ctx context.Context, req llm.ChatRequest, delta func(llm.Delta)) (llm.ChatResponse, error) {
	defer c.release()
	c.running.Add(1)
	defer c.running.Add(-1)
	return c.Client.Chat(ctx, req, delta)
}

func (c reservedClient) TokenCounter(model string) llm.TokenCounter {
	return llm.CounterFor(c.Client, model)
}

func (c reservedClient) InlineTools(model string) bool {
	return llm.InlineTools(c.Client, model)
}

func (c reservedClient) ResolveLimits(ctx context.Context, model string, declared llm.Limits) llm.Limits {
	return llm.ResolveLimits(ctx, c.Client, model, declared)
}
