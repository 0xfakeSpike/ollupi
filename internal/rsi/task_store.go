package rsi

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/store"
	"gorm.io/gorm"
)

type taskRow struct {
	ID             string
	SourceTurn     string
	ThreadID       string
	UserID         string
	Kind           string
	Track          string
	Split          string
	InitialTurn    string
	InitialPhase   string
	InitialHash    string
	ReferenceTurn  string
	ReferencePhase string
	ReferenceHash  string
	Messages       string
	Checks         string
	Status         string
	CreatedAt      time.Time
}

const taskColumns = `id, source_turn, thread_id, user_id, kind, track, split,
	initial_turn, initial_phase, initial_hash, reference_turn, reference_phase, reference_hash,
	messages, checks, status, created_at`

func (row taskRow) task() (Task, error) {
	var messages []string
	if err := json.Unmarshal([]byte(row.Messages), &messages); err != nil {
		return Task{}, fmt.Errorf("rsi: the messages of task %s: %w", row.ID, err)
	}
	checks := json.RawMessage(row.Checks)
	if len(checks) == 0 {
		checks = json.RawMessage("[]")
	}
	return Task{
		ID: row.ID, SourceTurn: row.SourceTurn, Thread: row.ThreadID, User: row.UserID,
		Kind: row.Kind, Track: row.Track, Split: row.Split,
		InitialTurn: row.InitialTurn, InitialPhase: store.SnapshotPhase(row.InitialPhase), InitialHash: row.InitialHash,
		ReferenceTurn: row.ReferenceTurn, ReferencePhase: store.SnapshotPhase(row.ReferencePhase), ReferenceHash: row.ReferenceHash,
		Messages: messages, Checks: checks, Status: row.Status, At: row.CreatedAt,
	}, nil
}

func (s *Store) PutTask(t Task) error {
	messages, err := json.Marshal(t.Messages)
	if err != nil {
		return err
	}
	checks := t.Checks
	if len(checks) == 0 {
		checks = json.RawMessage("[]")
	}
	if t.At.IsZero() {
		t.At = time.Now().UTC()
	}
	err = s.g.Exec(`INSERT INTO task_cards(id, source_turn, thread_id, user_id, kind, track, split,
		initial_turn, initial_phase, initial_hash, reference_turn, reference_phase, reference_hash,
		messages, checks, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.SourceTurn, t.Thread, t.User, t.Kind, t.Track, t.Split,
		t.InitialTurn, string(t.InitialPhase), t.InitialHash,
		t.ReferenceTurn, string(t.ReferencePhase), t.ReferenceHash,
		string(messages), string(checks), t.Status, t.At).Error
	if err != nil {
		return fmt.Errorf("rsi: task %s: %w", t.ID, err)
	}
	return nil
}

// SetChecks replaces a task's checks. It is how a draft gets its first real
// judge; the list is parsed so a typo is caught before a replay.
func (s *Store) SetChecks(id string, checks json.RawMessage) error {
	if len(checks) == 0 {
		checks = json.RawMessage("[]")
	}
	var parsed []Check
	if err := json.Unmarshal(checks, &parsed); err != nil {
		return fmt.Errorf("rsi: checks of task %s: %w", id, err)
	}
	res := s.g.Exec(`UPDATE task_cards SET checks = ? WHERE id = ?`, string(checks), id)
	if res.Error != nil {
		return fmt.Errorf("rsi: checks of task %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// TaskStatuses are the states a task card moves through. A draft is cut from a
// turn but not trusted yet; a person approves it, or retires it.
var TaskStatuses = []string{"draft", "approved", "retired"}

// SetTaskStatus moves a task between draft, approved and retired.
func (s *Store) SetTaskStatus(id, status string) error {
	if !oneOf(status, TaskStatuses) {
		return fmt.Errorf("rsi: %q is not a task status", status)
	}
	res := s.g.Exec(`UPDATE task_cards SET status = ? WHERE id = ?`, status, id)
	if res.Error != nil {
		return fmt.Errorf("rsi: task %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// TaskForSource is the card already cut from a turn, if any. One turn is one
// case; a second card would only repeat it with a different id.
func (s *Store) TaskForSource(sourceTurn string) (Task, error) {
	var row taskRow
	err := s.g.Raw(`SELECT `+taskColumns+` FROM task_cards WHERE source_turn = ? ORDER BY created_at DESC`, sourceTurn).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("rsi: the task of turn %s: %w", sourceTurn, err)
	}
	return row.task()
}

// TaskCounts is the number of tasks in each status.
func (s *Store) TaskCounts() (map[string]int, error) {
	var rows []struct {
		Status string
		N      int
	}
	err := s.g.Raw(`SELECT status, count(*) AS n FROM task_cards GROUP BY status`).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: task counts: %w", err)
	}
	out := map[string]int{}
	for _, row := range rows {
		out[row.Status] = row.N
	}
	return out, nil
}

func (s *Store) Task(id string) (Task, error) {
	var row taskRow
	err := s.g.Raw(`SELECT `+taskColumns+` FROM task_cards WHERE id = ?`, id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("rsi: task %s: %w", id, err)
	}
	return row.task()
}

func (s *Store) Tasks(limit int) ([]Task, error) {
	var rows []taskRow
	err := s.g.Raw(`SELECT `+taskColumns+` FROM task_cards ORDER BY created_at DESC LIMIT ?`, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: tasks: %w", err)
	}
	out := make([]Task, len(rows))
	for i, row := range rows {
		task, err := row.task()
		if err != nil {
			return nil, err
		}
		out[i] = task
	}
	return out, nil
}
