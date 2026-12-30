package host

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/app"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/store"
)

// Exercise the same catalog, scheduler and HTTP client as a new deployment.
// A chat-only gateway may expose the upstream only on the first response.
func TestAutomaticGenerationBudget(t *testing.T) {
	type budget struct {
		Output   int             `json:"max_tokens"`
		Thinking json.RawMessage `json:"thinking_token_budget"`
		Effort   string          `json:"reasoning_effort"`
	}
	for _, tc := range []struct {
		name, listing, server string
		limits                llm.Limits
		first, next           int
	}{
		{"direct", `{"id":"m","owned_by":"splash","context_length":131072}`, "", llm.Limits{Context: 131072}, 32768, 32768},
		{"gateway", "", "Splash", llm.Limits{}, 8192, 32000},
		{"unknown", "", "", llm.Limits{}, 8192, 8192},
		{"explicit", "", "Splash", llm.Limits{Output: 8192}, 8192, 8192},
		{"smaller window", `{"id":"m","max_model_len":32768,"owned_by":"splash"}`, "", llm.Limits{}, 8192, 8192},
		{"reported cap", `{"id":"m","max_output_tokens":12000}`, "", llm.Limits{}, 12000, 12000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ctx, err := llm.WithReasoningEffort(ctx, "high")
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			requests := make(chan budget, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if tc.listing == "" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"data":[%s]}`, tc.listing)
					return
				}
				var body struct {
					budget
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Server", tc.server)
				w.Header().Set("Content-Type", "text/event-stream")
				reason, delta := "stop", `{"content":"done"}`
				if len(body.Messages) > 0 && strings.Contains(body.Messages[0].Content, "You are Ollupi") {
					n := calls.Add(1)
					if n == 1 {
						reason, delta = "length", `{"reasoning_content":"..."}`
					}
					if n <= 2 {
						requests <- body.budget
					}
				}
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s,\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", delta, reason)
			}))
			defer srv.Close()
			h, err := New(ctx, Config{Home: t.TempDir(), Name: "Ollupi", Sandboxes: thisMachine(t), Sandbox: "local"})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			catalog := []account.ModelProvider{{ID: "api", API: account.OpenAI, BaseURL: srv.URL + "/v1", Models: []account.ProviderModel{{Name: "m", Limits: tc.limits}}}}
			if err := h.App.SetCatalog(ctx, catalog); err != nil {
				t.Fatal(err)
			}
			stopped := make(chan error, 1)
			go func() { stopped <- h.Run(ctx) }()
			defer func() {
				cancel()
				if err := <-stopped; err != nil {
					t.Error(err)
				}
			}()
			if err := h.App.EnsureUser(ctx, "u"); err != nil {
				t.Fatal(err)
			}
			th, err := h.App.StartThread(ctx, "u", "", "", "test")
			if err != nil {
				t.Fatal(err)
			}
			ended := make(chan conversation.Ending, 1)
			sub := h.Store.Feed().Subscribe("u", func(e store.Event) {
				if e.Thread != th.ID || e.Change == nil {
					return
				}
				for _, turn := range e.Change.Turns {
					if turn.Ended != nil {
						ended <- *turn.Ended
					}
				}
			})
			defer sub.Close()
			if _, _, err := h.App.Send(ctx, "u", th.ID, app.Input{Text: "hello"}); err != nil {
				t.Fatal(err)
			}
			for i, want := range []int{tc.first, tc.next} {
				select {
				case got := <-requests:
					if got.Output != want || got.Thinking != nil || got.Effort != "high" {
						t.Errorf("request %d: got %+v want %+v", i, got, want)
					}
				case <-ctx.Done():
					t.Fatalf("request %d: %v", i, ctx.Err())
				}
			}
			select {
			case end := <-ended:
				if end.Status != conversation.Completed || calls.Load() != 2 {
					t.Fatalf("turn %+v calls %d", end, calls.Load())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
