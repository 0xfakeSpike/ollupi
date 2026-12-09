package rsi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

// Task is a replayable case cut from a real turn.
type Task struct {
	ID             string
	SourceTurn     string
	Thread         string
	User           string
	Kind           string
	Track          string
	Split          string
	InitialTurn    string
	InitialPhase   store.SnapshotPhase
	InitialHash    string
	ReferenceTurn  string
	ReferencePhase store.SnapshotPhase
	ReferenceHash  string
	Messages       []string
	Checks         json.RawMessage
	Status         string
	At             time.Time
}

// TaskMaker cuts a task card from the runtime's turn and snapshots. It only
// reads the runtime; the card goes to the RSI database.
type TaskMaker struct {
	Out *Store
	Now func() time.Time
}

// Make builds a draft task for turn. A corrected turn uses the next turn's
// start snapshot as the reference; a turn with no workspace change uses its
// own end snapshot as a regression task.
func (m *TaskMaker) Make(ctx context.Context, src Source, user, thread, turn, split, track string) (Task, error) {
	if split == "" {
		split = "train"
	}
	if track == "" {
		track = "execution"
	}
	if m.Out != nil {
		existing, err := m.Out.TaskForSource(turn)
		switch {
		case err == nil:
			return Task{}, fmt.Errorf("rsi: turn %s already has task %s (%s); one turn is one card", turn, existing.ID, existing.Status)
		case !errors.Is(err, ErrNotFound):
			return Task{}, err
		}
	}
	var task Task
	err := src.Read(ctx, func(rd Reader) error {
		th, err := rd.Thread(thread)
		if err != nil {
			return err
		}
		if th.User != user {
			return fmt.Errorf("rsi: thread %s is not %s's", thread, user)
		}
		if th.Parent != "" {
			return fmt.Errorf("rsi: thread %s is a subagent's", thread)
		}
		v, err := rd.View(thread)
		if err != nil {
			return err
		}
		if _, ok := v.TurnOf(turn); !ok {
			return fmt.Errorf("rsi: turn %s is not in %s", turn, th.ID)
		}
		start, end := snapshots(rd, th.ID, turn)
		if start.Hash == "" || !start.Replayable || start.Head == "" {
			return fmt.Errorf("rsi: turn %s did not start clean; only a clean commit can be a benchmark start", turn)
		}
		reference, referenceTurn := end, turn
		kind := "regression"
		if next, nextText := nextUser(v, turn); next != "" {
			if nextStart, err := startSnapshot(rd, th.ID, next); err == nil {
				switch {
				case !nextStart.Replayable:
					// A correction whose fix was not committed has no reference
					// state a replay can reach: the next turn did not start clean.
					if Classify(nextText) == Correction {
						return fmt.Errorf("rsi: the turn after %s did not start clean; commit the fix to make this a task", turn)
					}
				case nextStart.Hash != end.Hash:
					reference, referenceTurn, kind = nextStart, next, "correction"
				}
			}
		}
		if reference.Hash == "" || !reference.Replayable {
			reference, referenceTurn = start, turn
		}
		messages := userMessages(v, turn)
		if len(messages) == 0 {
			return fmt.Errorf("rsi: turn %s has no user message", turn)
		}
		at := time.Now().UTC()
		if m.Now != nil {
			at = m.Now()
		}
		task = Task{
			ID: uuid.NewString(), SourceTurn: turn, Thread: th.ID, User: user,
			Kind: kind, Track: track, Split: split,
			InitialTurn: turn, InitialPhase: store.SnapshotStart, InitialHash: start.Hash,
			ReferenceTurn: referenceTurn, ReferencePhase: reference.Phase, ReferenceHash: reference.Hash,
			Messages: messages, Checks: json.RawMessage("[]"), Status: "draft", At: at,
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	if m.Out != nil {
		if err := m.Out.PutTask(task); err != nil {
			return Task{}, err
		}
	}
	return task, nil
}

func userMessages(v conversation.View, turn string) []string {
	var out []string
	for _, it := range v.ItemsOf(turn) {
		if it.Kind == conversation.ItemUserMessage && it.Text != "" {
			out = append(out, it.Text)
		}
	}
	return out
}
