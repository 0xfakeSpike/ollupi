package host

import (
	"context"
	"sync"
	"time"

	"github.com/ollupi/ollupi/extract"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/schedule"
)

// One gate per model connection, across users. Interactive calls keep
// the provider's own concurrency limit and preempt any idle learning.
type modelGate struct {
	slots      *llm.CallSlots
	mu         sync.Mutex
	active     int
	quietUntil time.Time
	interrupt  context.CancelCauseFunc
}

func newModelGate(calls int) *modelGate {
	return &modelGate{slots: llm.NewCallSlots(calls)}
}

func (ms *models) resolve(user string, m llm.Model) (*schedule.ModelRequest, error) {
	c, err := ms.scheduled(user, m)
	if err != nil {
		return nil, err
	}
	return &schedule.ModelRequest{Client: c.Client, Slots: llm.SlotsFor(c.Client, c.gate.slots), Activate: func() func() {
		ms.mu.RLock()
		current := ms.clients[m.Connection].gate == c.gate
		ms.mu.RUnlock()
		if !current {
			return nil
		}
		return c.gate.interactive()
	}}, nil
}

func (g *modelGate) interactive() func() {
	g.mu.Lock()
	g.active++
	if g.interrupt != nil {
		g.interrupt(extract.ErrBusy)
	}
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.active--
		g.quietUntil = time.Now().Add(2 * time.Second)
		g.mu.Unlock()
	}
}

type scheduledClient struct {
	llm.Client
	gate       *modelGate
	background bool
}

func (c scheduledClient) TokenCounter(model string) llm.TokenCounter {
	return llm.CounterFor(c.Client, model)
}

func (c scheduledClient) InlineTools(model string) bool {
	return llm.InlineTools(c.Client, model)
}

func (c scheduledClient) ResolveLimits(ctx context.Context, model string, declared llm.Limits) llm.Limits {
	return llm.ResolveLimits(ctx, c.Client, model, declared)
}

func (c scheduledClient) Chat(ctx context.Context, req llm.ChatRequest, delta func(llm.Delta)) (llm.ChatResponse, error) {
	g := c.gate
	if !c.background {
		done := g.interactive()
		defer done()
		return c.Client.Chat(ctx, req, delta)
	}
	g.mu.Lock()
	if g.active > 0 || time.Now().Before(g.quietUntil) || g.interrupt != nil {
		g.mu.Unlock()
		return llm.ChatResponse{}, extract.ErrBusy
	}
	ctx, cancel := context.WithCancelCause(ctx)
	g.interrupt = cancel
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.interrupt = nil
		g.mu.Unlock()
		cancel(nil)
	}()
	resp, err := c.Client.Chat(ctx, req, delta)
	if context.Cause(ctx) == extract.ErrBusy {
		return llm.ChatResponse{}, extract.ErrBusy
	}
	return resp, err
}
