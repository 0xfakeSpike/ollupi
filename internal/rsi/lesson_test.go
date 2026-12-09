package rsi

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestALessonCopiesTheUsersCorrection(t *testing.T) {
	f := setup(t)
	f.turn("t1", "install the deps", conversation.Completed)
	f.turn("t2", "不对，以后都用 pnpm，不要用 npm", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	ext := Extractor{Out: f.bs, Now: func() time.Time { return f.now }}
	lesson, err := ext.Extract(context.Background(), testSource{f.st}, task, Draft{})
	if err != nil {
		t.Fatal(err)
	}
	if lesson.Kind != "preference" || lesson.Scope != "workspace" {
		t.Errorf("kind/scope %q/%q", lesson.Kind, lesson.Scope)
	}
	if lesson.Text != "不对，以后都用 pnpm，不要用 npm" {
		t.Errorf("text %q", lesson.Text)
	}
	if lesson.Trigger != "install the deps" {
		t.Errorf("trigger %q", lesson.Trigger)
	}
	if lesson.Status != "candidate" || lesson.Task != task.ID || lesson.SourceTurn != "t1" || lesson.Workspace != "w" {
		t.Errorf("lesson %+v", lesson)
	}
	if lesson.Evidence.NextTurn != "t2" || lesson.Evidence.Message != lesson.Text || lesson.Evidence.End != "b" || lesson.Evidence.Reference != "c" {
		t.Errorf("evidence %+v", lesson.Evidence)
	}
	stored, err := f.bs.Lesson(lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Text != lesson.Text || stored.Kind != lesson.Kind || stored.Confidence != lesson.Confidence {
		t.Errorf("stored %+v", stored)
	}
}

func TestADraftOverridesTheGuesses(t *testing.T) {
	f := setup(t)
	f.turn("t1", "why is the build slow", conversation.Completed)
	f.turn("t2", "嗯，这部分再改改", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "c")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	task, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	ext := Extractor{Out: f.bs, Now: func() time.Time { return f.now }}
	lesson, err := ext.Extract(context.Background(), testSource{f.st}, task, Draft{
		Text: "先读代码再改", Kind: "decision", Scope: "global", Trigger: "改构建脚本时",
	})
	if err != nil {
		t.Fatal(err)
	}
	if lesson.Text != "先读代码再改" || lesson.Kind != "decision" || lesson.Scope != "global" || lesson.Trigger != "改构建脚本时" {
		t.Errorf("lesson %+v", lesson)
	}
}

func TestALessonNeedsACorrectionAndAKind(t *testing.T) {
	f := setup(t)
	f.turn("t1", "fix it", conversation.Completed)
	f.turn("t2", "好的，谢谢", conversation.Completed)
	f.snapshot("t1", store.SnapshotStart, "a")
	f.snapshot("t1", store.SnapshotEnd, "b")
	f.snapshot("t2", store.SnapshotStart, "b")

	maker := TaskMaker{Out: f.bs, Now: func() time.Time { return f.now }}
	regression, err := maker.Make(context.Background(), testSource{f.st}, "u", "th", "t1", "train", "execution")
	if err != nil {
		t.Fatal(err)
	}
	ext := Extractor{Out: f.bs, Now: func() time.Time { return f.now }}
	if _, err := ext.Extract(context.Background(), testSource{f.st}, regression, Draft{}); err == nil {
		t.Error("a regression task made a lesson")
	}

	correction := regression
	correction.ID = "other"
	correction.Kind = "correction"
	correction.ReferenceTurn = "t2"
	correction.ReferenceHash = "b"
	if _, err := ext.Extract(context.Background(), testSource{f.st}, correction, Draft{Kind: "vibe"}); err == nil {
		t.Error("an unknown kind was accepted")
	}
	if _, err := ext.Extract(context.Background(), testSource{f.st}, correction, Draft{Scope: "team"}); err == nil {
		t.Error("an unknown scope was accepted")
	}

	lessons, err := f.bs.Lessons("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(lessons) != 0 {
		t.Errorf("a rejected draft was saved: %+v", lessons)
	}
}

func TestALessonMovesBetweenStatuses(t *testing.T) {
	f := setup(t)
	lesson := Lesson{
		ID: "l", Task: "task", SourceTurn: "t1", Thread: "th", User: "u", Workspace: "w",
		Kind: "procedure", Scope: "workspace", Text: "先跑测试再改", Trigger: "改代码时",
		Evidence: LessonEvidence{Turn: "t1", Message: "先跑测试再改"}, Status: "candidate", Created: f.now,
	}
	if err := f.bs.PutLesson(lesson); err != nil {
		t.Fatal(err)
	}
	if err := f.bs.PutLesson(Lesson{ID: "bad", Kind: "vibe", Scope: "global", Text: "x"}); err == nil {
		t.Error("an unknown kind was stored")
	}
	if err := f.bs.SetLessonStatus("l", "active", f.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := f.bs.Lesson("l")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" || got.Applied.IsZero() {
		t.Errorf("active %+v", got)
	}
	if err := f.bs.SetLessonStatus("l", "retired", f.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err = f.bs.Lesson("l")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "retired" || got.Retired.IsZero() {
		t.Errorf("retired %+v", got)
	}
	if err := f.bs.SetLessonStatus("l", "nonsense", f.now); err == nil {
		t.Error("an unknown status was accepted")
	}
	if err := f.bs.SetLessonStatus("missing", "active", f.now); err != ErrNotFound {
		t.Errorf("missing lesson: %v", err)
	}
	if list, err := f.bs.Lessons("retired", 10); err != nil || len(list) != 1 {
		t.Errorf("retired list %+v, %v", list, err)
	}
	if list, err := f.bs.LessonsForTask("task"); err != nil || len(list) != 1 {
		t.Errorf("task list %+v, %v", list, err)
	}
	counts, err := f.bs.LessonCounts()
	if err != nil {
		t.Fatal(err)
	}
	if counts["retired"] != 1 {
		t.Errorf("counts %+v", counts)
	}
}

// A lesson that makes the same task pass more checks is activated; the same
// task without it is the baseline.
func TestCompareActivatesALessonThatPassesMoreChecks(t *testing.T) {
	st, repo, hash, _ := replayRepo(t)
	bs, err := Open(filepath.Join(t.TempDir(), "bench.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	task := Task{ID: "task", Thread: "th", User: "u", InitialTurn: "t1", InitialPhase: store.SnapshotStart,
		InitialHash: hash, Messages: []string{"fix it"},
		Checks: []byte(`[{"kind":"file","path":"a.txt","contains":"two"}]`)}
	lesson := Lesson{ID: "l", Task: task.ID, Kind: "preference", Scope: "workspace", Text: "write two", Status: "candidate"}
	if err := bs.PutLesson(lesson); err != nil {
		t.Fatal(err)
	}
	cmp, err := Compare(context.Background(), st, bs, repo, task, lesson, Engine{
		Command: "/bin/sh", Args: []string{"-c", `if [ -n "$OLLUPI_LESSON" ]; then echo two > a.txt; fi`}, Timeout: 10 * time.Second,
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cmp.Verdict != Improved || cmp.BaseScore() != 0 || cmp.TrialScore() != 1 {
		t.Errorf("comparison %+v base %.2f trial %.2f", cmp, cmp.BaseScore(), cmp.TrialScore())
	}
	check := LessonCheck{Source: cmp}
	if err := check.Apply(bs, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	got, err := bs.Lesson("l")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" || got.Applied.IsZero() {
		t.Errorf("lesson %+v", got)
	}
	runs, err := bs.Runs("task", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs %+v", runs)
	}
	byVariant := map[string]ReplayRun{}
	for _, r := range runs {
		byVariant[r.Variant] = r
	}
	if !byVariant["without"].Checked || byVariant["without"].Score != 0 || byVariant["without"].Lesson != "" {
		t.Errorf("baseline run %+v", byVariant["without"])
	}
	if byVariant["with lesson"].Score != 1 || byVariant["with lesson"].Lesson != "l" {
		t.Errorf("lesson run %+v", byVariant["with lesson"])
	}
}

func TestJudgeComparesScores(t *testing.T) {
	run := func(score float64, checked bool) ReplayResult {
		return ReplayResult{Checked: checked, Passed: score == 1, Score: score}
	}
	cases := []struct {
		name  string
		base  []ReplayResult
		trial []ReplayResult
		want  Verdict
	}{
		{"more checks", []ReplayResult{run(0, true)}, []ReplayResult{run(1, true)}, Improved},
		{"same", []ReplayResult{run(1, true)}, []ReplayResult{run(1, true)}, NoChange},
		{"fewer checks", []ReplayResult{run(1, true)}, []ReplayResult{run(0.5, true)}, Worse},
		{"unchecked", []ReplayResult{run(0, false)}, []ReplayResult{run(1, true)}, Inconclusive},
		{"nothing at all", nil, nil, Inconclusive},
	}
	for _, c := range cases {
		got, _ := judge(c.base, c.trial)
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	if v, delta := judge([]ReplayResult{run(0, true)}, []ReplayResult{run(0, true)}); v != NoChange || delta != 0 {
		t.Errorf("equal scores: %s %v", v, delta)
	}
}
