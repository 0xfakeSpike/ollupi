package wshub

import (
	"context"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestPingTimeoutWithoutSilenceKeepsTheConnection(t *testing.T) {
	h, err := New(quick)
	if err != nil {
		t.Fatal(err)
	}
	url, _ := startWithSilence(t, h, func(time.Time) bool { return false })
	dial(t.Context(), t, url, "not-reading")
	eventually(t, "expected two timeouts", func() bool { return h.Stats().PingTimeouts >= 2 })
	if s := h.Stats(); len(s.Closed) != 0 || h.Count() != 1 {
		t.Fatal(s.Closed, h.Count())
	}
}

func TestEndClassification(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{io.EOF, "eof"},
		{io.ErrUnexpectedEOF, "eof"},
		{context.DeadlineExceeded, "read_timeout"},
		{syscall.ECONNRESET, "reset"},
		{net.ErrClosed, "socket_closed"},
		{websocket.CloseError{Code: websocket.StatusNormalClosure}, "normal"},
		{websocket.CloseError{Code: websocket.StatusGoingAway}, "going_away"},
		{websocket.CloseError{Code: websocket.StatusPolicyViolation}, "close_frame"},
	} {
		if got := readEnd(fmt.Errorf("read: %w", tc.err)); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.err, got, tc.want)
		}
	}
}

func TestEndIsCountedOnceAndStatsAreIndependent(t *testing.T) {
	h, err := New(quick)
	if err != nil {
		t.Fatal(err)
	}
	c := &session{}
	h.end(c, "shutdown")
	h.end(c, "eof")
	s := h.Stats()
	if len(s.Closed) != 1 || s.Closed["shutdown"] != 1 {
		t.Fatal(s.Closed)
	}
	s.Closed["shutdown"]++
	s.PongSeconds.Counts[0] = 99
	s.TickDelaySeconds.Buckets[0] = 99
	s = h.Stats()
	if s.Closed["shutdown"] != 1 || s.PongSeconds.Counts[0] != 0 || s.TickDelaySeconds.Buckets[0] != 0 {
		t.Fatal("snapshot aliases live counters")
	}
}

func TestStatsSeparateCleanAndAbruptCloses(t *testing.T) {
	opts := quick
	opts.PingEvery = time.Minute
	h, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	url, ended := start(t, h)
	for _, cause := range []string{"normal", "eof"} {
		ws := dial(t.Context(), t, url, cause)
		if cause == "normal" {
			ws.Close(websocket.StatusNormalClosure, "bye")
		} else {
			ws.CloseNow()
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("connection still held")
		}
		if s := h.Stats(); s.Closed[cause] != 1 {
			t.Fatalf("expected %s, got %v", cause, s.Closed)
		}
	}
}
