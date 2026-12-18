package wshub

import (
	"context"
	"errors"
	"io"
	"maps"
	"math"
	"net"
	"runtime/metrics"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// Stats is a per-hub cumulative snapshot. Refused includes RateLimited.
// Closed records the first observed end per connection, not a claim
// about which endpoint caused a transport failure.
type Stats struct {
	Opened, Refused, RateLimited uint64
	Closed                       map[string]uint64
	PingTimeouts, PingErrors     uint64
	// Successful Ping calls only, including the time to send the ping.
	PongSeconds metrics.Float64Histogram
	// Time between the scheduled tick and the start of Ping.
	TickDelaySeconds metrics.Float64Histogram
}

// Fixed buckets, independent of users, connections and run length.
// Four buckets per doubling, from 1 microsecond to over a minute.
func latencyHistogram() metrics.Float64Histogram {
	bounds := []float64{0}
	for us := 1.0; us < 128e6; us *= 2 {
		for i := range 4 {
			bounds = append(bounds, us*(1+float64(i)/4)/1e6)
		}
	}
	return metrics.Float64Histogram{Buckets: append(bounds, math.Inf(1)), Counts: make([]uint64, len(bounds))}
}

func observe(h *metrics.Float64Histogram, d time.Duration) {
	i, ok := slices.BinarySearch(h.Buckets, max(0, d.Seconds()))
	if !ok {
		i--
	}
	h.Counts[i]++
}

func (h *Hub) Stats() Stats {
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	s := h.stats
	s.Closed = maps.Clone(h.stats.Closed)
	for _, hist := range []*metrics.Float64Histogram{&s.PongSeconds, &s.TickDelaySeconds} {
		hist.Buckets = slices.Clone(hist.Buckets)
		hist.Counts = slices.Clone(hist.Counts)
	}
	return s
}

type session struct {
	ws    *websocket.Conn
	ended sync.Once
}

// Record a local decision before closing the socket. The read loop can
// return a generic closed-connection error as soon as CloseNow starts.
func (h *Hub) end(c *session, reason string) {
	c.ended.Do(func() {
		h.statsMu.Lock()
		h.stats.Closed[reason]++
		h.statsMu.Unlock()
	})
}

func readEnd(err error) string {
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure:
		return "normal"
	case websocket.StatusGoingAway:
		return "going_away"
	case -1:
	default:
		return "close_frame"
	}
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, net.ErrClosed):
		return "socket_closed"
	case timeout(err):
		return "read_timeout"
	default:
		return "other_error"
	}
}

func timeout(err error) bool {
	var n net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout()
}
