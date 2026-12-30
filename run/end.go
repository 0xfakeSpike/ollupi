package run

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
)

const stoppedWithParent = "stopped with the turn that launched it"

// Settle releases suspended turns and completes final answers without
// queueing another agent step. Only executable work needs a new slot.
func (x *Execution) Settle(ctx context.Context) (bool, error) {
	var s *step
	err := x.runner.st.Read(ctx, func(rd store.Reader) (err error) { s, err = x.next(rd); return err })
	if err != nil || s == nil {
		return false, err
	}
	switch s.action.(type) {
	case agent.Wait:
		return false, nil
	case agent.Finish:
		s.workspace = x.last
		return x.runner.finish(ctx, s)
	}
	return true, nil
}

// Timeout rechecks the last durable decision under the writer lock.
// A committed answer or suspension wins a race with the deadline.
func (x *Execution) Timeout(tx store.Tx, reason string) error {
	s, err := x.next(tx)
	if err != nil || s == nil {
		return err
	}
	switch s.action.(type) {
	case agent.Wait:
		return nil
	case agent.Finish:
		return endTurn(tx, x.thread, x.turn, conversation.Completed, "", x.runner.profile)
	}
	return EndTurn(tx, x.thread, x.turn, conversation.Failed, reason)
}

// A lifecycle snapshot can take time. Revalidate the decision in the same
// transaction that ends the turn, without holding the writer during I/O.
func (r *Runner) finish(ctx context.Context, s *step) (resume bool, err error) {
	r.turnEnded(ctx, s, conversation.Completed)
	err = r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.WorkingView(s.th.ID)
		if err != nil {
			return err
		}
		active, ok := v.Active()
		if !ok || active.ID != s.turn.ID {
			return nil
		}
		if _, done := agent.Next(v, s.role).(agent.Finish); !done {
			resume = true
			return nil
		}
		return endTurn(tx, s.th.ID, s.turn.ID, conversation.Completed, "", r.profile)
	})
	return resume, err
}

// End ends the thread's active turn. EndTurn ends only the turn named, so a
// failure recorded for one turn cannot land on the next queued one; an empty
// turn means the active one.
func End(tx store.Tx, thread string, status conversation.End, reason string) error {
	return EndTurn(tx, thread, "", status, reason)
}

func EndTurn(tx store.Tx, thread, expected string, status conversation.End, reason string) error {
	return endTurn(tx, thread, expected, status, reason, nil)
}

func endTurn(tx store.Tx, thread, expected string, status conversation.End, reason string, profile Profile) error {
	th, err := tx.Thread(thread)
	if err != nil {
		return err
	}
	v, err := tx.WorkingView(thread)
	if err != nil {
		return err
	}
	turn, ok := v.Active()
	if !ok {
		return nil
	}
	if expected != "" && turn.ID != expected {
		// The turn the caller ran has ended (an interrupt, a report); the
		// active one is a different, queued turn that was never run.
		return nil
	}
	items := v.ItemsOf(turn.ID)
	for _, it := range items {
		if !it.AwaitsReport() {
			continue
		}
		if it.Child != "" {
			err = End(tx, it.Child, conversation.Interrupted, stoppedWithParent)
		} else {
			err = ReportTask(tx, it.Task, tool.Result{Error: stoppedWithParent})
		}
		if err != nil {
			return err
		}
	}
	why := reason
	if why == "" {
		why = "the turn ended before the call did"
	}
	var entries []conversation.Entry
	for _, it := range items {
		switch {
		case it.WaitsForInput():
			entries = append(entries, conversation.Entry{Turn: turn.ID, Item: it.ID, Body: conversation.Answered{Skipped: true}})
		case it.Open():
			entries = append(entries, conversation.Entry{Turn: turn.ID, Item: it.ID, Body: conversation.ToolResult{Declined: true, Error: why}})
		}
	}
	entries = append(entries, conversation.Entry{Turn: turn.ID, Body: conversation.TurnEnded{Status: status, Reason: reason}})
	if err := tx.Advance(thread, entries...); err != nil {
		return err
	}
	if th.Parent != "" {
		return report(tx, th, v, turn, status, reason)
	}
	if status == conversation.Completed && profile != nil {
		return profile.Completed(tx, th, v)
	}
	return nil
}

func report(tx store.Tx, th store.Thread, v conversation.View, turn conversation.Turn, status conversation.End, reason string) error {
	parent, err := tx.WorkingView(th.Parent)
	if err != nil {
		return err
	}
	launch, _ := parent.ItemOf(th.ParentItem)
	if !launch.AwaitsReport() {
		return nil
	}
	body := conversation.ChildReported{Launch: th.ParentItem, Child: th.ID}
	// The verification brief includes quoted user messages. Only send the
	// short task title back to the parent and the desktop report card.
	if th.Role == string(agent.VerifySub) {
		body.Task = th.Title
		if body.Task == "" {
			body.Task = "Verify"
		}
	}
	var answer string
	for _, it := range v.ItemsOf(turn.ID) {
		switch {
		case it.Kind == conversation.ItemUserMessage && body.Task == "":
			body.Task = it.Text
		case it.Kind == conversation.ItemAgentMessage:
			answer = it.Text
		}
	}
	if status == conversation.Completed {
		body.Output, _ = json.Marshal(answer)
	} else {
		body.Error = reason
	}
	return tx.Advance(th.Parent, conversation.Entry{Turn: launch.Turn, Item: uuid.NewString(), Body: body})
}
