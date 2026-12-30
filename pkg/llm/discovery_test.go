package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimitsDiscoveryConcurrent(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"data":[{"id":"bad","reasoning":true},{"id":"m","context_length":65536,"model_info":{"context_window":32768,"max_output_tokens":4096}}]}`)
	}))
	defer srv.Close()
	l := Limits{}.WithDefaults()
	c := NewOpenAI(srv.URL, "", 1, map[string]Limits{"m": l})
	var g sync.WaitGroup
	for range 10 {
		g.Go(func() {
			if got := ResolveLimits(t.Context(), c, "m", l); got.Context != 32768 || got.Output != 4096 {
				t.Errorf("resolved %+v", got)
			}
		})
	}
	g.Wait()
	if requests.Load() != 1 {
		t.Fatalf("requests %d", requests.Load())
	}
}

func TestLimitsDiscoveryCancellation(t *testing.T) {
	entered := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"m","max_output_tokens":1024}]}`)
	}))
	defer srv.Close()
	l := Limits{}.WithDefaults()
	c := NewOpenAI(srv.URL, "", 1, map[string]Limits{"m": l})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); ResolveLimits(ctx, c, "m", l) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no lookup")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lookup ignored cancellation")
	}
	if got := ResolveLimits(t.Context(), c, "m", l); got.Output != 1024 {
		t.Fatal("cancelled lookup stuck in cache")
	}
}

func TestDiscoveryDoesNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	srv := httptest.NewServer(http.RedirectHandler(target.URL, 302))
	defer srv.Close()
	l := Limits{}.WithDefaults()
	c := NewOpenAI(srv.URL, "test", 1, map[string]Limits{"m": l})
	if got := ResolveLimits(t.Context(), c, "m", l); got != l {
		t.Errorf("changed limits %+v", got)
	}
}

func TestSplashRespectsExplicitThinkingAndOutputLimit(t *testing.T) {
	fake := &fakeOpenAI{streams: [][]string{openAITurn(), openAITurn()}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[{"id":"m","owned_by":"splash","reasoning":{"thinks":true}}]}`)
			return
		}
		fake.ServeHTTP(w, r)
	}))
	defer srv.Close()
	l := Limits{}.WithDefaults()
	c := NewOpenAI(srv.URL, "test", 1, map[string]Limits{"m": l})
	ResolveLimits(t.Context(), c, "m", l)
	for i, thinking := range []bool{false, true} {
		req := ChatRequest{Model: Model{Name: "m", Thinking: &thinking}, Messages: []ChatMessage{{Role: RoleUser, Content: "test"}}, OutputLimit: 512}
		resp, err := c.Chat(t.Context(), req, nil)
		if err != nil || resp.RequestedOutput != 512 {
			t.Fatalf("%v %+v", err, resp)
		}
		got, sent := fake.bodies[i]["thinking_token_budget"]
		if sent || fake.bodies[i]["enable_thinking"] != thinking || fake.bodies[i]["max_tokens"] != float64(512) {
			t.Fatalf("thinking %t budget %v", thinking, got)
		}
	}
}
