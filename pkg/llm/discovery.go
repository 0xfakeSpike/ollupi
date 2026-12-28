package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ResolveLimits lets the runner size the prompt before sending it. Clients
// without model metadata keep the catalog's limits.
func ResolveLimits(ctx context.Context, c Client, model string, declared Limits) Limits {
	if d, ok := c.(interface {
		ResolveLimits(context.Context, string, Limits) Limits
	}); ok {
		return d.ResolveLimits(ctx, model, declared)
	}
	return declared.WithDefaults()
}

type reportedLimits struct {
	Window int `json:"context_window"`
	Input  int `json:"max_input_tokens"`
	Output int `json:"max_output_tokens"`
}

// InlineTools is opt-in. Do not send vendor extensions based on a model name.
func InlineTools(c Client, model string) bool {
	d, ok := c.(interface{ InlineTools(string) bool })
	return ok && d.InlineTools(model)
}

func (c *OpenAI) InlineTools(model string) bool {
	info := c.discovery.info(model)
	return strings.EqualFold(info.Owner, "splash") && info.LaterTools == "in_place"
}

type modelInfo struct {
	LaterTools string `json:"later_tools"`
	reportedLimits
	Nested   reportedLimits `json:"model_info"`
	ID       string         `json:"id"`
	Owner    string         `json:"owned_by"`
	Context  int            `json:"context_length"`
	MaxModel int            `json:"max_model_len"`
	Meta     struct {
		Context int `json:"n_ctx"`
	} `json:"meta"`
	Reasoning struct {
		Thinks *bool `json:"thinks"`
	} `json:"reasoning"`
}

func (m modelInfo) fit(l Limits) Limits {
	l.Context = l.WithDefaults().Context
	for _, n := range []int{m.Window, m.Nested.Window, m.Context, m.MaxModel, m.Meta.Context} {
		if n > 0 {
			l.Context = min(l.Context, n)
		}
	}
	for _, n := range []int{m.Input, m.Nested.Input} {
		if n > 0 && (l.MaxInput == 0 || n < l.MaxInput) {
			l.MaxInput = n
		}
	}
	if l.Output == 0 && (m.Output > 0 || m.Nested.Output > 0 || strings.EqualFold(m.Owner, "splash")) {
		l.Output = max(1, min(32_768, l.Context/4))
	}
	l = l.WithDefaults()
	for _, n := range []int{m.Output, m.Nested.Output} {
		if n > 0 {
			l.Output = min(l.Output, n)
		}
	}
	l.Output = min(l.Output, l.Context)
	return l
}

// One bounded, optional model listing per connection. No prompt, redirects,
// generation or SDK retries. Never infer vendor extensions from model names.
type discovery struct {
	base, key string
	mu        sync.Mutex
	ready     chan struct{}
	models    map[string]modelInfo
}

func (c *OpenAI) ResolveLimits(ctx context.Context, model string, l Limits) Limits {
	d := c.discovery
	if d.base == "" {
		return l.WithDefaults()
	}
	d.mu.Lock()
	if ready := d.ready; ready != nil {
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return l.WithDefaults()
		case <-ready:
			return d.info(model).fit(l)
		}
	}
	d.ready = make(chan struct{})
	d.mu.Unlock()
	models := d.list(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	close(d.ready)
	if ctx.Err() != nil {
		d.ready = nil
		return l.WithDefaults()
	}
	for _, m := range models {
		if _, ok := c.limits[m.ID]; ok {
			d.models[m.ID] = m
		}
	}
	return d.models[model].fit(l)
}

func (d *discovery) list(ctx context.Context) []modelInfo {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.base, nil)
	if err != nil || req.URL.Host == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil
	}
	if req.URL.Path == "" {
		req.URL.Path = "/"
	}
	req.URL = req.URL.JoinPath("models")
	if d.key != "" {
		req.Header.Set("Authorization", "Bearer "+d.key)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var list struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&list) != nil {
		return nil
	}
	// Providers may list unrelated models with different metadata formats.
	var out []modelInfo
	for _, raw := range list.Data {
		var m modelInfo
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
	return out
}

func (d *discovery) info(model string) modelInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.models[model]
}

// Some gateways expose only chat completions. A successful stream can still
// identify the server for later calls, including an immediate recovery.
func (d *discovery) observe(model, server string) {
	if !strings.EqualFold(server, "Splash") {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.models[model]
	if m.Owner == "" {
		m.ID, m.Owner = model, "splash"
		d.models[model] = m
	}
}

func (m modelInfo) thinkingBudget(req ChatRequest, output int) int {
	if !strings.EqualFold(m.Owner, "splash") || !req.Model.thinkingOn() || (m.Reasoning.Thinks != nil && !*m.Reasoning.Thinks) {
		return 0
	}
	// Leave at least a quarter for a complete answer or tool arguments.
	// After a reasoning-only cut, give visible output half the next request.
	if req.ReasoningCut {
		return output / 2
	}
	return output - (output+3)/4
}
