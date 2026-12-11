package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
)

func TestLimitsInput(t *testing.T) {
	cases := map[string]struct {
		limits Limits
		want   int
	}{
		"window less the answer":          {Limits{Context: 1000, Output: 100}, 900},
		"a cap below that room":           {Limits{Context: 1000, Output: 100, MaxInput: 500}, 500},
		"a cap the window is under":       {Limits{Context: 131072, Output: 16384, MaxInput: 130048}, 114688},
		"a long answer keeps a quarter":   {Limits{Context: 1048576, Output: 393216}, 786432},
		"an answer as long as the window": {Limits{Context: 1000, Output: 1000}, 750},
	}
	for name, c := range cases {
		if got := c.limits.Input(); got != c.want {
			t.Errorf("%s: Input() = %d, want %d", name, got, c.want)
		}
	}
}

func TestLimitsCheck(t *testing.T) {
	for _, l := range []Limits{{}, {Context: 100}, {Output: 100}, {Context: 1000, Output: 100, MaxInput: -1}} {
		if l.Check() == nil {
			t.Errorf("%+v passed", l)
		}
	}
	for _, l := range []Limits{{Context: 1000, Output: 100, MaxInput: 500}, {Context: 1000, Output: 1000}} {
		if err := l.Check(); err != nil {
			t.Error(err)
		}
	}
}

func TestLimitsAnswer(t *testing.T) {
	long := Limits{Context: 200_000, Output: 128_000}
	short := Limits{Context: 200_000, Output: 32_000}
	cases := []struct {
		limits Limits
		input  int
		want   int
	}{
		{long, 0, 128_000},
		{long, 100_000, 100_000},
		{long, 150_000, 50_000},
		{long, 190_000, 50_000},
		{short, 190_000, 32_000},
		{Limits{Context: 1000, Output: 1000}, 0, 1000},
	}
	for _, c := range cases {
		if got := c.limits.Answer(c.input); got != c.want {
			t.Errorf("%+v.Answer(%d) = %d, want %d", c.limits, c.input, got, c.want)
		}
	}
}

// llamaRefusal is the body llama.cpp answers with when the model wrote tool call
// arguments it cannot parse.
const llamaRefusal = `{"error":{"code":500,"message":"Failed to parse tool call arguments as JSON:\n [json.exception.parse_error.101] parse error at line 1, column 408: ... invalid string: missing closing quote","type":"server_error"}}`

// askFailedServer asks a fake server for a completion and returns the error the
// OpenAI SDK makes of its answer.
func askFailedServer(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if body != "" {
			_, _ = io.WriteString(w, body)
		}
	}))
	defer srv.Close()
	client := openai.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("key"),
		option.WithMaxRetries(0), option.WithHTTPClient(openAIHTTP))
	stream := client.Chat.Completions.NewStreaming(context.Background(), openai.ChatCompletionNewParams{
		Model:    "local",
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
	})
	defer stream.Close()
	for stream.Next() {
	}
	err := stream.Err()
	if err == nil {
		t.Fatalf("HTTP %d was read as a successful stream", status)
	}
	return err
}

func TestRequestFailureNamesTheServersReason(t *testing.T) {
	got := safeRequestError(askFailedServer(t, http.StatusInternalServerError, llamaRefusal)).Error()
	t.Log(got)
	if !strings.Contains(got, "500") {
		t.Errorf("the status is lost: %q", got)
	}
	if !strings.Contains(got, "tool call") || !strings.Contains(got, "not valid JSON") {
		t.Errorf("the refusal is not named plainly: %q", got)
	}
	if !strings.Contains(got, "Failed to parse tool call arguments") {
		t.Errorf("the server's own words are dropped: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Errorf("the message spans lines: %q", got)
	}
}

func TestRequestFailureWithoutABodyKeepsItsStatus(t *testing.T) {
	got := safeRequestError(askFailedServer(t, http.StatusInternalServerError, "")).Error()
	t.Log(got)
	if !strings.Contains(got, "HTTP 500") || !strings.Contains(got, "Internal Server Error") {
		t.Errorf("bodyless failure %q", got)
	}
}

func TestRequestFailureWithoutAStatusKeepsTheOldWording(t *testing.T) {
	// A transport that broke before a status came back is all the engine knows.
	got := safeRequestError(errors.New("unexpected end of JSON input")).Error()
	if want := "model request failed; check the selected connection and try again"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRequestFailureKeepsAStatusTheSdkCannotRead(t *testing.T) {
	// llama.cpp answers some refusals with a status and nothing else, or with
	// words that are not JSON; read plainly, the SDK turns either into a decode
	// error and the user is left with no status and no reason.
	cases := map[string]struct {
		body string
		want []string
	}{
		"nothing":      {"", []string{"HTTP 500", "Internal Server Error"}},
		"plain words":  {"prompt is too long", []string{"HTTP 500", "prompt is too long"}},
		"own envelope": {`{"message":"no slot available","code":500}`, []string{"HTTP 500", "no slot available"}},
	}
	for name, c := range cases {
		got := safeRequestError(askFailedServer(t, http.StatusInternalServerError, c.body)).Error()
		t.Logf("%s: %s", name, got)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q does not carry %q", name, got, want)
			}
		}
	}
}

func TestRequestFailureWithoutAMessageKeepsTheStatus(t *testing.T) {
	got := safeRequestError(askFailedServer(t, http.StatusInternalServerError, `{"error":{"code":500}}`)).Error()
	if want := "model request failed (HTTP 500); check the selected connection and model"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRequestFailureTrimsALongMessage(t *testing.T) {
	body := `{"error":{"code":400,"message":"` + strings.Repeat("x", 1000) + `"}}`
	got := safeRequestError(askFailedServer(t, http.StatusBadRequest, body)).Error()
	if want := "model request failed (HTTP 400): " + strings.Repeat("x", maxProviderMessage) + "…"; got != want {
		t.Errorf("%d characters, want %d: %q", len([]rune(got)), len([]rune(want)), got)
	}
}

func TestACancelledCallIsNotABrokenConnection(t *testing.T) {
	// A call the user or the turn ended comes back as the cancellation itself:
	// the conversation says it was interrupted, not that the connection is worth
	// checking.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": {Context: 200_000, Output: 8_000}})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := c.Chat(ctx, ChatRequest{Model: Model{Name: "local"}, Messages: []ChatMessage{{Role: RoleUser, Content: "hi"}}, ToolChoice: ToolChoiceAuto}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled call: %v", err)
	}
}

func TestRequestFailureSaysWhatTheServerSent(t *testing.T) {
	// A stream whose last line is not JSON reaches the engine as a decode error
	// with nothing in it; the end of what the server sent is the only account of
	// why.
	for name, body := range map[string]string{
		"an empty event": "data: \n\n",
		"an error event": "data: {\"error\":{\"message\":\"slot failed\"}}\n\n",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, body)
		}))
		c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": {Context: 200_000, Output: 8_000}})
		_, err := c.Chat(context.Background(), ChatRequest{Model: Model{Name: "local"}, Messages: []ChatMessage{{Role: RoleUser, Content: "hi"}}, ToolChoice: ToolChoiceAuto}, nil)
		srv.Close()
		if err == nil {
			t.Fatalf("%s: an answer with no choices was read as a response", name)
		}
		got := err.Error()
		t.Logf("%s: %s", name, got)
		if !strings.Contains(got, "the server sent: data:") || !strings.Contains(got, "byte") {
			t.Errorf("%s: %q does not carry what the server sent", name, got)
		}
	}
}
