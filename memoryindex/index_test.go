package memoryindex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
)

func TestHybridSearch(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct{ Input, Model string }
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Model == "" {
			t.Error("invalid request")
		}
		switch input.Input {
		case "failure":
			w.WriteHeader(503)
		case "invalid":
			fmt.Fprint(w, `{"data":[{"embedding":[0,0]}]}`)
		case "build\n\nGo test":
			fmt.Fprint(w, `{"data":[{"embedding":[0,1]}]}`)
		default:
			fmt.Fprint(w, `{"data":[{"embedding":[3,0]}]}`)
		}
	}))
	defer server.Close()
	x, err := New(server.URL, "v1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	err = db.Update(ctx, func(tx store.Tx) error {
		for _, user := range []string{"u", "other", "off"} {
			if err := tx.EnsureUser(user, account.NewEnvironment("local", "local", nil)); err != nil {
				return err
			}
		}
		settings, err := tx.Settings("off")
		if err != nil {
			return err
		}
		settings.Memory = false
		if err = tx.SetSettings("off", settings); err != nil {
			return err
		}
		for _, v := range []struct{ id, user, scope, text string }{
			{"style", "u", "w", "极简设计"}, {"build", "u", "w", "Go test"}, {"secret", "u", "private", "secret"},
			{"foreign", "other", "w", "other"}, {"disabled", "off", "w", "disabled"},
		} {
			m := memory.Memory{ID: v.id, User: v.user, Topic: v.id, Text: v.text, Kind: memory.Fact, Place: memory.Local(v.scope), Status: memory.Active, Updated: now, Created: now}
			if err := tx.PutMemory(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := x.Refresh(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("expected 4 enabled notes indexed once, got %d", calls.Load())
	}
	read := func(q Query) ([]memory.Memory, memory.Semantic) {
		var ms []memory.Memory
		var scores memory.Semantic
		err := db.Read(ctx, func(r store.Reader) (err error) {
			ms, scores, err = q.Read(r, "u", memory.GlobalPlace, memory.Local("w"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return ms, scores
	}
	const query = "页面太花哨"
	ms, scores := read(x.Query(ctx, query))
	if len(ms) != 2 || len(scores) != 1 || scores["style"] != 1 {
		t.Fatalf("scope or cosine: %v %v", ms, scores)
	}
	if got := scores.Search(ms, query, 5); len(got) != 1 || got[0].ID != "style" {
		t.Fatalf("search: %+v", got)
	}
	if got := scores.Recall(ms, 800, query); len(got.Memories) != 1 || got.Memories[0].ID != "style" {
		t.Fatalf("recall: %+v", got)
	}
	if got := scores.Search(ms, "build", 5); len(got) != 1 || got[0].ID != "build" {
		t.Fatalf("lost exact ID: %+v", got)
	}
	for _, q := range []Query{x.Query(ctx, "failure"), x.Query(ctx, "invalid"), {model: "v2", vector: []float32{1, 0}}, {model: "v1", vector: []float32{1}}} {
		ms, scores := read(q)
		if len(scores) != 0 || len(scores.Search(ms, "Go test", 5)) != 1 {
			t.Fatal("lexical fallback failed")
		}
	}
	y, _ := New(server.URL, "v2")
	if err := y.Refresh(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, scores := read(x.Query(ctx, query)); len(scores) != 0 {
		t.Fatal("mixed model versions")
	}
	if _, scores := read(y.Query(ctx, query)); len(scores) != 1 {
		t.Fatal("missing rebuilt vector")
	}
}

func TestLocalEndpointOnly(t *testing.T) {
	for _, endpoint := range []string{"https://example.org/embeddings", "http://localhost.example", "http://127.0.0.1@evil.example"} {
		if _, err := New(endpoint, ""); err == nil {
			t.Fatalf("accepted %s", endpoint)
		}
	}
	var disabled *Index
	if q := disabled.Query(t.Context(), "query"); q.vector != nil {
		t.Fatal("disabled index queried")
	}
}

func TestBackgroundIndexNeverHoldsWriterDuringInference(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	db, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return
		}
		fmt.Fprint(w, `{"data":[{"embedding":[1]}]}`)
	}))
	defer server.Close()
	x, err := New(server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- x.Run(ctx, db) }()
	defer func() { cancel(); <-done }()
	now := time.Now().UTC()
	m := memory.Memory{ID: "n", User: "user", Place: memory.Local("w"), Topic: "fruit", Text: "apple", Kind: memory.Fact, Status: memory.Active, Created: now, Updated: now}
	if err := db.Update(ctx, func(tx store.Tx) error {
		if err := tx.EnsureUser("user", account.NewEnvironment("local", "local", nil)); err != nil {
			return err
		}
		return tx.PutMemory(m)
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker never picked up note")
	}
	writeCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if err := db.Update(writeCtx, func(tx store.Tx) error {
		edited, err := memory.Edit(m, "orange", now.Add(time.Second))
		if err != nil {
			return err
		}
		return tx.PutMemory(edited)
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		var rows []store.MemoryEmbedding
		if err := db.Read(ctx, func(r store.Reader) (err error) { rows, err = r.MemoryEmbeddings("user", "test"); return err }); err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("edit not reindexed")
}
