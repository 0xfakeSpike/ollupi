package rsi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/store"
)

// Reader is the part of the runtime's store the labeler needs. Taking it as a
// small interface keeps the RSI from depending on every store method.
type Reader interface {
	EndedTurns(user string, after memory.Cursor, limit int) ([]memory.Cursor, error)
	Thread(id string) (store.Thread, error)
	Workspace(user, id string) (account.Workspace, error)
	View(thread string) (conversation.View, error)
	Snapshots(thread, turn string) ([]store.Snapshot, error)
}

// Source runs one read transaction over the runtime's store.
type Source interface {
	Read(ctx context.Context, fn func(Reader) error) error
}

// Labeler reads the runtime's ended turns and records what happened to each.
// It only reads the runtime; its outcomes go to the RSI database.
type Labeler struct {
	Out *Store
	Now func() time.Time
}

// Summary is what one labeling run produced.
type Summary struct {
	Turns     int
	Accepted  int
	Corrected int
	Failed    int
	Unknown   int
}

func (l *Labeler) Run(ctx context.Context, src Source, user string) (Summary, error) {
	var outcomes []Outcome
	err := src.Read(ctx, func(rd Reader) error {
		cursor := memory.Cursor{}
		for {
			ended, err := rd.EndedTurns(user, cursor, 200)
			if err != nil {
				return err
			}
			for _, c := range ended {
				if o, ok, err := l.outcome(rd, user, c); err != nil {
					return err
				} else if ok {
					outcomes = append(outcomes, o)
				}
			}
			if len(ended) < 200 {
				return nil
			}
			cursor = ended[len(ended)-1]
		}
	})
	if err != nil {
		return Summary{}, err
	}
	var sum Summary
	for _, o := range outcomes {
		sum.Turns++
		switch o.Label {
		case Accepted:
			sum.Accepted++
		case Corrected:
			sum.Corrected++
		case Failed:
			sum.Failed++
		default:
			sum.Unknown++
		}
		if l.Out != nil {
			if err := l.Out.Put(o); err != nil {
				return sum, err
			}
		}
	}
	return sum, nil
}

func (l *Labeler) outcome(rd Reader, user string, c memory.Cursor) (Outcome, bool, error) {
	th, err := rd.Thread(c.Thread)
	if errors.Is(err, store.ErrNotFound) {
		return Outcome{}, false, nil
	}
	if err != nil {
		return Outcome{}, false, err
	}
	if th.Parent != "" {
		return Outcome{}, false, nil
	}
	ws, err := rd.Workspace(user, th.Workspace)
	if errors.Is(err, store.ErrNotFound) {
		return Outcome{}, false, nil
	}
	if err != nil {
		return Outcome{}, false, err
	}
	if ws.Kind != account.ProjectWorkspace {
		return Outcome{}, false, nil
	}
	v, err := rd.View(c.Thread)
	if errors.Is(err, store.ErrNotFound) {
		return Outcome{}, false, nil
	}
	if err != nil {
		return Outcome{}, false, err
	}
	turn, ok := v.TurnOf(c.Turn)
	if !ok || turn.Ended == nil || turn.CronJob != "" {
		return Outcome{}, false, nil
	}
	next, nextText := nextUser(v, c.Turn)

	_, end := snapshots(rd, c.Thread, c.Turn)
	nextStart := store.Snapshot{}
	if next != "" {
		nextStart, _ = startSnapshot(rd, c.Thread, next)
	}
	known := end.Hash != "" && nextStart.Hash != ""
	changed := known && end.Hash != nextStart.Hash

	class := Classify(nextText)
	label, confidence := decide(turn.Ended.Status, class, changed, next != "")
	var paths []string
	if known {
		paths = ChangedPaths(repoOf(ws, end, nextStart), end, nextStart)
	}
	at := time.Now().UTC()
	if l.Now != nil {
		at = l.Now()
	}
	return Outcome{
		Turn: c.Turn, Thread: c.Thread, User: user, Label: label, Confidence: confidence,
		Layer: "unknown", At: at,
		Evidence: Evidence{
			Status: string(turn.Ended.Status), NextTurn: next, MessageClass: class,
			WorkspaceChanged: changed, Snapshots: known, Paths: paths,
			End: end.Hash, NextStart: nextStart.Hash,
		},
	}, true, nil
}

func snapshots(rd Reader, thread, turn string) (store.Snapshot, store.Snapshot) {
	snaps, err := rd.Snapshots(thread, turn)
	if err != nil {
		return store.Snapshot{}, store.Snapshot{}
	}
	var start, end store.Snapshot
	for _, s := range snaps {
		switch s.Phase {
		case store.SnapshotStart:
			start = s
		case store.SnapshotEnd:
			end = s
		}
	}
	return start, end
}

func startSnapshot(rd Reader, thread, turn string) (store.Snapshot, error) {
	snaps, err := rd.Snapshots(thread, turn)
	if err != nil {
		return store.Snapshot{}, err
	}
	for _, s := range snaps {
		if s.Phase == store.SnapshotStart {
			return s, nil
		}
	}
	return store.Snapshot{}, fmt.Errorf("rsi: turn %s has no start snapshot", turn)
}

// nextUser is the next turn of the same thread that a person sent, and the
// message that started it. A cron turn and a subagent's turn do not count.
func nextUser(v conversation.View, turn string) (string, string) {
	index := -1
	for i, t := range v.Turns {
		if t.ID == turn {
			index = i
			break
		}
	}
	if index < 0 {
		return "", ""
	}
	for _, t := range v.Turns[index+1:] {
		if t.CronJob != "" {
			continue
		}
		for _, it := range v.ItemsOf(t.ID) {
			if it.Kind == conversation.ItemUserMessage {
				return t.ID, it.Text
			}
		}
	}
	return "", ""
}

func decide(status conversation.End, class Class, changed, hasNext bool) (Label, float64) {
	switch status {
	case conversation.Failed, conversation.Interrupted:
		return Failed, 0.9
	}
	if !hasNext {
		return Unknown, 0.5
	}
	if class == Correction {
		return Corrected, 0.8
	}
	if changed {
		return Corrected, 0.6
	}
	if class == Acknowledgment {
		return Accepted, 0.6
	}
	if class == Other || class == Question {
		// The user moved on without changing anything: weak acceptance, not a
		// fact. The report shows the class so a person can filter it.
		return Accepted, 0.4
	}
	return Unknown, 0.5
}
