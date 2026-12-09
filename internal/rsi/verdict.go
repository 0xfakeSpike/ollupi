package rsi

import (
	"time"
)

// LessonCheck is one lesson checked on its source task and, optionally, on
// similar tasks. The source task decides whether it helps; a regression on any
// task, source or similar, retires it. Similar results are recorded as
// evidence for the person who decides an apply, not as a requirement to
// activate: many corrections have no second task that can judge them yet.
type LessonCheck struct {
	Source  Comparison
	Similar []Comparison
}

// Verdict is the worst of the checks: any regression wins, then the source
// task's verdict, which is the only one cut from this exact correction.
func (c LessonCheck) Verdict() Verdict {
	if c.Source.Verdict == Worse {
		return Worse
	}
	for _, s := range c.Similar {
		if s.Verdict == Worse {
			return Worse
		}
	}
	return c.Source.Verdict
}

// SimilarImproved and SimilarChecked summarise the cross-task evidence.
func (c LessonCheck) SimilarImproved() int {
	n := 0
	for _, s := range c.Similar {
		if s.Verdict == Improved {
			n++
		}
	}
	return n
}

// Apply records the cross-task evidence and moves the lesson's status.
func (c LessonCheck) Apply(out *Store, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if err := out.SetLessonSimilar(c.Source.Lesson.ID, len(c.Similar), c.SimilarImproved()); err != nil {
		return err
	}
	switch c.Verdict() {
	case Improved:
		return out.SetLessonStatus(c.Source.Lesson.ID, "active", at)
	case Worse:
		return out.SetLessonStatus(c.Source.Lesson.ID, "retired", at)
	default:
		return nil
	}
}
