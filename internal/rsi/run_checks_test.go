package rsi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChecksRunCommandsAndFiles(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`[
		{"kind":"command","name":"ok","argv":["/bin/sh","-c","exit 0"]},
		{"kind":"file","name":"rounding","path":"a.txt","contains":"two"}
	]`)
	results, checked, passed, score, err := RunChecks(context.Background(), work, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !checked || !passed || score != 1 || len(results) != 2 {
		t.Errorf("results %+v checked %v passed %v score %v", results, checked, passed, score)
	}
}

func TestAFailingCheckDoesNotStopTheOthers(t *testing.T) {
	work := t.TempDir()
	raw := json.RawMessage(`[
		{"kind":"command","name":"bad","argv":["/bin/sh","-c","exit 3"]},
		{"kind":"file","name":"missing","path":"nope.txt"}
	]`)
	results, checked, passed, score, err := RunChecks(context.Background(), work, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !checked || passed || score != 0 || len(results) != 2 {
		t.Errorf("results %+v checked %v passed %v score %v", results, checked, passed, score)
	}
	if results[0].Passed || results[1].Passed {
		t.Errorf("a check passed: %+v", results)
	}
}

func TestACheckCannotLeaveTheWorktree(t *testing.T) {
	work := t.TempDir()
	raw := json.RawMessage(`[{"kind":"file","path":"../outside"}]`)
	results, _, passed, _, err := RunChecks(context.Background(), work, raw)
	if err != nil {
		t.Fatal(err)
	}
	if passed || results[0].Error == "" {
		t.Errorf("result %+v", results)
	}
}

func TestNoChecksMeansUnchecked(t *testing.T) {
	results, checked, passed, score, err := RunChecks(context.Background(), t.TempDir(), json.RawMessage("[]"))
	if err != nil {
		t.Fatal(err)
	}
	if results != nil || checked || passed || score != 0 {
		t.Errorf("results %+v checked %v passed %v score %v", results, checked, passed, score)
	}
}

func TestAFileCheckCanRequireTextToBeAbsent(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("one\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`[
		{"kind":"file","name":"fixed","path":"a.txt","contains":"three","absent":"two"},
		{"kind":"file","name":"still-broken","path":"a.txt","absent":"three"}
	]`)
	results, checked, passed, score, err := RunChecks(context.Background(), work, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !checked || passed || score != 0.5 {
		t.Errorf("checked %v passed %v score %v", checked, passed, score)
	}
	if !results[0].Passed || results[1].Passed {
		t.Errorf("results %+v", results)
	}
}

func TestClipKeepsTheHeadAndTheTail(t *testing.T) {
	s := strings.Repeat("a", 100) + "middle" + strings.Repeat("b", 100)
	got := clip(s, 40)
	if !strings.HasPrefix(got, "a") || !strings.HasSuffix(got, "b") || !strings.Contains(got, "runes cut") {
		t.Errorf("clip %q", got)
	}
	if clip("short", 40) != "short" {
		t.Error("a short string was cut")
	}
}
