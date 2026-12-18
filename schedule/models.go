package schedule

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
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

// Group by the actual limiter. Multiple names or users can share a
// connection, and clients with independent capacity must make progress.
func (s *Scheduler) queueModel(ctx context.Context, w *worker) {
	slots := w.model.Slots
	if w.ctx.Err() != nil {
		w.model = nil
		s.resumes.add(w.job)
		return
	}
	if len(s.models[slots]) == 0 && s.tryModel(ctx, w) {
		return
	}
	s.models[slots] = append(s.models[slots], w)
	s.waitingModel.Add(1)
}

func (s *Scheduler) cancelModel(w *worker) {
	slots := w.model.Slots
	q := s.models[slots]
	if i := slices.Index(q, w); i >= 0 {
		q = slices.Delete(q, i, i+1)
		s.waitingModel.Add(-1)
		if len(q) == 0 {
			delete(s.models, slots)
		} else {
			s.models[slots] = q
		}
	}
	w.model = nil
	s.resumes.add(w.job)
}

func (s *Scheduler) dispatchModels(ctx context.Context) {
	for slots, q := range s.models {
		for len(q) > 0 && s.tryModel(ctx, q[0]) {
			s.waitingModel.Add(-1)
			q[0] = nil
			q = q[1:]
		}
		if len(q) == 0 {
			delete(s.models, slots)
		} else {
			s.models[slots] = q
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

func (c reservedClient) ResolveLimits(ctx context.Context, model string, declared llm.Limits) llm.Limits {
	return llm.ResolveLimits(ctx, c.Client, model, declared)
}
