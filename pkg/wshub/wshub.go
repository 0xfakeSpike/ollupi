package wshub

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"
)

type Options struct {
	PerKey      int
	Rate        rate.Limit
	Burst       int
	RetryWithin time.Duration
	PingEvery   time.Duration
	PongWithin  time.Duration
	MaxAge      time.Duration
}

const StatusReplaced websocket.StatusCode = 4000

type Hub struct {
	opts  Options
	admit *rate.Limiter

	statsMu sync.Mutex
	stats   Stats

	mu   sync.Mutex
	held map[string][]*session
}

func New(opts Options) (*Hub, error) {
	if opts.PerKey <= 0 || opts.Rate <= 0 || opts.Burst <= 0 || opts.RetryWithin < time.Second || opts.PingEvery <= 0 || opts.PongWithin <= 0 || opts.MaxAge <= 0 {
		return nil, errors.New("wshub: PerKey, Rate, Burst, PingEvery, PongWithin and MaxAge must be positive and RetryWithin at least a second")
	}
	return &Hub{
		opts: opts, admit: rate.NewLimiter(opts.Rate, opts.Burst), held: map[string][]*session{},
		stats: Stats{Closed: make(map[string]uint64), PongSeconds: latencyHistogram(), TickDelaySeconds: latencyHistogram()},
	}, nil
}

func (h *Hub) Admit(w http.ResponseWriter) bool {
	if h.admit.Allow() {
		return true
	}
	h.refuse(w, "too many connections are starting; try again", true)
	return false
}

func (h *Hub) Refuse(w http.ResponseWriter, why string) {
	h.refuse(w, why, false)
}

func (h *Hub) refuse(w http.ResponseWriter, why string, limited bool) {
	h.statsMu.Lock()
	h.stats.Refused++
	if limited {
		h.stats.RateLimited++
	}
	h.statsMu.Unlock()
	seconds := 1 + rand.IntN(int(h.opts.RetryWithin/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	http.Error(w, why, http.StatusServiceUnavailable)
}

func (h *Hub) Serve(ctx context.Context, key string, ws *websocket.Conn, silent func(since time.Time) bool, serve func(context.Context) error) {
	c := &session{ws: ws}
	h.statsMu.Lock()
	h.stats.Opened++
	h.statsMu.Unlock()
	h.add(key, c)
	defer h.remove(key, c)

	age := h.opts.MaxAge
	if quarter := age / 4; quarter > 0 {
		age -= rand.N(quarter)
	}
	aged := time.AfterFunc(age, func() {
		h.end(c, "max_age")
		ws.Close(websocket.StatusGoingAway, "connection reached its age; reconnect")
	})
	defer aged.Stop()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() {
		h.end(c, "shutdown")
		ws.Close(websocket.StatusGoingAway, "server shutting down")
	})
	var alive sync.WaitGroup
	alive.Go(func() { h.keepAlive(ctx, c, silent) })

	err := serve(ctx)
	stopping := ctx.Err() != nil
	if stopping {
		h.end(c, "shutdown")
	} else {
		h.end(c, readEnd(err))
	}
	stop()
	cancel()
	alive.Wait()
	switch status := websocket.CloseStatus(err); {
	case status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway || status == StatusReplaced || stopping:
		ws.Close(websocket.StatusNormalClosure, "")
	default:
		ws.Close(websocket.StatusInternalError, "connection error")
	}
}

func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, held := range h.held {
		n += len(held)
	}
	return n
}

func (h *Hub) add(key string, c *session) {
	h.mu.Lock()
	held := append(h.held[key], c)
	var oldest *session
	if len(held) > h.opts.PerKey {
		oldest, held = held[0], held[1:]
	}
	h.held[key] = held
	h.mu.Unlock()
	if oldest != nil {
		h.end(oldest, "replaced")
		go oldest.ws.Close(StatusReplaced, "replaced by a newer connection")
	}
}

func (h *Hub) remove(key string, c *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	held := slices.DeleteFunc(h.held[key], func(x *session) bool { return x == c })
	if len(held) == 0 {
		delete(h.held, key)
		return
	}
	h.held[key] = held
}

func (h *Hub) keepAlive(ctx context.Context, c *session, silent func(since time.Time) bool) {
	tick := time.NewTicker(h.opts.PingEvery)
	defer tick.Stop()
	for {
		var due time.Time
		select {
		case <-ctx.Done():
			return
		case due = <-tick.C:
		}
		sent := time.Now()
		pingCtx, cancel := context.WithTimeout(ctx, h.opts.PongWithin)
		err := c.ws.Ping(pingCtx)
		elapsed := time.Since(sent)
		cancel()
		if ctx.Err() != nil {
			return
		}
		gone := err != nil && silent(sent)
		reason := "ping_error"
		h.statsMu.Lock()
		observe(&h.stats.TickDelaySeconds, sent.Sub(due))
		switch {
		case err == nil:
			observe(&h.stats.PongSeconds, elapsed)
		case timeout(err):
			h.stats.PingTimeouts++
			reason = "ping_timeout"
		default:
			h.stats.PingErrors++
		}
		h.statsMu.Unlock()
		if gone {
			h.end(c, reason)
			c.ws.CloseNow()
			return
		}
	}
}
