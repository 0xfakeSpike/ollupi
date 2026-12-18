package main

import (
	"math"
	"runtime/metrics"
	"testing"
)

func TestIntervalUsesOnlyNewObservations(t *testing.T) {
	before := []uint64{2000, 5, 0, 0, 0}
	h := metrics.Float64Histogram{
		Buckets: []float64{0, .001, .002, .004, .008, math.Inf(1)},
		Counts:  []uint64{2500, 495, 9, 1, 0},
	}
	want := latency{N: 1000, P50: 1, P99: 2, P999: 4, Max: 8}
	if got := interval(&h, before); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := interval(&h, h.Counts); got != (latency{}) {
		t.Fatal(got)
	}
	h.Counts[4] = 1
	if got := interval(&h, []uint64{2500, 495, 9, 1, 0}); got != (latency{N: 1, Overflow: 1}) {
		t.Fatal(got)
	}
}

func TestConnsDiagnosticsPreserveStepOutput(t *testing.T) {
	out := bench(t, "conns", "-n", "4", "-router", "-diagnostics", "1s", "-idle", "100ms", "-wait", "10s")
	want(t, line(t, out, "live", "4"), "server_live", "4")
}
