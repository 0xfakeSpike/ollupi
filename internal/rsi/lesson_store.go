package rsi

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type lessonRow struct {
	ID              string
	TaskID          string
	SourceTurn      string
	ThreadID        string
	UserID          string
	WorkspaceID     string
	Kind            string
	Scope           string
	Text            string
	Trigger         string
	Evidence        string
	Status          string
	Confidence      float64
	CreatedAt       time.Time
	AppliedAt       *time.Time
	RetiredAt       *time.Time
	MemoryID        string
	SimilarTasks    int
	SimilarImproved int
}

func (row lessonRow) lesson() (Lesson, error) {
	var evidence LessonEvidence
	if err := json.Unmarshal([]byte(row.Evidence), &evidence); err != nil {
		return Lesson{}, fmt.Errorf("rsi: the evidence of lesson %s: %w", row.ID, err)
	}
	out := Lesson{
		ID: row.ID, Task: row.TaskID, SourceTurn: row.SourceTurn, Thread: row.ThreadID,
		User: row.UserID, Workspace: row.WorkspaceID, Kind: row.Kind, Scope: row.Scope,
		Text: row.Text, Trigger: row.Trigger, Evidence: evidence, Status: row.Status,
		Confidence: row.Confidence, Created: row.CreatedAt,
		MemoryID: row.MemoryID, SimilarTasks: row.SimilarTasks, SimilarImproved: row.SimilarImproved,
	}
	if row.AppliedAt != nil {
		out.Applied = *row.AppliedAt
	}
	if row.RetiredAt != nil {
		out.Retired = *row.RetiredAt
	}
	return out, nil
}

const lessonColumns = `id, task_id, source_turn, thread_id, user_id, workspace_id, kind, scope,
	text, trigger, evidence, status, confidence, created_at, applied_at, retired_at,
	memory_id, similar_tasks, similar_improved`

func (s *Store) PutLesson(l Lesson) error {
	if l.ID == "" {
		return errors.New("rsi: a lesson needs an id")
	}
	if !oneOf(l.Kind, LessonKinds) {
		return fmt.Errorf("rsi: %q is not a lesson kind", l.Kind)
	}
	if !oneOf(l.Scope, lessonScopes) {
		return fmt.Errorf("rsi: %q is not a lesson scope", l.Scope)
	}
	if l.Status == "" {
		l.Status = "candidate"
	}
	if l.Created.IsZero() {
		l.Created = time.Now().UTC()
	}
	evidence, err := json.Marshal(l.Evidence)
	if err != nil {
		return err
	}
	err = s.g.Exec(`INSERT INTO lessons(id, task_id, source_turn, thread_id, user_id, workspace_id,
		kind, scope, text, trigger, evidence, status, confidence, created_at, applied_at, retired_at,
		memory_id, similar_tasks, similar_improved)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?)`,
		l.ID, l.Task, l.SourceTurn, l.Thread, l.User, l.Workspace,
		l.Kind, l.Scope, l.Text, l.Trigger, string(evidence), l.Status, l.Confidence, l.Created,
		l.MemoryID, l.SimilarTasks, l.SimilarImproved).Error
	if err != nil {
		return fmt.Errorf("rsi: lesson %s: %w", l.ID, err)
	}
	return nil
}

func (s *Store) Lesson(id string) (Lesson, error) {
	var row lessonRow
	err := s.g.Raw(`SELECT `+lessonColumns+` FROM lessons WHERE id = ?`, id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Lesson{}, ErrNotFound
	}
	if err != nil {
		return Lesson{}, fmt.Errorf("rsi: lesson %s: %w", id, err)
	}
	return row.lesson()
}

// Lessons lists the newest lessons, optionally only those in one status.
func (s *Store) Lessons(status string, limit int) ([]Lesson, error) {
	if limit <= 0 {
		limit = 20
	}
	query := `SELECT ` + lessonColumns + ` FROM lessons`
	var args []any
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	var rows []lessonRow
	if err := s.g.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("rsi: lessons: %w", err)
	}
	out := make([]Lesson, len(rows))
	for i, row := range rows {
		l, err := row.lesson()
		if err != nil {
			return nil, err
		}
		out[i] = l
	}
	return out, nil
}

// LessonsForTask is the lessons cut from one task card.
func (s *Store) LessonsForTask(task string) ([]Lesson, error) {
	var rows []lessonRow
	err := s.g.Raw(`SELECT `+lessonColumns+` FROM lessons WHERE task_id = ? ORDER BY created_at DESC`, task).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: lessons of task %s: %w", task, err)
	}
	out := make([]Lesson, len(rows))
	for i, row := range rows {
		l, err := row.lesson()
		if err != nil {
			return nil, err
		}
		out[i] = l
	}
	return out, nil
}

// LessonStatuses are the states a lesson moves through.
var LessonStatuses = []string{"candidate", "active", "retired"}

// LessonCounts is the number of lessons in each status.
func (s *Store) LessonCounts() (map[string]int, error) {
	var rows []struct {
		Status string
		N      int
	}
	err := s.g.Raw(`SELECT status, count(*) AS n FROM lessons GROUP BY status`).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: lesson counts: %w", err)
	}
	out := map[string]int{}
	for _, row := range rows {
		out[row.Status] = row.N
	}
	return out, nil
}

// LessonApplied is how many lessons were written into a memory.
func (s *Store) LessonApplied() (int, error) {
	var n int
	err := s.g.Raw(`SELECT count(*) FROM lessons WHERE memory_id <> ''`).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("rsi: applied lessons: %w", err)
	}
	return n, nil
}

// SetLessonMemory records the memory a lesson was written to. An empty id
// clears it, which is what un-applying does.
func (s *Store) SetLessonMemory(id, memoryID string) error {
	res := s.g.Exec(`UPDATE lessons SET memory_id = ? WHERE id = ?`, memoryID, id)
	if res.Error != nil {
		return fmt.Errorf("rsi: lesson %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetLessonSimilar records how many similar tasks were checked and how many
// of them improved.
func (s *Store) SetLessonSimilar(id string, tasks, improved int) error {
	res := s.g.Exec(`UPDATE lessons SET similar_tasks = ?, similar_improved = ? WHERE id = ?`, tasks, improved, id)
	if res.Error != nil {
		return fmt.Errorf("rsi: lesson %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetLessonStatus moves a lesson between candidate, active and retired. Only
// a paired replay or a person moves an active lesson.
func (s *Store) SetLessonStatus(id, status string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var res *gorm.DB
	switch status {
	case "candidate":
		res = s.g.Exec(`UPDATE lessons SET status = 'candidate', applied_at = NULL, retired_at = NULL WHERE id = ?`, id)
	case "active":
		res = s.g.Exec(`UPDATE lessons SET status = 'active', applied_at = ? WHERE id = ?`, at, id)
	case "retired":
		res = s.g.Exec(`UPDATE lessons SET status = 'retired', retired_at = ? WHERE id = ?`, at, id)
	default:
		return fmt.Errorf("rsi: %q is not a lesson status", status)
	}
	if res.Error != nil {
		return fmt.Errorf("rsi: lesson %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
