package rsi

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

// maxMemoryRunes is the most text a memory holds; it mirrors memory's own
// limit and is repeated here so the error names the lesson.
const maxMemoryRunes = 4000

// ApplyMemory writes an active lesson into the user's memory as a note the
// agent recalls. It is the only write the RSI makes to the runtime store, and
// it is always a person's decision: the lesson must be active and is applied
// under a topic, never silently.
//
// Returns the memory's id. The caller records it on the lesson with
// SetLessonMemory, so applying twice updates the same note.
func ApplyMemory(ctx context.Context, st store.Store, lesson Lesson, topic string, now time.Time) (string, error) {
	if lesson.Status != "active" {
		return "", fmt.Errorf("rsi: lesson %s is %s; verify and activate it before applying", lesson.ID, lesson.Status)
	}
	if lesson.User == "" {
		return "", errors.New("rsi: the lesson has no user")
	}
	if lesson.Kind == "skill" {
		return "", errors.New("rsi: a skill lesson is not a memory; skill proposals are not implemented yet, write the skill by hand")
	}
	kind, ok := memoryKind(lesson.Kind)
	if !ok {
		return "", fmt.Errorf("rsi: %q has no memory kind", lesson.Kind)
	}
	place := memory.GlobalPlace
	if lesson.Scope == "workspace" {
		if lesson.Workspace == "" {
			return "", errors.New("rsi: a workspace lesson needs a workspace")
		}
		place = memory.Local(lesson.Workspace)
	}
	text := strings.TrimSpace(lesson.Text)
	if n := utf8.RuneCountInString(text); n == 0 || n > maxMemoryRunes {
		return "", fmt.Errorf("rsi: the lesson text has %d characters; a memory holds 1 to %d", n, maxMemoryRunes)
	}
	if topic == "" {
		topic = DefaultTopic(lesson)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var id string
	err := st.Update(ctx, func(tx store.Tx) error {
		there, err := tx.Memories(lesson.User, place)
		if err != nil {
			return err
		}
		var current *memory.Memory
		if lesson.MemoryID != "" {
			m, err := tx.Memory(lesson.User, lesson.MemoryID)
			switch {
			case err == nil:
				current = &m
			case errors.Is(err, store.ErrNotFound):
			default:
				return err
			}
		}
		for _, m := range there {
			if current != nil && m.ID == current.ID {
				continue
			}
			if m.Topic == topic && m.Status != memory.Forgotten {
				return fmt.Errorf("rsi: a memory titled %q already exists in %s; pass -topic to keep both", topic, placeName(place))
			}
		}
		if current != nil {
			if current.Status == memory.Forgotten {
				return fmt.Errorf("rsi: the user forgot memory %s; not applying this lesson again", current.ID)
			}
			current.Text, current.Topic, current.Kind = text, topic, kind
			current.Place, current.Status, current.Updated = place, memory.Active, now
			if place.Scope == memory.Global {
				if current.Origin == "" {
					current.Origin = lesson.Workspace
				}
			} else {
				current.Origin = ""
			}
			current.UserEdited = false
			if current.Created.IsZero() {
				current.Created = now
			}
			if err := tx.PutMemory(*current); err != nil {
				return err
			}
			id = current.ID
			return nil
		}
		id = uuid.NewString()
		m := memory.Memory{
			ID: id, User: lesson.User, Place: place, Topic: topic, Kind: kind, Text: text,
			Status: memory.Active, Created: now, Updated: now,
			Sources: []memory.Source{{Thread: lesson.Thread, Item: lesson.Evidence.Item}},
		}
		if place.Scope == memory.Global && lesson.Workspace != "" {
			m.Origin = lesson.Workspace
		}
		return tx.PutMemory(m)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// UnapplyMemory forgets the memory a lesson was written to. A memory the user
// already forgot is left alone.
func UnapplyMemory(ctx context.Context, st store.Store, lesson Lesson, now time.Time) error {
	if lesson.MemoryID == "" {
		return fmt.Errorf("rsi: lesson %s was never applied", lesson.ID)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return st.Update(ctx, func(tx store.Tx) error {
		m, err := tx.Memory(lesson.User, lesson.MemoryID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.Status == memory.Forgotten {
			return nil
		}
		return tx.PutMemory(memory.Forget(m, now))
	})
}

// DefaultTopic titles a memory when the person gives none: the file the
// correction touched, or the head of the request it answered.
func DefaultTopic(l Lesson) string {
	if len(l.Evidence.Paths) > 0 {
		return filepath.Base(l.Evidence.Paths[0])
	}
	words := strings.Fields(l.Trigger)
	if len(words) > 6 {
		words = words[:6]
	}
	topic := strings.Join(words, " ")
	if topic == "" {
		topic = l.Kind
	}
	return strings.TrimSpace(shorten(topic, 60))
}

func memoryKind(kind string) (memory.Kind, bool) {
	switch kind {
	case "preference":
		return memory.Preference, true
	case "decision":
		return memory.Decision, true
	case "procedure":
		return memory.Procedure, true
	}
	return "", false
}

func placeName(p memory.Place) string {
	if p.Scope == memory.Global {
		return "the global memories"
	}
	return "workspace " + p.Workspace
}
