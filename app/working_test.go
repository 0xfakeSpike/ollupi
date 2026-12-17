package app

import (
	"context"
	"errors"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

// Only the app is guarded. Fixtures can still use full views to seed the
// conversation and verify that earlier turns survived the operation.
type workingStore struct{ store.Store }
type workingReader struct{ store.Reader }
type workingTx struct{ store.Tx }

func (s workingStore) Read(ctx context.Context, fn func(store.Reader) error) error {
	return s.Store.Read(ctx, func(r store.Reader) error { return fn(workingReader{r}) })
}

func (s workingStore) Update(ctx context.Context, fn func(store.Tx) error) error {
	return s.Store.Update(ctx, func(tx store.Tx) error { return fn(workingTx{tx}) })
}

var errFullHistory = errors.New("active turn operation requested full history")

func (workingReader) View(string) (conversation.View, error) {
	return conversation.View{}, errFullHistory
}
func (workingTx) View(string) (conversation.View, error) { return conversation.View{}, errFullHistory }
func (workingTx) Append(string, ...conversation.Entry) (conversation.View, error) {
	return conversation.View{}, errFullHistory
}

func TestActiveRequestsDoNotLoadClosedTurns(t *testing.T) {
	f := setup(t)
	f.a.st = workingStore{f.st}
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	send := func(text string) conversation.Turn {
		return sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: text}))
	}
	old := send("first")
	if err := f.a.Interrupt(f.ctx, "u", th.ID, old.ID); err != nil {
		t.Fatal(err)
	}
	active := send("second")
	next := send("third")
	call := f.waitOnApproval(th.ID, active)
	for _, id := range []string{"", th.ID} {
		requests := must[[]Request](t)(f.a.Requests(f.ctx, "u", id))
		if len(requests) != 1 || requests[0].Item.ID != call.ID {
			t.Fatalf("requests for %q: %+v", id, requests)
		}
	}
	if err := f.a.Decide(f.ctx, "u", th.ID, call.Approval.Approval, conversation.Decline); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Interrupt(f.ctx, "u", th.ID, active.ID); err != nil {
		t.Fatal(err)
	}
	v := f.view(th.ID)
	if current, ok := v.Active(); !ok || current.ID != next.ID || len(v.Turns) != 3 || len(v.ItemsOf(old.ID)) != 1 {
		t.Fatalf("unexpected history after interrupt: %+v", v.Turns)
	}
}
