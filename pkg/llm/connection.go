package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/openai/openai-go"
	"google.golang.org/genai"
)

const (
	defaultCalls = 4
	retries      = 8
)

var httpClient = &http.Client{Transport: idleTransport{base: http.DefaultTransport, idle: idleTimeout}}

// openAIHTTP is what OpenAI-compatible servers are reached through: their error
// bodies are read as an envelope, and a server that sends nothing, or something
// that is not JSON, would otherwise reach the user as a JSON decode error with
// no status at all.
var openAIHTTP = &http.Client{Transport: errorBody{base: idleTransport{base: http.DefaultTransport, idle: idleTimeout}}}

// errorBodyLimit bounds the part of a failed answer that is kept as the
// server's words.
const errorBodyLimit = 4096

type errorBody struct{ base http.RoundTripper }

func (t errorBody) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err != nil || res.StatusCode < 400 {
		return res, err
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, errorBodyLimit))
	res.Body.Close()
	if readErr != nil {
		body = nil
	}
	said := strings.TrimSpace(string(body))
	envelope := body
	if !enveloped(body) {
		// A JSON body with no envelope still often names its reason.
		var named struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &named) == nil && named.Message != "" {
			said = named.Message
		}
		if said == "" {
			said = http.StatusText(res.StatusCode)
		}
		if envelope, err = json.Marshal(map[string]map[string]any{"error": {
			"code": res.StatusCode, "message": said, "type": "server_error",
		}}); err != nil {
			return res, nil
		}
	}
	res.Body = io.NopCloser(bytes.NewReader(envelope))
	res.ContentLength = int64(len(envelope))
	res.Header.Set("Content-Type", "application/json")
	return res, nil
}

// enveloped says whether the body is the error envelope the SDK reads: anything
// else it turns into a decode error, which loses the status.
func enveloped(body []byte) bool {
	var probe struct {
		Error json.RawMessage `json:"error"`
	}
	return json.Unmarshal(body, &probe) == nil && len(probe.Error) > 0
}

type connection struct {
	limits map[string]Limits
	calls  chan struct{}
}

func newConnection(calls int, limits map[string]Limits) connection {
	if calls <= 0 {
		calls = defaultCalls
	}
	return connection{limits: maps.Clone(limits), calls: make(chan struct{}, calls)}
}

func (c connection) Limits(model string) (Limits, error) {
	l, ok := c.limits[model]
	if !ok {
		return Limits{}, fmt.Errorf("llm: the context limits of model %q are not declared; declare them on its connection", model)
	}
	if err := l.Check(); err != nil {
		return Limits{}, fmt.Errorf("llm: limits of model %q: %w", model, err)
	}
	return l, nil
}

func (c connection) begin(ctx context.Context, req ChatRequest) (int, func(), error) {
	limits, err := c.Limits(req.Model.Name)
	if err != nil {
		return 0, nil, err
	}
	release, err := c.acquire(ctx)
	if err != nil {
		return 0, nil, err
	}
	return limits.Answer(req.InputTokens), release, nil
}

func (c connection) acquire(ctx context.Context) (func(), error) {
	select {
	case c.calls <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return func() { <-c.calls }, nil
}

// maxProviderMessage bounds the provider's own words, which can be a whole
// body, so that one bad request does not fill the user's screen.
const maxProviderMessage = 300

func safeRequestError(err error) error {
	// The message returned below is the same for every transport failure, so the
	// error as it arrived is kept here: it is the only record of what broke.
	slog.Warn("llm: the model request failed", "err", err)
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, errIdle) {
		return errIdle
	}
	var openaiErr *openai.Error
	var anthropicErr *anthropic.Error
	var geminiErr genai.APIError
	status, said := 0, ""
	switch {
	case errors.As(err, &openaiErr):
		status, said = openaiErr.StatusCode, openaiErr.Message
	case errors.As(err, &anthropicErr):
		status, said = anthropicErr.StatusCode, anthropicEnvelope(anthropicErr)
	case errors.As(err, &geminiErr):
		status, said = geminiErr.Code, geminiErr.Message
	}
	if status != 0 {
		said = oneLine(said)
		if toolCallText, ok := badToolCall(said); ok {
			return fmt.Errorf("model request failed (HTTP %d): %s (the server said: %s)", status, toolCallText, said)
		}
		if said == "" {
			return fmt.Errorf("model request failed (HTTP %d); check the selected connection and model", status)
		}
		return fmt.Errorf("model request failed (HTTP %d): %s", status, said)
	}
	return fmt.Errorf("model request failed; check the selected connection and try again")
}

// oneLine collapses the provider's message onto one line of at most
// maxProviderMessage characters, so that it reads as the tail of the returned
// error rather than as a body pasted into it.
func oneLine(said string) string {
	said = strings.Join(strings.Fields(said), " ")
	runes := []rune(said)
	if len(runes) <= maxProviderMessage {
		return said
	}
	return string(runes[:maxProviderMessage]) + "…"
}

// badToolCall names the one refusal a user meets often enough to deserve plain
// words instead of the server's JSON exception: the model wrote tool call
// arguments that are not valid JSON, which llama.cpp answers with a 500.
func badToolCall(said string) (string, bool) {
	if !strings.Contains(strings.ToLower(said), "failed to parse tool call arguments") {
		return "", false
	}
	return "the model wrote a tool call whose arguments are not valid JSON; " +
		"the server refused it — retrying usually works, and shorter commands help", true
}

// anthropicEnvelope reads the message of an Anthropic error body: that SDK's
// error keeps the response body instead of a message field.
func anthropicEnvelope(err *anthropic.Error) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(err.RawJSON()), &body) != nil {
		return ""
	}
	return body.Error.Message
}
