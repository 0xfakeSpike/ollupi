package local

import (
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

func TestRetrievalBoundaries(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"data":[{"embedding":[1,0]}]}`)
	}))
	defer endpoint.Close()
	t.Setenv("OLLUPI_MEMORY_EMBEDDING_URL", endpoint.URL)
	home := t.TempDir()
	st, err := sqlite.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, home)
	now := time.Now().UTC()
	err = st.Update(ctx, func(tx store.Tx) error {
		for _, u := range []string{"u", "other"} {
			if err := tx.EnsureUser(u, account.NewEnvironment("local", "local", nil)); err != nil {
				return err
			}
		}
		for _, n := range []struct{ user, workspace, id string }{
			{"u", "w", "release"}, {"u", "private", "secret"}, {"other", "w", "foreign"},
		} {
			m := memory.Memory{User: n.user, ID: n.id, Place: memory.Local(n.workspace), Topic: n.id,
				Kind: memory.Fact, Status: memory.Active, Text: "overseas customers", Created: now, Updated: now}
			if err := tx.PutMemory(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.index.Refresh(ctx, st); err != nil {
		t.Fatal(err)
	}
	req := memory.SearchRequest{User: "u", Workspace: "w", Query: "buyers", Limit: 10}
	got, err := s.Recall(ctx, memory.RecallRequest{User: req.User, Workspace: req.Workspace, Query: req.Query, TokenBudget: 800})
	if err != nil || len(got.Memories) != 1 || got.Memories[0].ID != "release" {
		t.Fatalf("recall: %v %v", got, err)
	}
	checkSearch := func(want string) {
		t.Helper()
		notes, err := s.Search(ctx, req)
		if err != nil || len(notes) != 1 || notes[0].ID != want {
			t.Fatalf("search: %v %v", notes, err)
		}
	}
	checkSearch("release")
	req.Workspace = ""
	if notes, err := s.Search(ctx, req); err != nil || len(notes) != 0 {
		t.Fatalf("empty agent workspace leaked: %v %v", notes, err)
	}
	library := func(count int) {
		t.Helper()
		read, err := s.PrepareLibrarySearch(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Read(ctx, func(r store.Reader) error {
			notes, err := read(r)
			if len(notes) != count {
				return fmt.Errorf("got %d library results, want %d", len(notes), count)
			}
			for _, n := range notes {
				if n.User != "u" {
					return fmt.Errorf("wrong user")
				}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	library(2)
	req.Workspace = "w"
	library(1)
	if err := st.Update(ctx, func(tx store.Tx) error {
		settings, err := tx.Settings("u")
		if err != nil {
			return err
		}
		settings.Memory = false
		return tx.SetSettings("u", settings)
	}); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	library(0)
	req.Query = "overseas"
	library(1)
	if calls.Load() != before {
		t.Fatal("library queried endpoint while memory was off")
	}
	endpoint.Close()
	req.User = "other"
	checkSearch("foreign")
}
