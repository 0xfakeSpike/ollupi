package rsi

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/0xfakeSpike/ollupi/store"
)

// Verdict is what a paired replay said about one lesson.
type Verdict string

const (
	// Improved means the lesson made the same task pass more checks.
	Improved Verdict = "improved"
	// NoChange means the lesson made no measurable difference.
	NoChange Verdict = "no change"
	// Worse means the lesson cost checks.
	Worse Verdict = "worse"
	// Inconclusive means the task had no checks, so nothing was measured.
	Inconclusive Verdict = "inconclusive"
)

// Comparison is a lesson's paired replay: the same task, the same engine, once
// without the lesson and once with it.
type Comparison struct {
	Task    Task
	Lesson  Lesson
	Base    []ReplayResult
	Trial   []ReplayResult
	Verdict Verdict
	Delta   float64
}

// BaseScore and TrialScore are the mean share of checks passed.
func (c Comparison) BaseScore() float64  { return meanScore(c.Base) }
func (c Comparison) TrialScore() float64 { return meanScore(c.Trial) }

// Compare runs the task without and with the lesson and records both. Only a
// task with checks can judge a lesson: an unchecked run says nothing, and is
// reported as inconclusive rather than as "no difference".
//
// It does not move the lesson's status: a lesson may be checked on several
// tasks, and only a LessonCheck may decide. One run per side is noise, so the
// caller chooses how many to average.
func Compare(ctx context.Context, runtime store.Store, out *Store, repo string, task Task, lesson Lesson, eng Engine, tries int) (Comparison, error) {
	if tries <= 0 {
		tries = 1
	}
	c := Comparison{Task: task, Lesson: lesson}
	for i := 0; i < tries; i++ {
		base, err := RunReplay(ctx, runtime, repo, Attempt{Task: task, Engine: eng})
		if err != nil {
			return c, fmt.Errorf("rsi: the baseline run %d of task %s: %w", i+1, task.ID, err)
		}
		c.Base = append(c.Base, base)
		if out != nil {
			if err := out.PutRun(runOf(base, "", "without")); err != nil {
				return c, err
			}
		}
		trial, err := RunReplay(ctx, runtime, repo, Attempt{Task: task, Engine: eng, Lesson: &lesson})
		if err != nil {
			return c, fmt.Errorf("rsi: the lesson run %d of task %s: %w", i+1, task.ID, err)
		}
		c.Trial = append(c.Trial, trial)
		if out != nil {
			if err := out.PutRun(runOf(trial, lesson.ID, "with lesson")); err != nil {
				return c, err
			}
		}
	}
	c.Verdict, c.Delta = judge(c.Base, c.Trial)
	return c, nil
}

// judge compares the mean score of the two sides. It refuses to judge a task
// whose runs were not checked, and treats a difference smaller than half a
// percent as noise.
func judge(base, trial []ReplayResult) (Verdict, float64) {
	if len(base) == 0 || len(trial) == 0 {
		return Inconclusive, 0
	}
	for _, r := range base {
		if !r.Checked {
			return Inconclusive, 0
		}
	}
	for _, r := range trial {
		if !r.Checked {
			return Inconclusive, 0
		}
	}
	delta := meanScore(trial) - meanScore(base)
	switch {
	case delta > 0.0005:
		return Improved, delta
	case delta < -0.0005:
		return Worse, delta
	default:
		return NoChange, 0
	}
}

func meanScore(runs []ReplayResult) float64 {
	if len(runs) == 0 {
		return 0
	}
	var sum float64
	for _, r := range runs {
		sum += r.Score
	}
	return sum / float64(len(runs))
}

// runOf turns a result into the row that keeps it.
func runOf(r ReplayResult, lesson, variant string) ReplayRun {
	checks, _ := json.Marshal(r.Checks)
	return ReplayRun{
		Task: r.Task.ID, Engine: r.Engine, ExitCode: r.ExitCode,
		Stdout: r.Stdout, Stderr: r.Stderr, DiffStat: r.DiffStat,
		Lesson: lesson, Variant: variant, Checks: checks,
		Checked: r.Checked, Passed: r.Passed, Score: r.Score,
		Started: r.Started, Finished: r.Finished,
	}
}
