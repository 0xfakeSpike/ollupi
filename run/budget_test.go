package run

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

// Drive the actual stream, prompt window, SQLite replay and second request.
// A chat-only relay can identify the upstream only after the first response.
func TestGenerationBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, server       string
		output, first, second, input int
	}{
		{"listed", `{"id":"m","owned_by":"splash","context_length":32768,"max_output_tokens":4096,"reasoning":{"thinks":true}}`, "", 4096, 3072, 2048, 28672},
		{"explicit ceiling", `{"id":"m","owned_by":"splash","max_model_len":65536,"max_output_tokens":50000,"max_input_tokens":30000}`, "", 8000, 6000, 4000, 30000},
		{"chat only", "", "Splash", 8000, 0, 4000, 192000},
		{"server with partial metadata", `{"id":"m","context_length":32768,"max_output_tokens":4096}`, "Splash", 4096, 0, 2048, 28672},
		{"not supported", `{"id":"m","owned_by":"other","reasoning":{"thinks":true},"meta":{"n_ctx":32768}}`, "", 8000, 0, 0, 24768},
		{"reasoning disabled", `{"id":"m","owned_by":"splash","reasoning":{"thinks":false}}`, "Splash", 8000, 0, 0, 192000},
		{"other model", `{"id":"other","owned_by":"splash","max_output_tokens":1024}`, "", 8000, 0, 0, 192000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, nil)
			var lists, calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test" {
					t.Error("missing credentials")
				}
				if r.Method == "GET" && r.URL.Path == "/v1/models" {
					lists.Add(1)
					if tc.metadata == "" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprintf(w, `{"data":[%s]}`, tc.metadata)
					return
				}
				if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
					t.Error("unexpected request")
					http.NotFound(w, r)
					return
				}
				var body struct {
					Max      int  `json:"max_tokens"`
					Think    *int `json:"thinking_token_budget"`
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				n := calls.Add(1)
				want := tc.first
				if n == 2 {
					want = tc.second
				}
				if body.Max != tc.output || (want == 0) != (body.Think == nil) || body.Think != nil && *body.Think != want {
					t.Errorf("request %d max %d thinking %v, want %d/%d", n, body.Max, body.Think, tc.output, want)
				}
				plan := fmt.Sprintf("in %d tokens or fewer", tc.output*3/4)
				if len(body.Messages) == 0 || !strings.Contains(body.Messages[0].Content, plan) {
					t.Error("missing budget guidance")
				}
				if tc.server != "" {
					w.Header().Set("Server", tc.server)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"reasoning_content":"private"},"finish_reason":"length"}]}`+"\n\n")
				} else {
					fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			f.r.models = provider{llm.NewOpenAI(srv.URL+"/v1/", "test", 1, map[string]llm.Limits{"m": limits})}
			f.ask("th", "go")
			f.run("th")
			v := f.view("th")
			if lists.Load() != 1 || calls.Load() != 2 || len(v.Responses) != 2 || v.Responses[0].Stats.BudgetTokens != tc.input || v.Responses[0].Truncated == nil || v.Responses[0].Truncated.RequestedThinking != tc.first || v.Items[len(v.Items)-1].Text != "done" {
				t.Fatalf("listings %d, calls %d, responses %+v", lists.Load(), calls.Load(), v.Responses)
			}
		})
	}
}
