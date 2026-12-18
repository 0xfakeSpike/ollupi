package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"runtime/metrics"
	"slices"
	"sync"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/wshub"
)

// Values are bucket upper bounds in milliseconds, measured over one
// interval. Empty intervals have no quantiles.
type latency struct {
	N        uint64  `json:"n"`
	P50      float64 `json:"p50_ms,omitempty"`
	P99      float64 `json:"p99_ms,omitempty"`
	P999     float64 `json:"p999_ms,omitempty"`
	Max      float64 `json:"max_ms,omitempty"`
	Overflow uint64  `json:"overflow,omitempty"`
}

func interval(h *metrics.Float64Histogram, before []uint64) latency {
	var l latency
	delta := func(i int) uint64 {
		if before == nil {
			return h.Counts[i]
		}
		return h.Counts[i] - before[i]
	}
	for i := range h.Counts {
		l.N += delta(i)
	}
	var seen uint64
	for i := range h.Counts {
		n := delta(i)
		if n == 0 {
			continue
		}
		seen += n
		upper := h.Buckets[i+1] * 1000
		if math.IsInf(upper, 1) {
			l.Overflow = n
			// No finite upper bound for this bucket.
			l.Max = 0
			break
		}
		l.Max = upper
		if l.P50 == 0 && seen*2 >= l.N {
			l.P50 = upper
		}
		if l.P99 == 0 && seen*100 >= l.N*99 {
			l.P99 = upper
		}
		if l.P999 == 0 && seen*1000 >= l.N*999 {
			l.P999 = upper
		}
	}
	return l
}

type diagnostics struct {
	mu       sync.Mutex
	done     chan struct{}
	stopped  chan struct{}
	role     string
	gateway  func() wshub.Stats
	last     time.Time
	previous map[string][]uint64
	samples  []metrics.Sample
}

// Report from each process independently. In particular a blocked
// driver must not suppress the gateway's samples. No GC or fd walk here.
func monitor(every time.Duration, role string, gateway func() wshub.Stats) *diagnostics {
	if every <= 0 {
		return nil
	}
	d := &diagnostics{role: role, gateway: gateway, previous: make(map[string][]uint64),
		done: make(chan struct{}), stopped: make(chan struct{})}
	for _, name := range []string{
		"/sched/latencies:seconds", "/sched/pauses/total/gc:seconds",
		"/sched/goroutines:goroutines", "/sched/goroutines/runnable:goroutines",
		"/sched/goroutines/not-in-go:goroutines", "/sched/threads/total:threads",
		"/gc/cycles/forced:gc-cycles",
	} {
		d.samples = append(d.samples, metrics.Sample{Name: name})
	}
	d.sample("start")
	go func() {
		tick := time.NewTicker(every)
		defer tick.Stop()
		defer close(d.stopped)
		for {
			select {
			case <-tick.C:
				d.sample("tick")
			case <-d.done:
				return
			}
		}
	}()
	return d
}

func (d *diagnostics) stop() {
	if d != nil {
		close(d.done)
		<-d.stopped
	}
}

func (d *diagnostics) sample(event string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	row := map[string]any{"time": now.UTC().Format(time.RFC3339Nano), "pid": os.Getpid(), "role": d.role, "event": event}
	if !d.last.IsZero() {
		row["window_ms"] = now.Sub(d.last).Milliseconds()
	}
	d.last = now
	record := func(name string, h *metrics.Float64Histogram) {
		if event != "start" {
			row[name] = interval(h, d.previous[name])
		}
		d.previous[name] = slices.Clone(h.Counts)
	}
	metrics.Read(d.samples)
	for _, s := range d.samples {
		switch s.Value.Kind() {
		case metrics.KindFloat64Histogram:
			record(s.Name, s.Value.Float64Histogram())
		case metrics.KindUint64:
			row[s.Name] = s.Value.Uint64()
		}
	}
	if d.gateway != nil {
		s := d.gateway()
		row["opened"], row["closed"] = s.Opened, s.Closed
		row["refused"], row["rate_limited"] = s.Refused, s.RateLimited
		row["ping_timeouts"], row["ping_errors"] = s.PingTimeouts, s.PingErrors
		record("pong", &s.PongSeconds)
		record("tick_delay", &s.TickDelaySeconds)
	}
	data, err := json.Marshal(row)
	if err != nil {
		panic(err)
	}
	fmt.Fprintf(os.Stderr, "diag %s\n", data)
}
