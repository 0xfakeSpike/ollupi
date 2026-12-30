package run

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ollupi/ollupi/pkg/llm"
)

// Drive the actual stream, prompt window, SQLite replay and second request.
// A chat-only relay can identify the upstream only after the first response.
func TestGenerationBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, server string
		output, input          int
	}{
		{"listed", `{"id":"m","owned_by":"splash","context_length":32768,"max_output_tokens":4096,"reasoning":{"thinks":true}}`, "", 4096, 28672},
		{"explicit ceiling", `{"id":"m","owned_by":"splash","max_model_len":65536,"max_output_tokens":50000,"max_input_tokens":30000}`, "", 8000, 30000},
		{"chat only", "", "Splash", 8000, 192000},
		{"server with partial metadata", `{"id":"m","context_length":32768,"max_output_tokens":4096}`, "Splash", 4096, 28672},
		{"not supported", `{"id":"m","owned_by":"other","reasoning":{"thinks":true},"meta":{"n_ctx":32768}}`, "", 8000, 24768},
		{"reasoning disabled", `{"id":"m","owned_by":"splash","reasoning":{"thinks":false}}`, "Splash", 8000, 192000},
		{"other model", `{"id":"other","owned_by":"splash","max_output_tokens":1024}`, "", 8000, 192000},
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
					Max      int             `json:"max_tokens"`
					Think    json.RawMessage `json:"thinking_token_budget"`
					Effort   json.RawMessage `json:"reasoning_effort"`
					Enabled  json.RawMessage `json:"enable_thinking"`
					Messages []struct {
						Content   string `json:"content"`
						Reasoning string `json:"reasoning_content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				n := calls.Add(1)
				if body.Max != tc.output || body.Think != nil || body.Effort != nil || body.Enabled != nil {
					t.Errorf("request %d: max %d (want %d), budget %s, effort %s, enabled %s", n, body.Max, tc.output, body.Think, body.Effort, body.Enabled)
				}
				for _, msg := range body.Messages {
					if strings.Contains(msg.Content, "tokens or fewer") || strings.Contains(msg.Content, "further retries") || msg.Reasoning != "" || strings.Contains(msg.Content, "discarded-thinking-fragment") {
						t.Errorf("unexpected budget hint or reasoning replay on request %d", n)
					}
				}
				if tc.server != "" {
					w.Header().Set("Server", tc.server)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"reasoning_content":"discarded-thinking-fragment"},"finish_reason":"length"}],"usage":{"completion_tokens":42,"completion_tokens_details":{"reasoning_tokens":42}}}`+"\n\n")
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
			if lists.Load() != 1 || calls.Load() != 2 || len(v.Responses) != 2 || v.Responses[0].Stats.BudgetTokens != tc.input || v.Items[len(v.Items)-1].Text != "done" {
				t.Fatalf("listings %d, calls %d, responses %+v", lists.Load(), calls.Load(), v.Responses)
			}
			if cut := v.Responses[0].Truncated; cut == nil || cut.RequestedOutput != tc.output || cut.RequestedThinking != 0 || cut.ReasoningTokens != 42 || cut.Kind != "reasoning" {
				t.Fatalf("incorrect truncation record: %+v", cut)
			}
		})
	}
}
