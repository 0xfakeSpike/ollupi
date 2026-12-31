// Package memoryindex builds a disposable, local semantic index over saved notes.
package memoryindex

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
)

const DefaultModel = "Qwen3-Embedding-0.6B-Q8_0"

type Index struct {
	url, model string
	client     *http.Client

	// Only one backfill advances the cursor. Foreground queries never wait on it.
	refreshing  chan struct{}
	resumeAfter string
}

// New accepts a loopback OpenAI-compatible /v1/embeddings endpoint only.
// No proxy, redirect or chat provider receives user notes.
func New(endpoint, model string) (*Index, error) {
	if endpoint == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.User != nil {
		return nil, errors.New("memory index: expected an HTTP loopback IP URL")
	}
	if model == "" {
		model = DefaultModel
	}
	return &Index{url: endpoint, model: model, refreshing: make(chan struct{}, 1), client: &http.Client{
		Transport:     &http.Transport{MaxConnsPerHost: 4, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

var errRejectedInput = errors.New("embedding input rejected")

func (x *Index) embed(ctx context.Context, text string, timeout time.Duration) ([]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Bound long tool-derived notes and requests before tokenization.
	r := []rune(text)
	body, err := json.Marshal(map[string]string{"model": x.model, "input": string(r[:min(1024, len(r))])})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, x.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := x.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("%w: status %d", errRejectedInput, res.StatusCode)
	default:
		return nil, fmt.Errorf("embedding status %d", res.StatusCode)
	}
	var response struct {
		Model string
		Data  []struct{ Embedding []float32 }
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&response) != nil || len(response.Data) != 1 {
		return nil, errors.New("invalid embedding response")
	}
	if response.Model != "" && response.Model != x.model {
		return nil, errors.New("embedding model mismatch")
	}
	v := response.Data[0].Embedding
	var norm float64
	for _, f := range v {
		norm += float64(f) * float64(f)
	}
	if norm == 0 || len(v) > 16384 {
		return nil, errors.New("invalid embedding vector")
	}
	norm = math.Sqrt(norm)
	for i, f := range v {
		v[i] = float32(float64(f) / norm)
	}
	return v, nil
}

// Refresh embeds only missing notes. No read or write transaction spans inference.
func (x *Index) Refresh(ctx context.Context, st store.Store) error {
	select {
	case x.refreshing <- struct{}{}:
		defer func() { <-x.refreshing }()
	case <-ctx.Done():
		return ctx.Err()
	}

	// Resume past an outage, then wrap once to retry the skipped prefix.
	start := x.resumeAfter
	after := start
	wrapped := false
	var failed error
	consecutive := 0
	for {
		// Fetch only the next eligible note. Earlier inference can take seconds,
		// during which a user can edit, forget or disable the remaining notes.
		var next []memory.Memory
		err := st.Read(ctx, func(r store.Reader) (err error) {
			next, err = r.MissingEmbeddings(x.model, after, 1)
			return err
		})
		if err != nil {
			return err
		}
		if len(next) == 0 && start != "" && !wrapped {
			after, wrapped = "", true
			continue
		}
		if len(next) == 0 || (wrapped && next[0].ID > start) {
			x.resumeAfter = ""
			return failed
		}
		m := next[0]
		after = m.ID
		text := strings.TrimSpace(strings.Join([]string{m.Topic, m.AppliesTo, m.Text}, "\n"))
		v, err := x.embed(ctx, text, 5*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed = err
			if errors.Is(err, errRejectedInput) {
				consecutive = 0
				continue
			}
			consecutive++
			if consecutive >= 3 {
				x.resumeAfter = after
				return err
			}
			continue
		}
		consecutive = 0
		data := make([]byte, 4*len(v))
		for i, f := range v {
			binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(f))
		}
		if err := st.Update(ctx, func(tx store.Tx) error { return tx.PutMemoryEmbedding(m, x.model, data) }); err != nil {
			return err
		}
	}
}

func (x *Index) Run(ctx context.Context, st store.Store) error {
	wake := make(chan struct{}, 1)
	sub := st.Feed().SubscribeAll(func(e store.Event) {
		if e.Owned != nil && (e.Owned.Memory != nil || e.Owned.Settings != nil) {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	defer sub.Close()
	defer x.client.CloseIdleConnections()
	for {
		var retry <-chan time.Time
		if err := x.Refresh(ctx, st); err != nil && ctx.Err() == nil {
			slog.Warn("memory index unavailable, retrying in one minute")
			retry = time.After(time.Minute)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-retry:
		}
	}
}

type Query struct {
	model  string
	vector []float32
}

// Query runs before the authoritative read. Missing or slow embeddings leave
// the original lexical path intact.
func (x *Index) Query(ctx context.Context, text string) Query {
	if x == nil || strings.TrimSpace(text) == "" {
		return Query{}
	}
	v, err := x.embed(ctx, text, 350*time.Millisecond)
	if err != nil {
		return Query{}
	}
	return Query{x.model, v}
}

func (q Query) Read(r store.Reader, user string, places ...memory.Place) ([]memory.Memory, memory.Semantic, error) {
	notes, err := r.Memories(user, places...)
	if err != nil || len(q.vector) == 0 || len(notes) == 0 {
		return notes, nil, err
	}
	rows, err := r.MemoryEmbeddings(user, q.model, places...)
	if err != nil {
		return notes, nil, nil
	}
	scores := memory.Semantic{}
	for _, row := range rows {
		if len(row.Vector) != 4*len(q.vector) {
			continue
		}
		var sim float64
		for i, f := range q.vector {
			sim += float64(f) * float64(math.Float32frombits(binary.LittleEndian.Uint32(row.Vector[4*i:])))
		}
		if sim >= 0.60 && sim <= 1.00001 {
			scores[row.MemoryID] = sim
		}
	}
	return notes, scores, nil
}
