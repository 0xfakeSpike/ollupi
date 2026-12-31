package extract

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/store/sqlite"
)

type model struct {
	answer func(payload string) (string, error)
	calls  int
}

func (m *model) Chat(_ context.Context, req llm.ChatRequest, _ func(llm.Delta)) (llm.ChatResponse, error) {
	m.calls++
	content, err := m.answer(req.Messages[1].Content)
	return llm.ChatResponse{Message: llm.ChatMessage{Role: llm.RoleAssistant, Content: content}, FinishReason: "stop"}, err
}

func (*model) Limits(string) (llm.Limits, error) {
	return llm.Limits{Context: 200_000, Output: 8_000}, nil
}

const addEditor = `{"operations":[{"action":"add","topic":"editor","kind":"preference","text":"Uses vim.","sources":[{"thread":"th","item":"m1"}]}]}`

func setup(t *testing.T, m *model) (*Extractor, store.Store) {
	t.Helper()
	st, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	x := New(st, func(string) (llm.Model, bool) { return llm.Model{Name: "m"}, true }, func(string, llm.Model) (llm.Client, error) { return m, nil })
	if err != nil {
		t.Fatal(err)
	}
	return x, st
}

func update(t *testing.T, st store.Store, fn func(store.Tx) error) {
	t.Helper()
	if err := st.Update(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func converse(t *testing.T, st store.Store, user, th string) {
	t.Helper()
	now := time.Now().UTC()
	update(t, st, func(tx store.Tx) error {
		if err := tx.EnsureUser(user, account.NewEnvironment("This computer", "local", nil)); err != nil {
			return err
		}
		scratch, err := scratchOf(tx, user)
		if err != nil {
			return err
		}
		if err := tx.CreateThread(store.Thread{User: user, Thread: account.Thread{ID: th, Workspace: scratch, Title: "chat", Created: now, Updated: now}}); err != nil {
			return err
		}
		_, err = tx.Append(th,
			conversation.Entry{Turn: "t1", Body: conversation.TurnQueued{}},
			conversation.Entry{Turn: "t1", Item: "m1", Body: conversation.UserMessage{Text: "I use vim"}},
			conversation.Entry{Turn: "t1", Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: "t1", Item: "a1", Body: conversation.AgentMessage{Text: "noted", Response: "r"}},
			conversation.Entry{Turn: "t1", Body: conversation.TurnEnded{Status: conversation.Completed}})
		return err
	})
}

func read[T any](t *testing.T, st store.Store, fn func(store.Reader) (T, error)) T {
	t.Helper()
	var out T
	if err := st.Read(context.Background(), func(r store.Reader) (err error) { out, err = fn(r); return err }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRadarHandoffUsesNormalProjectLearning(t *testing.T) {
	x, st := setup(t, &model{})
	converse(t, st, "u", "th")
	update(t, st, func(tx store.Tx) error {
		_, err := tx.Append("th",
			conversation.Entry{Turn: "routed", Body: conversation.TurnQueued{Role: "full-main-agent"}},
			conversation.Entry{Turn: "routed", Item: "lead", Body: conversation.UserMessage{Text: "research lead", From: &conversation.Sender{Thread: "source", Review: true}}},
			conversation.Entry{Turn: "routed", Body: conversation.TurnEnded{Status: conversation.Completed}})
		return err
	})
	b, _, err := x.batch(t.Context(), "u", memory.Job{Turn: memory.Cursor{Thread: "th", Turn: "routed"}})
	if err != nil || len(b.Evidence) != 1 || !strings.Contains(string(b.Evidence[0].Data), "delegated") {
		t.Fatalf("expected delegated evidence, got %+v, %v", b.Evidence, err)
	}
}

func TestATurnTeachesANoteAndIsReadOnce(t *testing.T) {
	m := &model{answer: func(payload string) (string, error) {
		if !strings.Contains(payload, "I use vim") {
			return "", errors.New("the evidence is missing")
		}
		return addEditor, nil
	}}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	if _, err := x.processUserQueue(context.Background(), "u"); err != nil {
		t.Fatal(err)
	}
	notes := read(t, st, func(r store.Reader) ([]memory.Memory, error) { return r.Memories("u") })
	if len(notes) != 1 || notes[0].Text != "Uses vim." || notes[0].Scope != memory.Workspace {
		t.Fatalf("notes %+v", notes)
	}
	state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	if state.Cursor.Thread != "th" || state.LastSuccess == nil {
		t.Errorf("state %+v", state)
	}
	if _, err := x.processUserQueue(context.Background(), "u"); err != nil || m.calls != 2 {
		t.Errorf("read again: %d calls, %v", m.calls, err)
	}
}

func TestAUserWithMemoryOrLearningOffIsPassedOver(t *testing.T) {
	for name, off := range map[string]func(*account.Settings){
		"memory":   func(s *account.Settings) { s.Memory = false },
		"learning": func(s *account.Settings) { s.Learn = false },
	} {
		t.Run(name, func(t *testing.T) {
			m := &model{answer: func(string) (string, error) { return addEditor, nil }}
			x, st := setup(t, m)
			converse(t, st, "u", "th")
			update(t, st, func(tx store.Tx) error {
				s, err := tx.Settings("u")
				if err != nil {
					return err
				}
				off(&s)
				return tx.SetSettings("u", s)
			})
			if _, err := x.processUserQueue(context.Background(), "u"); err != nil {
				t.Fatal(err)
			}
			state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
			if m.calls != 0 || state.Cursor.Thread != "th" || state.LastSuccess != nil {
				t.Errorf("%d calls, state %+v", m.calls, state)
			}
		})
	}
}

func TestAFailedTurnIsTriedAgainLater(t *testing.T) {
	m := &model{answer: func(string) (string, error) { return "", errors.New("down") }}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	due, err := x.processUserQueue(context.Background(), "u")
	if err != nil || !due.After(time.Now()) {
		t.Fatalf("due %v, %v", due, err)
	}
	state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	if state.Attempts != 1 || state.LastFailure == nil || state.LastFailure.Code != memory.ModelRequest || state.Cursor.Thread != "th" || len(state.Jobs) != 1 {
		t.Errorf("state %+v", state)
	}
	if _, err := x.processUserQueue(context.Background(), "u"); err != nil || m.calls != 1 {
		t.Errorf("tried before it was due: %d calls, %v", m.calls, err)
	}
}

func TestTheUsersEditMeanwhileComesFirst(t *testing.T) {
	m := &model{}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	now := time.Now().UTC().Add(-time.Hour)
	scratch := read(t, st, func(r store.Reader) (string, error) { return scratchOf(r, "u") })
	kept := memory.Memory{ID: "k", User: "u", Place: memory.Local(scratch), Topic: "editor", Kind: memory.Preference, Text: "Uses emacs.",
		Status: memory.Active, Sources: []memory.Source{{Thread: "th", Item: "m1"}}, Created: now, Updated: now}
	update(t, st, func(tx store.Tx) error { return tx.PutMemory(kept) })
	m.answer = func(string) (string, error) {
		if m.calls == 1 {
			return addEditor, nil
		}
		edited, _ := memory.Edit(kept, "Uses helix.", time.Now().UTC())
		update(t, st, func(tx store.Tx) error { return tx.PutMemory(edited) })
		return `{"operations":[{"action":"update","id":"k","topic":"editor","kind":"preference","text":"Uses vim.","sources":[{"thread":"th","item":"m1"}]}]}`, nil
	}
	if _, err := x.processUserQueue(context.Background(), "u"); err != nil {
		t.Fatal(err)
	}
	notes := read(t, st, func(r store.Reader) ([]memory.Memory, error) { return r.Memories("u") })
	if len(notes) != 1 || notes[0].Text != "Uses helix." {
		t.Errorf("notes %+v", notes)
	}
}

func TestRunHearsATurnEnd(t *testing.T) {
	m := &model{answer: func(string) (string, error) { return addEditor, nil }}
	x, st := setup(t, m)
	learned := make(chan memory.Memory, 1)
	sub := st.Feed().Subscribe("u", func(e store.Event) {
		if e.Owned != nil && e.Owned.Memory != nil {
			learned <- *e.Owned.Memory
		}
	})
	defer sub.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- x.Run(ctx) }()
	converse(t, st, "u", "th")
	select {
	case n := <-learned:
		if n.Text != "Uses vim." {
			t.Errorf("learned %+v", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn's end was not heard")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("run ended with %v", err)
	}
}

// scratchOf is the scratch workspace of the user's first environment, where
// a conversation started in no workspace is.
func scratchOf(r store.Reader, user string) (string, error) {
	envs, err := r.Environments(user)
	if err != nil {
		return "", err
	}
	w, err := r.Scratch(user, envs[0].ID)
	return w.ID, err
}

func TestRetryDoesNotBlockAnotherConversation(t *testing.T) {
	m := &model{answer: func(payload string) (string, error) {
		if strings.Contains(payload, `"threadId":"bad"`) {
			return "", errors.New("down")
		}
		return addEditor, nil
	}}
	x, st := setup(t, m)
	converse(t, st, "u", "bad")
	converse(t, st, "u", "th")
	for range 2 {
		if _, err := x.processUserQueue(t.Context(), "u"); err != nil {
			t.Fatal(err)
		}
	}
	state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	notes := read(t, st, func(r store.Reader) ([]memory.Memory, error) { return r.Memories("u") })
	if len(notes) != 1 || len(state.Jobs) != 1 || state.Jobs[0].Turn.Thread != "bad" || state.Attempts != 1 || state.NextAttempt == nil {
		t.Fatalf("state %+v, notes %+v", state, notes)
	}
}

func TestReviewCanRejectCandidateAndPreemptionIsNotFailure(t *testing.T) {
	m := &model{}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	m.answer = func(payload string) (string, error) {
		if !strings.Contains(payload, `"candidates"`) {
			return addEditor, nil
		}
		if m.calls == 2 {
			return "", ErrBusy
		}
		return `{"operations":[]}`, nil
	}
	if due, err := x.processUserQueue(t.Context(), "u"); err != nil || due.IsZero() {
		t.Fatalf("busy: %v %v", due, err)
	}
	state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	if state.Attempts != 0 || state.LastFailure != nil {
		t.Fatalf("busy counted as failure: %+v", state)
	}
	if _, err := x.processUserQueue(t.Context(), "u"); err != nil {
		t.Fatal(err)
	}
	notes := read(t, st, func(r store.Reader) ([]memory.Memory, error) { return r.Memories("u") })
	if len(notes) != 0 || m.calls != 4 {
		t.Fatalf("review: %d calls, notes %+v", m.calls, notes)
	}
}

func TestLegacyAuditUsesOnlyCitationsOnce(t *testing.T) {
	m := &model{answer: func(payload string) (string, error) {
		if !strings.Contains(payload, `"audit":true`) || strings.Contains(payload, "noted") || !strings.Contains(payload, "I use vim") {
			t.Fatalf("unexpected audit evidence: %s", payload)
		}
		return `{"operations":[{"action":"update","id":"old","kind":"preference","text":"Uses vim.","appliesTo":"editor choice","keywords":["vim"],"sources":[{"thread":"th","item":"m1"}]}]}`, nil
	}}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	update(t, st, func(tx store.Tx) error {
		scratch, err := scratchOf(tx, "u")
		if err != nil {
			return err
		}
		ended, err := tx.EndedTurns("u", memory.Cursor{}, 1)
		if err != nil {
			return err
		}
		if err := tx.SetMemoryState("u", memory.State{Cursor: ended[0]}); err != nil {
			return err
		}
		return tx.PutMemory(memory.Memory{ID: "old", Place: memory.Local(scratch), User: "u", Topic: "editor", Kind: memory.Preference, Status: memory.Active, Text: "Uses vim.", Sources: []memory.Source{{Thread: "th", Item: "m1"}}, Created: time.Now(), Updated: time.Now()})
	})
	for range 2 {
		if _, err := x.processUserQueue(t.Context(), "u"); err != nil {
			t.Fatal(err)
		}
	}
	n := read(t, st, func(r store.Reader) (memory.Memory, error) { return r.Memory("u", "old") })
	if m.calls != 1 || n.AppliesTo != "editor choice" || len(n.Keywords) != 1 || !n.VerifiedPreference {
		t.Errorf("%d calls, %+v", m.calls, n)
	}
}

func TestLongTurnResumesAfterCommittedSlice(t *testing.T) {
	m := &model{}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	update(t, st, func(tx store.Tx) error {
		ended, err := tx.EndedTurns("u", memory.Cursor{}, 1)
		if err != nil {
			return err
		}
		if err := tx.SetMemoryState("u", memory.State{Cursor: ended[0], Initialized: true}); err != nil {
			return err
		}
		entries := []conversation.Entry{{Turn: "long", Body: conversation.TurnQueued{}}}
		for i := range 14 {
			id := string(rune('a' + i))
			entries = append(entries, conversation.Entry{Turn: "long", Item: id, Body: conversation.UserMessage{Text: id + strings.Repeat("长", 1450)}})
		}
		entries = append(entries, conversation.Entry{Turn: "long", Body: conversation.TurnEnded{Status: conversation.Completed}})
		_, err = tx.Append("th", entries...)
		return err
	})
	m.answer = func(payload string) (string, error) {
		if (m.calls == 1) != strings.Contains(payload, `"item":"a"`) {
			t.Fatal("replayed or skipped the first source")
		}
		return `{"operations":[]}`, nil
	}
	if _, err := x.processUserQueue(t.Context(), "u"); err != nil {
		t.Fatal(err)
	}
	state := read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	if len(state.Jobs) != 1 || state.Jobs[0].AfterSeq == 0 {
		t.Fatalf("no checkpoint: %+v", state)
	}
	restarted := New(st, x.memory, x.client)
	if due, err := restarted.processUserQueue(t.Context(), "u"); err != nil || !due.IsZero() || m.calls != 2 {
		t.Fatalf("resume: %v, %v, calls=%d", due, err, m.calls)
	}
}

func TestMemoryReviewWithoutNewTurnsAndManualRestart(t *testing.T) {
	m := &model{answer: func(payload string) (string, error) {
		if !strings.Contains(payload, "8GB") || !strings.Contains(payload, "32GB") || strings.Contains(payload, "I use vim") {
			t.Fatalf("unexpected comparison: %s", payload)
		}
		return `{"retire":[{"old":2,"keep":1}]}`, nil
	}}
	x, st := setup(t, m)
	converse(t, st, "u", "th")
	ctx := t.Context()
	state := func() memory.State {
		return read(t, st, func(r store.Reader) (memory.State, error) { return r.MemoryState("u") })
	}
	step := func() {
		t.Helper()
		if _, err := x.processUserQueue(ctx, "u"); err != nil {
			t.Fatal(err)
		}
	}
	update(t, st, func(tx store.Tx) error {
		turns, err := tx.EndedTurns("u", memory.Cursor{}, 1)
		if err != nil {
			return err
		}
		if err := tx.SetMemoryState("u", memory.State{Initialized: true, Cursor: turns[0]}); err != nil {
			return err
		}
		ws, err := scratchOf(tx, "u")
		if err != nil {
			return err
		}
		for i, text := range []string{"8GB", "32GB"} {
			now := time.Now().UTC().Add(time.Duration(i-2) * time.Hour)
			if err := tx.PutMemory(memory.Memory{User: "u", Place: memory.GlobalPlace, Origin: ws, ID: text, Text: text, Topic: text, Kind: memory.Fact, Status: memory.Active, Created: now, Updated: now, Sources: []memory.Source{{Thread: "th", Item: "m1"}}}); err != nil {
				return err
			}
		}
		return nil
	})
	step()
	if state().PendingReviews() != 1 {
		t.Fatal(state())
	}
	x = New(st, x.memory, x.client)
	step()
	step()
	if state().PendingReviews() != 0 || state().ReviewRetired != 1 || m.calls != 1 {
		t.Fatal(state(), m.calls)
	}
	old := read(t, st, func(r store.Reader) (memory.Memory, error) { return r.Memory("u", "8GB") })
	if old.Status != memory.Retired || old.Text != "8GB" {
		t.Fatal(old)
	}
	old.Status = memory.Active
	update(t, st, func(tx store.Tx) error { return tx.PutMemory(old) })
	for range 2 {
		if err := x.RequestReview(ctx, "u"); err != nil {
			t.Fatal(err)
		}
	}
	if state().PendingReviews() != 1 {
		t.Fatal("duplicate requests")
	}
	step()
	m.answer = func(string) (string, error) {
		update(t, st, func(tx store.Tx) error {
			edited, err := memory.Edit(old, "my edit", time.Now().UTC())
			if err != nil {
				return err
			}
			return tx.PutMemory(edited)
		})
		return `{"retire":[{"old":2,"keep":1}]}`, nil
	}
	step()
	old = read(t, st, func(r store.Reader) (memory.Memory, error) { return r.Memory("u", "8GB") })
	if old.Status != memory.Active || old.Text != "my edit" || state().ReviewRetired != 0 {
		t.Fatal(old, state())
	}
}
