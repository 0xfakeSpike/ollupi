package rsi

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ReplayRun is one engine run recorded for a task.
type ReplayRun struct {
	ID       string
	Task     string
	Engine   string
	ExitCode int
	Stdout   string
	Stderr   string
	DiffStat string
	Lesson   string
	Variant  string
	Checks   json.RawMessage
	Checked  bool
	Passed   bool
	Score    float64
	Started  time.Time
	Finished time.Time
}

type runRow struct {
	ID         string
	TaskID     string
	Engine     string
	ExitCode   int
	Stdout     string
	Stderr     string
	DiffStat   string `gorm:"column:diffstat"`
	LessonID   string `gorm:"column:lesson_id"`
	Variant    string
	Checks     string
	Checked    int
	Passed     int
	Score      float64
	StartedAt  time.Time
	FinishedAt time.Time
}

func (row runRow) run() ReplayRun {
	checks := json.RawMessage(row.Checks)
	if len(checks) == 0 {
		checks = json.RawMessage("[]")
	}
	return ReplayRun{
		ID: row.ID, Task: row.TaskID, Engine: row.Engine, ExitCode: row.ExitCode,
		Stdout: row.Stdout, Stderr: row.Stderr, DiffStat: row.DiffStat,
		Lesson: row.LessonID, Variant: row.Variant,
		Checks: checks, Checked: row.Checked != 0, Passed: row.Passed != 0, Score: row.Score,
		Started: row.StartedAt, Finished: row.FinishedAt,
	}
}

func (s *Store) PutRun(r ReplayRun) error {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	checks := r.Checks
	if len(checks) == 0 {
		checks = json.RawMessage("[]")
	}
	err := s.g.Exec(`INSERT INTO replay_runs(id, task_id, engine, exit_code, stdout, stderr, diffstat, lesson_id, variant, checks, checked, passed, score, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Task, r.Engine, r.ExitCode, r.Stdout, r.Stderr, r.DiffStat,
		r.Lesson, r.Variant, string(checks), r.Checked, r.Passed, r.Score, r.Started, r.Finished).Error
	if err != nil {
		return fmt.Errorf("rsi: replay run %s: %w", r.ID, err)
	}
	return nil
}

// RunCounts is how many replays were recorded and how many carried a judge.
func (s *Store) RunCounts() (total, checked int, err error) {
	var row struct {
		N       int
		Checked int
	}
	err = s.g.Raw(`SELECT count(*) AS n, coalesce(sum(checked), 0) AS checked FROM replay_runs`).Scan(&row).Error
	if err != nil {
		return 0, 0, fmt.Errorf("rsi: replay counts: %w", err)
	}
	return row.N, row.Checked, nil
}

func (s *Store) Runs(task string, limit int) ([]ReplayRun, error) {
	var rows []runRow
	err := s.g.Raw(`SELECT id, task_id, engine, exit_code, stdout, stderr, diffstat, lesson_id, variant, checks, checked, passed, score, started_at, finished_at
		FROM replay_runs WHERE task_id = ? ORDER BY finished_at DESC LIMIT ?`, task, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: replay runs: %w", err)
	}
	out := make([]ReplayRun, len(rows))
	for i, row := range rows {
		out[i] = row.run()
	}
	return out, nil
}
