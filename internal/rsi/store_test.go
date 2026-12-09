package rsi

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestOutcomesAreKeptOnceAndCounted(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "bench.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now().UTC().Truncate(time.Second)
	o := Outcome{
		Turn: "t1", Thread: "th", User: "u", Label: Corrected, Confidence: 0.8, Layer: "unknown",
		Evidence: Evidence{Status: "completed", NextTurn: "t2", MessageClass: Correction, Paths: []string{"a.go"}},
		At:       at,
	}
	if err := s.Put(o); err != nil {
		t.Fatal(err)
	}
	got, err := s.Outcome("t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Label != Corrected || !got.At.Equal(at) || !reflect.DeepEqual(got.Evidence.Paths, []string{"a.go"}) {
		t.Errorf("outcome %+v", got)
	}
	if err := s.Put(Outcome{Turn: "t1", Thread: "th", User: "u", Label: Accepted, Confidence: 0.6, At: at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	counts, err := s.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if counts[Accepted] != 1 || counts[Corrected] != 0 {
		t.Errorf("counts %+v", counts)
	}
	if _, err := s.Outcome("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing outcome: %v", err)
	}
}
