package memoryindex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
)

func backfillStore(t *testing.T) store.Store {
	t.Helper()
	db, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now().UTC()
	err = db.Update(t.Context(), func(tx store.Tx) error {
		for _, user := range []string{"a", "b"} {
			if err := tx.EnsureUser(user, account.NewEnvironment("local", "local", nil)); err != nil {
				return err
			}
		}
		for _, id := range []string{"a1", "a2", "a3", "b4"} {
			m := memory.Memory{ID: id, User: id[:1], Place: memory.Local("w"), Topic: id, Text: "note",
				Kind: memory.Fact, Status: memory.Active, Created: now, Updated: now}
			if err := tx.PutMemory(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRefreshRechecksNextNote(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   []string
	}{
		{"disable", []string{"a1 note", "b4 note"}},
		{"forget", []string{"a1 note", "a3 note", "b4 note"}},
		{"edit", []string{"a1 note", "a2 edited", "a3 note", "b4 note"}},
	} {
		t.Run(tc.change, func(t *testing.T) {
			ctx, db := t.Context(), backfillStore(t)
			var mu sync.Mutex
			var sent []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Input string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				input := strings.Join(strings.Fields(req.Input), " ")
				mu.Lock()
				sent = append(sent, input)
				mu.Unlock()
				if input == "a1 note" {
					err := db.Update(ctx, func(tx store.Tx) error {
						if tc.change == "disable" {
							settings, err := tx.Settings("a")
							if err != nil {
								return err
							}
							settings.Memory = false
							return tx.SetSettings("a", settings)
						}
						m, err := tx.Memory("a", "a2")
						if err != nil {
							return err
						}
						if tc.change == "forget" {
							return tx.PutMemory(memory.Forget(m, time.Now().UTC()))
						}
						m, err = memory.Edit(m, "edited", time.Now().UTC())
						if err != nil {
							return err
						}
						return tx.PutMemory(m)
					})
					if err != nil {
						t.Error(err)
					}
				}
				fmt.Fprint(w, `{"data":[{"embedding":[1]}]}`)
			}))
			defer server.Close()
			x, err := New(server.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := x.Refresh(ctx, db); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(sent, tc.want) {
				t.Fatalf("sent %v, want %v", sent, tc.want)
			}
		})
	}
}

func TestRefreshMakesProgressPastFailures(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx, db := t.Context(), backfillStore(t)
			var mu sync.Mutex
			var calls []string
			healthy := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Input string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				id, _, _ := strings.Cut(req.Input, "\n")
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, id)
				if !healthy && id != "b4" {
					w.WriteHeader(status)
					return
				}
				fmt.Fprint(w, `{"data":[{"embedding":[1]}]}`)
			}))
			defer server.Close()
			x, err := New(server.URL, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := x.Refresh(ctx, db); err == nil {
				t.Fatal("missing retry signal")
			}
			mu.Lock()
			first := slices.Clone(calls)
			healthy = true
			mu.Unlock()
			want := []string{"a1", "a2", "a3"}
			if status == http.StatusBadRequest {
				want = append(want, "b4")
			}
			if !slices.Equal(first, want) {
				t.Fatalf("first pass %v, want %v", first, want)
			}
			for range 2 {
				if err := x.Refresh(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(calls, []string{"a1", "a2", "a3", "b4", "a1", "a2", "a3"}) {
				t.Fatalf("expected progress then a single retry of skipped notes, got %v", calls)
			}
		})
	}
}
