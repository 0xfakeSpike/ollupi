package rsi

import (
	"context"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestSimilarFindsTheOtherCorrection(t *testing.T) {
	f := setup(t)
	f.turn("t1", "install the deps with npm", conversation.Completed)
	f.turn("t2", "no, use pnpm", conversation.Completed)
	f.turn("t3", "install the deps for the docs", conversation.Completed)
	f.turn("t4", "no, use pnpm here too", conversation.Completed)
	f.turn("t5", "write a blog post", conversation.Completed)
	f.turn("t6", "shorter", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")
	f.snapshot("t3", store.SnapshotStart, "d")
	f.snapshot("t3", store.SnapshotEnd, "e")
	f.snapshot("t4", store.SnapshotStart, "f")
	f.snapshot("t5", store.SnapshotStart, "g")
	f.snapshot("t5", store.SnapshotEnd, "h")
	f.snapshot("t6", store.SnapshotStart, "i")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	var tasks []Task
	for _, turn := range []string{"t1", "t3", "t5"} {
		task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", turn, "train", "execution")
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	finder := Similar{Out: f.bs}
	matches, err := finder.Find(context.Background(), testSource{f.st}, tasks[0], 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Task.ID != tasks[1].ID {
		t.Fatalf("matches %+v", matches)
	}
	if matches[0].Text < 0.3 || matches[0].Score <= 0 {
		t.Errorf("match %+v", matches[0])
	}
}

func TestTokensKeepChinesePairsAndWords(t *testing.T) {
	got := tokens("以后都用 pnpm，不要用 npm")
	for _, want := range []string{"以后", "后都", "都用", "pnpm", "npm"} {
		if !got[want] {
			t.Errorf("%q missing from %v", want, got)
		}
	}
	if got["以后都用"] {
		t.Error("a whole Chinese sentence became one token")
	}
}

func TestLessonCheckAnyRegressionWins(t *testing.T) {
	lesson := Lesson{ID: "l"}
	cases := []struct {
		name string
		src  Verdict
		sim  []Verdict
		want Verdict
	}{
		{"source improves alone", Improved, nil, Improved},
		{"source improves, similar agrees", Improved, []Verdict{Improved}, Improved},
		{"source improves, one similar regresses", Improved, []Verdict{Improved, Worse}, Worse},
		{"source is flat, similar improves", NoChange, []Verdict{Improved}, NoChange},
		{"source is unchecked", Inconclusive, []Verdict{Improved}, Inconclusive},
		{"source regresses", Worse, []Verdict{Improved}, Worse},
	}
	for _, c := range cases {
		check := LessonCheck{Source: Comparison{Lesson: lesson, Verdict: c.src}}
		for _, v := range c.sim {
			check.Similar = append(check.Similar, Comparison{Lesson: lesson, Verdict: v})
		}
		if got := check.Verdict(); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestLessonCheckApplyRecordsBothSides(t *testing.T) {
	f := setup(t)
	lesson := Lesson{ID: "l", Task: "task", Kind: "preference", Scope: "workspace", Text: "use pnpm", Status: "candidate"}
	if err := f.bs.PutLesson(lesson); err != nil {
		t.Fatal(err)
	}
	check := LessonCheck{
		Source: Comparison{Lesson: lesson, Verdict: Improved},
		Similar: []Comparison{
			{Lesson: lesson, Verdict: Improved},
			{Lesson: lesson, Verdict: NoChange},
		},
	}
	if err := check.Apply(f.bs, f.now); err != nil {
		t.Fatal(err)
	}
	got, err := f.bs.Lesson("l")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" || got.SimilarTasks != 2 || got.SimilarImproved != 1 {
		t.Errorf("lesson %+v", got)
	}
	check.Similar = append(check.Similar, Comparison{Lesson: lesson, Verdict: Worse})
	if err := check.Apply(f.bs, f.now); err != nil {
		t.Fatal(err)
	}
	got, err = f.bs.Lesson("l")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "retired" || got.SimilarTasks != 3 {
		t.Errorf("lesson after a regression %+v", got)
	}
}
