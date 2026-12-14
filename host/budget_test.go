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

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/store"
)

// Exercise the same catalog, scheduler and HTTP client as a new deployment.
// A chat-only gateway may expose the upstream only on the first response.
func TestAutomaticGenerationBudget(t *testing.T) {
	type budget struct {
		Output   int `json:"max_tokens"`
		Thinking int `json:"thinking_token_budget"`
	}
	for _, tc := range []struct {
		name, listing, server string
		limits                llm.Limits
		first, next           budget
	}{
		{"direct", `{"id":"m","owned_by":"splash","context_length":131072}`, "", llm.Limits{Context: 131072}, budget{32768, 24576}, budget{32768, 16384}},
		{"gateway", "", "Splash", llm.Limits{}, budget{8192, 0}, budget{32000, 16000}},
		{"unknown", "", "", llm.Limits{}, budget{8192, 0}, budget{8192, 0}},
		{"explicit", "", "Splash", llm.Limits{Output: 8192}, budget{8192, 0}, budget{8192, 4096}},
		{"smaller window", `{"id":"m","max_model_len":32768,"owned_by":"splash"}`, "", llm.Limits{}, budget{8192, 6144}, budget{8192, 4096}},
		{"reported cap", `{"id":"m","max_output_tokens":12000}`, "", llm.Limits{}, budget{12000, 0}, budget{12000, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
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
			for i, want := range []budget{tc.first, tc.next} {
				select {
				case got := <-requests:
					if got != want {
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
