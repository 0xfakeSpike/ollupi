package app

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/store"
)

// A worker that failed reports the turn it ran, not whatever turn happens to
// be active by then: an interrupt can end the running turn and make the next
// queued one active before the scheduler records the failure.
func TestAFailureStaysOnTheTurnItRan(t *testing.T) {
	f := setup(t)
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	first := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "one"}))
	second := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "two"}))
	if first.ID == second.ID {
		t.Fatal("the second message did not queue a turn of its own")
	}
	if err := f.a.Interrupt(f.ctx, "u", th.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	// The scheduler now records the failure of the turn it ran.
	if err := f.st.Update(f.ctx, func(tx store.Tx) error {
		return run.EndTurn(tx, th.ID, first.ID, conversation.Failed, "the model failed")
	}); err != nil {
		t.Fatal(err)
	}
	var v conversation.View
	if err := f.st.Read(f.ctx, func(r store.Reader) (err error) {
		v, err = r.View(th.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	active, ok := v.Active()
	if !ok || active.ID != second.ID {
		t.Fatalf("active turn %+v, want %s", active, second.ID)
	}
	if active.Ended != nil {
		t.Errorf("the queued turn was ended: %+v", active.Ended)
	}
	for _, turn := range v.Turns {
		if turn.ID == first.ID && (turn.Ended == nil || turn.Ended.Status != conversation.Interrupted) {
			t.Errorf("the running turn ended as %+v", turn.Ended)
		}
	}
}

func TestLateSteerQueuesOnceBehindOtherWork(t *testing.T) {
	f := setup(t)
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	first := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "one"}))
	second := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "two"}))
	if err := f.st.Update(f.ctx, func(tx store.Tx) error { return run.EndTurn(tx, th.ID, first.ID, conversation.Completed, "") }); err != nil {
		t.Fatal(err)
	}
	in := Input{RequestID: "late", Text: "follow up", Device: "device"}
	late := must[conversation.Turn](t)(f.a.Steer(f.ctx, "u", th.ID, first.ID, in))
	retry := must[conversation.Turn](t)(f.a.Steer(f.ctx, "u", th.ID, first.ID, in))
	v := f.view(th.ID)
	active, _ := v.Active()
	if active.ID != second.ID || len(v.Turns) != 3 || late.ID != v.Turns[2].ID || retry.ID != late.ID || late.Device != "device" || len(v.ItemsOf(late.ID)) != 1 {
		t.Fatalf("late steer: %+v", v)
	}
	if err := f.a.Interrupt(f.ctx, "u", th.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Steer(f.ctx, "u", th.ID, second.ID, Input{Text: "don't restart"}); err == nil || len(f.view(th.ID).Turns) != 3 {
		t.Fatal("interrupted turn restarted")
	}
}

func TestLateSteerOnIdleThreadSurvivesSubsequentCompletions(t *testing.T) {
	f := setup(t)
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	first := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "one", RequestID: "start"}))
	complete := func(id string) {
		if err := f.st.Update(f.ctx, func(tx store.Tx) error { return run.EndTurn(tx, th.ID, id, conversation.Completed, "") }); err != nil {
			t.Fatal(err)
		}
	}
	complete(first.ID)
	in := Input{Text: "more", RequestID: "s"}
	late := must[conversation.Turn](t)(f.a.Steer(f.ctx, "u", th.ID, first.ID, in))
	if active, ok := f.view(th.ID).Active(); !ok || active.ID != late.ID {
		t.Fatal("no runnable follow-up")
	}
	complete(late.ID)
	other := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "other"}))
	if _, err := f.a.Steer(f.ctx, "u", th.ID, other.ID, in); err == nil {
		t.Fatal("reused request on another turn")
	}
	complete(other.ID)
	retry := must[conversation.Turn](t)(f.a.Steer(f.ctx, "u", th.ID, first.ID, in))
	if retry.ID != late.ID || len(f.view(th.ID).Turns) != 3 {
		t.Fatal("retry created new work")
	}
}
