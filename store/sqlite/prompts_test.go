package sqlite

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/store"
)

func TestAPromptIsKeptASegmentAtATime(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "th")
	at := time.Now().UTC()
	system := []string{"you are ollupi", "the rules", "the skills"}
	tools := `[{"name":"read_file"}]`
	first := store.Prompt{Call: "c1", Turn: "t1", Model: "a-model", At: at, Tokens: 100,
		System: system, Messages: []string{"one", "two"}, Tools: tools}
	update(t, s, func(tx store.Tx) error { return tx.PutPrompt("th", first) })
	// The second step of a turn carries the first one's messages again.
	second := store.Prompt{Call: "c2", Turn: "t1", Model: "a-model", At: at.Add(time.Second), Tokens: 200,
		System: system, Messages: []string{"one", "two", "three"}, Tools: tools}
	update(t, s, func(tx store.Tx) error { return tx.PutPrompt("th", second) })

	got := read(t, s, func(r store.Reader) ([]store.Prompt, error) { return r.Prompts("th") })
	if len(got) != 2 {
		t.Fatalf("the thread keeps %d prompts, want 2", len(got))
	}
	if !slices.Equal(got[0].System, system) || !slices.Equal(got[0].Messages, []string{"one", "two"}) ||
		got[0].Tools != tools || got[0].Tokens != 100 || got[0].Model != "a-model" {
		t.Errorf("the first call reads back as %+v", got[0])
	}
	if !slices.Equal(got[1].Messages, []string{"one", "two", "three"}) {
		t.Errorf("the second call reads back as %+v", got[1])
	}
	// Three parts of a system prompt, three messages and the tools: the text
	// both calls share is kept once.
	var kept int
	if err := s.r.Raw("SELECT count(*) FROM prompt_segments WHERE thread_id = ?", "th").Scan(&kept).Error; err != nil {
		t.Fatal(err)
	}
	if kept != 7 {
		t.Errorf("the thread keeps %d segments for 12 texts, want 7", kept)
	}

	one := read(t, s, func(r store.Reader) (store.Prompt, error) { return r.Prompt("th", "c2") })
	if !slices.Equal(one.Messages, []string{"one", "two", "three"}) {
		t.Errorf("one call reads back as %+v", one)
	}
	err := s.Read(context.Background(), func(r store.Reader) error {
		_, err := r.Prompt("th", "none")
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown call reads as %v", err)
	}

	// A deleted thread takes what it was sent with it.
	update(t, s, func(tx store.Tx) error { return tx.DeleteThread("th") })
	var calls, segments int
	if err := s.r.Raw("SELECT (SELECT count(*) FROM prompt_calls), (SELECT count(*) FROM prompt_segments)").Row().Scan(&calls, &segments); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || segments != 0 {
		t.Errorf("the deleted thread leaves %d calls and %d segments", calls, segments)
	}
}
