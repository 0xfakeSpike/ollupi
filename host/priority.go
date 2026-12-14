package host

import (
	"context"
	"sync"
	"time"

	"github.com/0xfakeSpike/ollupi/extract"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

// One gate per model connection, across users. Interactive calls keep
// the provider's own concurrency limit and preempt any idle learning.
type modelGate struct {
	mu         sync.Mutex
	active     int
	quietUntil time.Time
	interrupt  context.CancelCauseFunc
}

type scheduledClient struct {
	llm.Client
	gate       *modelGate
	background bool
}

func (c scheduledClient) ResolveLimits(ctx context.Context, model string, declared llm.Limits) llm.Limits {
	return llm.ResolveLimits(ctx, c.Client, model, declared)
}

func (c scheduledClient) Chat(ctx context.Context, req llm.ChatRequest, delta func(llm.Delta)) (llm.ChatResponse, error) {
	g := c.gate
	g.mu.Lock()
	if !c.background {
		g.active++
		if g.interrupt != nil {
			g.interrupt(extract.ErrBusy)
		}
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			g.active--
			g.quietUntil = time.Now().Add(2 * time.Second)
			g.mu.Unlock()
		}()
		return c.Client.Chat(ctx, req, delta)
	}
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
