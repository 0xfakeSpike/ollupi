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
	"sync"
	"sync/atomic"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/openai/openai-go"
	"google.golang.org/genai"
)

const (
	DefaultCalls = 4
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

// capture keeps the end of what a server sent, so that an answer the client
// could not read is named rather than guessed at: an empty body and a body that
// is not JSON both arrive as a decode error with nothing in it.
type capture struct {
	mu      sync.Mutex
	body    []byte
	arrived bool
	limit   int
}

type captureKey struct{}

func withCapture(ctx context.Context, c *capture) context.Context {
	return context.WithValue(ctx, captureKey{}, c)
}

func captureOf(ctx context.Context) *capture {
	c, _ := ctx.Value(captureKey{}).(*capture)
	return c
}

func (c *capture) more(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.body = append(c.body, p...)
	if len(c.body) > c.limit {
		c.body = c.body[len(c.body)-c.limit:]
	}
}

func (c *capture) answered() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.arrived = true
}

// note is what the error says about what the server sent: nothing when it never
// answered, the end of its words otherwise.
func (c *capture) note() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.arrived:
		return ""
	case len(c.body) == 0:
		return "the server sent no body"
	}
	return "the server sent: " + oneLine(string(c.body))
}

// report is the note with the two facts that say whether a cutoff was a clock:
// how many bytes came, and how long the call had been waiting when it ended.
func (c *capture) report(elapsed time.Duration) string {
	c.mu.Lock()
	sent, arrived := len(c.body), c.arrived
	c.mu.Unlock()
	noun := "bytes"
	if sent == 1 {
		noun = "byte"
	}
	switch {
	case !arrived:
		return ""
	case sent == 0:
		return fmt.Sprintf("the server sent no body (after %s)", elapsed.Round(time.Second))
	}
	return fmt.Sprintf("the server sent: %s (%d %s, after %s)", oneLine(string(c.body)), sent, noun, elapsed.Round(time.Second))
}

type recorded struct {
	io.ReadCloser
	c *capture
}

func (r *recorded) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.c.more(p[:n])
	}
	return n, err
}

func (t errorBody) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err != nil {
		return res, err
	}
	c := captureOf(r.Context())
	if c != nil {
		c.answered()
	}
	if res.StatusCode < 400 {
		return res, t.record(res, c)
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
	return res, t.record(res, c)
}

// record keeps the body a reader sees, when a capture asked for it.
func (t errorBody) record(res *http.Response, c *capture) error {
	if c == nil {
		return nil
	}
	res.Body = &recorded{ReadCloser: res.Body, c: c}
	return nil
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
	discovery *discovery
	limits    map[string]Limits
	calls     *CallSlots
}

func newConnection(calls int, limits map[string]Limits) connection {
	return connection{limits: maps.Clone(limits), calls: NewCallSlots(calls)}
}

func (c connection) Limits(model string) (Limits, error) {
	l, ok := c.limits[model]
	if !ok {
		return Limits{}, fmt.Errorf("llm: the context limits of model %q are not declared; declare them on its connection", model)
	}
	if c.discovery != nil {
		l = c.discovery.info(model).fit(l)
	} else {
		l = l.WithDefaults()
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
	return limits.outputFor(req), release, nil
}

func (limits Limits) outputFor(req ChatRequest) int {
	tokens := limits.Answer(req.InputTokens)
	if req.OutputLimit > 0 {
		tokens = min(tokens, req.OutputLimit)
	}
	return tokens
}

// CallSlots shares a connection limit between direct callers and the scheduler.
// A full connection registers one wake-up per interested scheduler.
type CallSlots struct {
	permits chan struct{}
	mu      sync.Mutex
	waiting map[chan<- struct{}]struct{}
}

func NewCallSlots(n int) *CallSlots {
	if n <= 0 {
		n = DefaultCalls
	}
	return &CallSlots{permits: make(chan struct{}, n)}
}

func (s *CallSlots) release() {
	s.mu.Lock()
	<-s.permits
	for ch := range s.waiting {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	clear(s.waiting)
	s.mu.Unlock()
}

func (c connection) callSlots() *CallSlots { return c.calls }

type reservationKey struct{}
type reservation struct {
	slots *CallSlots
	used  atomic.Bool
}

// SlotsFor identifies the capacity shared by a client and direct calls.
func SlotsFor(client Client, fallback *CallSlots) *CallSlots {
	if c, ok := client.(interface{ callSlots() *CallSlots }); ok {
		return c.callSlots()
	}
	return fallback
}

// TryReserve returns a nil release when the scheduler should retry on wake.
func (slots *CallSlots) TryReserve(ctx context.Context, wake chan<- struct{}) (context.Context, func(), error) {
	if slots == nil {
		return ctx, nil, errors.New("llm: no call slots")
	}
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	slots.mu.Lock()
	defer slots.mu.Unlock()
	select {
	case slots.permits <- struct{}{}:
		r := &reservation{slots: slots}
		return context.WithValue(ctx, reservationKey{}, r), func() { r.used.Store(true); slots.release() }, nil
	default:
		if wake == nil {
			return ctx, nil, nil
		}
		if slots.waiting == nil {
			slots.waiting = make(map[chan<- struct{}]struct{})
		}
		slots.waiting[wake] = struct{}{}
		return ctx, nil, nil
	}
}

func (c connection) acquire(ctx context.Context) (func(), error) {
	if reserved, ok := ctx.Value(reservationKey{}).(*reservation); ok && reserved.slots == c.calls && reserved.used.CompareAndSwap(false, true) {
		return func() {}, nil
	}
	select {
	case c.calls.permits <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.calls.release, nil
}

// maxProviderMessage bounds the provider's own words, which can be a whole
// body, so that one bad request does not fill the user's screen.
const maxProviderMessage = 300

func safeRequestError(err error) error { return requestError(err, "") }

// requestError is safeRequestError with what the server sent kept: when the
// client could not read the answer, its last bytes are the only account of why.
func requestError(err error, note string) error {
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
			return fmt.Errorf("model request failed (HTTP %d)%s; check the selected connection and model", status, and(note))
		}
		return fmt.Errorf("model request failed (HTTP %d): %s", status, said)
	}
	return fmt.Errorf("model request failed%s; check the selected connection and try again", and(note))
}

// and adds what the server sent to an error that has nothing else to say.
func and(note string) string {
	if note == "" {
		return ""
	}
	return " — " + note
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
