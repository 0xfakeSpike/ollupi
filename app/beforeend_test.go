package app

import (
	"context"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestInterruptTellsTheBeforeEndObserver(t *testing.T) {
	f := setup(t)
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	turn := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "build it"}))
	var (
		thread, expected string
		status           conversation.End
	)
	f.a.SetBeforeEnd(func(_ context.Context, id, want string, end conversation.End) {
		thread, expected, status = id, want, end
	})
	if err := f.a.Interrupt(f.ctx, "u", th.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	if thread != th.ID || expected != turn.ID || status != conversation.Interrupted {
		t.Errorf("before end heard %q %q %q", thread, expected, status)
	}
}
