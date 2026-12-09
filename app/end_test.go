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
