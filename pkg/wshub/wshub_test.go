package wshub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

var quick = Options{PerKey: 2, Rate: 1000, Burst: 100, RetryWithin: 3 * time.Second, PingEvery: 20 * time.Millisecond, PongWithin: 50 * time.Millisecond, MaxAge: time.Hour}

func start(t *testing.T, h *Hub) (string, <-chan struct{}) {
	t.Helper()
	return startWithSilence(t, h, func(time.Time) bool { return true })
}

func startWithSilence(t *testing.T, h *Hub, silent func(time.Time) bool) (string, <-chan struct{}) {
	t.Helper()
	ended := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.Admit(w) {
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		h.Serve(r.Context(), "k", ws, silent, func(ctx context.Context) error {
			for {
				if _, _, err := ws.Read(ctx); err != nil {
					return err
				}
			}
		})
		ended <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), ended
}

func dial(ctx context.Context, t *testing.T, url, name string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, url+"?name="+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestOptionsMustBound(t *testing.T) {
	bad := quick
	bad.PerKey = 0
	if _, err := New(bad); err == nil {
		t.Error("a hub that holds no connection per key")
	}
	bad = quick
	bad.MaxAge = 0
	if _, err := New(bad); err == nil {
		t.Error("a hub that keeps connections forever")
	}
	bad = quick
	bad.RetryWithin = time.Millisecond
	if _, err := New(bad); err == nil {
		t.Error("a Retry-After under a second")
	}
}

func TestConnectionsBeyondTheRateAreToldWhenToComeBack(t *testing.T) {
	opts := quick
	opts.Rate, opts.Burst = 0.001, 1
	h, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if w := httptest.NewRecorder(); !h.Admit(w) {
		t.Fatalf("the first connection was refused: %d", w.Code)
	}
	w := httptest.NewRecorder()
	if h.Admit(w) {
		t.Fatal("a connection beyond the burst was admitted")
	}
	h.Refuse(httptest.NewRecorder(), "unavailable")
	if s := h.Stats(); s.Refused != 2 || s.RateLimited != 1 {
		t.Fatalf("refused=%d rate=%d", s.Refused, s.RateLimited)
	}
	after, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusServiceUnavailable || err != nil || after < 1 || after > 3 {
		t.Errorf("refused with %d and Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestANewerConnectionTakesTheOldestsPlace(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h, err := New(quick)
	if err != nil {
		t.Fatal(err)
	}
	url, _ := start(t, h)
	first := dial(ctx, t, url, "first")
	closed := make(chan error, 1)
	go func() {
		_, _, err := first.Read(ctx)
		closed <- err
	}()
	eventually(t, "the first connection was not held", func() bool { return h.Count() == 1 })
	for _, name := range []string{"second", "third"} {
		ws := dial(ctx, t, url, name)
		go func() {
			for {
				if _, _, err := ws.Read(ctx); err != nil {
					return
				}
			}
		}()
	}
	eventually(t, "the oldest connection was not given up", func() bool { return h.Count() == 2 })
	if status := websocket.CloseStatus(<-closed); status != StatusReplaced {
		t.Errorf("the oldest connection closed with %v", status)
	}
	if s := h.Stats(); s.Closed["replaced"] != 1 || s.Opened != 3 {
		t.Fatal(s.Closed, s.Opened)
	}
}

func TestAConnectionIsClosedNearItsAge(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	opts := quick
	opts.MaxAge = 400 * time.Millisecond
	h, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	url, _ := start(t, h)
	at := time.Now()
	ws := dial(ctx, t, url, "aging")
	var readErr error
	for readErr == nil {
		_, _, readErr = ws.Read(ctx)
	}
	lived := time.Since(at)
	if status := websocket.CloseStatus(readErr); status != websocket.StatusGoingAway {
		t.Errorf("closed with %v, want going away", readErr)
	}
	if s := h.Stats(); s.Closed["max_age"] != 1 {
		t.Fatal(s.Closed)
	}
	if lived < opts.MaxAge*3/4 || lived > opts.MaxAge+time.Second {
		t.Errorf("lived %v with a max age of %v", lived, opts.MaxAge)
	}
}

func TestAPeerThatStopsAnsweringPingsIsDropped(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	h, err := New(quick)
	if err != nil {
		t.Fatal(err)
	}
	url, ended := start(t, h)

	answering := dial(ctx, t, url, "answering")
	go func() {
		for {
			if _, _, err := answering.Read(ctx); err != nil {
				return
			}
		}
	}()
	dial(ctx, t, url, "silent")
	select {
	case <-ended:
	case <-ctx.Done():
		t.Fatal("the silent peer's connection was kept")
	}
	time.Sleep(10 * quick.PingEvery)
	s := h.Stats()
	if s.PingTimeouts != 1 || len(s.Closed) != 1 || s.Closed["ping_timeout"] != 1 || s.PingErrors != 0 {
		t.Fatalf("close counts %v, timeouts %d, errors %d", s.Closed, s.PingTimeouts, s.PingErrors)
	}
	var pongs uint64
	for _, n := range s.PongSeconds.Counts {
		pongs += n
	}
	if pongs == 0 {
		t.Fatal("no ping observations for the responsive client")
	}
	if n := h.Count(); n != 1 {
		t.Errorf("%d connections held after the silent peer missed its pongs, want the answering one", n)
	}
}
