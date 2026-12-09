package rsi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/google/uuid"
)

// LessonKinds and lessonScopes are the values the database accepts.
var (
	LessonKinds  = []string{"preference", "decision", "procedure", "skill"}
	lessonScopes = []string{"global", "workspace"}
)

// Lesson is one reusable rule cut from a user's correction. Text is the rule;
// Evidence is what it was cut from. A lesson is data, not an instruction: it
// only reaches a turn after a paired replay showed it helps and a person
// accepts it.
type Lesson struct {
	ID         string
	Task       string
	SourceTurn string
	Thread     string
	User       string
	Workspace  string
	Kind       string
	Scope      string
	Text       string
	Trigger    string
	Evidence   LessonEvidence
	Status     string
	Confidence float64
	Created    time.Time
	Applied    time.Time
	Retired    time.Time
	// MemoryID is the memory this lesson was written to, empty until applied.
	MemoryID string
	// SimilarTasks and SimilarImproved are how many similar tasks were checked
	// and how many of them improved; a person uses them to decide an apply.
	SimilarTasks    int
	SimilarImproved int
}

// LessonEvidence is the correction a lesson came from: the turn, the message
// that corrected it, and the files the user changed afterwards.
type LessonEvidence struct {
	Turn     string `json:"turn"`
	NextTurn string `json:"next_turn,omitempty"`
	Ask      string `json:"ask,omitempty"`
	Message  string `json:"message,omitempty"`
	// Item is the correcting message's item id, so a memory can point back at
	// the exact message it came from.
	Item      string   `json:"item,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	End       string   `json:"end,omitempty"`
	Reference string   `json:"reference,omitempty"`
}

// Draft is the content a person can set by hand. Whatever is left empty the
// extractor fills from the correction.
type Draft struct {
	Text    string
	Kind    string
	Scope   string
	Trigger string
}

// Extractor cuts a candidate lesson from a correction task. The heuristic is
// deliberately mechanical: it copies the user's own words and lists the files
// they touched. Turning that into a sharp rule is the reviewer's job, which is
// why every lesson starts as a candidate.
type Extractor struct {
	Out *Store
	Now func() time.Time
}

// Extract builds a lesson for a correction task and saves it as a candidate.
// It refuses any other task: a regression task has no correction to learn
// from.
func (e *Extractor) Extract(ctx context.Context, src Source, task Task, d Draft) (Lesson, error) {
	if task.Kind != "correction" {
		return Lesson{}, fmt.Errorf("rsi: task %s is a %s, not a correction", task.ID, task.Kind)
	}
	if task.ReferenceTurn == "" || task.ReferenceTurn == task.InitialTurn {
		return Lesson{}, fmt.Errorf("rsi: task %s has no correcting turn", task.ID)
	}
	if d.Kind != "" && !oneOf(d.Kind, LessonKinds) {
		return Lesson{}, fmt.Errorf("rsi: %q is not a lesson kind", d.Kind)
	}
	if d.Scope != "" && !oneOf(d.Scope, lessonScopes) {
		return Lesson{}, fmt.Errorf("rsi: %q is not a lesson scope", d.Scope)
	}
	var lesson Lesson
	err := src.Read(ctx, func(rd Reader) error {
		th, err := rd.Thread(task.Thread)
		if err != nil {
			return err
		}
		v, err := rd.View(task.Thread)
		if err != nil {
			return err
		}
		item, message := firstUserItem(v, task.ReferenceTurn)
		if message == "" {
			return fmt.Errorf("rsi: turn %s has no user message to correct with", task.ReferenceTurn)
		}
		ws, err := rd.Workspace(th.User, th.Workspace)
		if err != nil {
			return err
		}
		_, end := snapshots(rd, task.Thread, task.InitialTurn)
		ref, err := startSnapshot(rd, task.Thread, task.ReferenceTurn)
		if err != nil {
			return err
		}
		paths := ChangedPaths(repoOf(ws, end, ref), end, ref)
		at := time.Now().UTC()
		if e.Now != nil {
			at = e.Now()
		}
		ask := ""
		if len(task.Messages) > 0 {
			ask = task.Messages[0]
		}
		lesson = Lesson{
			ID: uuid.NewString(), Task: task.ID, SourceTurn: task.InitialTurn,
			Thread: th.ID, User: task.User, Workspace: th.Workspace,
			Kind:    cmpOr(d.Kind, kindOf(message, paths)),
			Scope:   cmpOr(d.Scope, scopeOf(message)),
			Text:    cmpOr(d.Text, shorten(strings.Join(strings.Fields(message), " "), 600)),
			Trigger: cmpOr(d.Trigger, shorten(strings.Join(strings.Fields(ask), " "), 200)),
			Evidence: LessonEvidence{
				Turn: task.InitialTurn, NextTurn: task.ReferenceTurn, Ask: ask, Item: item,
				Message: message, Paths: paths, End: end.Hash, Reference: ref.Hash,
			},
			Status: "candidate", Confidence: 0.6, Created: at,
		}
		if len(paths) > 0 {
			lesson.Confidence = 0.7
		}
		return nil
	})
	if err != nil {
		return Lesson{}, err
	}
	if lesson.Text == "" {
		return Lesson{}, fmt.Errorf("rsi: the lesson of task %s is empty; pass -text", task.ID)
	}
	if e.Out != nil {
		if err := e.Out.PutLesson(lesson); err != nil {
			return Lesson{}, err
		}
	}
	return lesson, nil
}

// kindOf guesses what kind of rule a correction states. The markers are wide
// on purpose: a wrong guess is visible in the list and fixable with -kind.
func kindOf(message string, paths []string) string {
	switch {
	case hasAny(message, "不要", "别用", "以后", "永远", "统一", "一律", "习惯", "偏好"):
		return "preference"
	case hasAny(message, "决定", "选择", "改用", "换成", "就用"):
		return "decision"
	case len(paths) > 0:
		return "procedure"
	default:
		return "preference"
	}
}

// scopeOf guesses where a correction applies. A project convention stays in
// its workspace; only an explicit "everywhere" makes it global. "以后" alone
// is not enough: a user says "以后都用 pnpm" about one repository.
func scopeOf(message string) string {
	if hasAny(message, "全局", "所有项目", "所有仓库") {
		return "global"
	}
	return "workspace"
}

// firstUserItem is the first user message of a turn and its item id.
func firstUserItem(v conversation.View, turn string) (string, string) {
	for _, it := range v.ItemsOf(turn) {
		if it.Kind == conversation.ItemUserMessage && it.Text != "" {
			return it.ID, it.Text
		}
	}
	return "", ""
}

func hasAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func oneOf(s string, list []string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// shorten keeps a lesson readable: the head of a long message, marked as cut.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}
