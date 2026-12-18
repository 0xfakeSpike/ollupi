package app

import (
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestACallTheDeviceDoesNotAnswerByItsDeadlineFails(t *testing.T) {
	f := setup(t)
	f.a.st = workingStore{f.st}
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	turn := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "open the shop", Device: "mac"}))
	if turn.Device != "mac" {
		t.Errorf("the turn was sent from %q", turn.Device)
	}
	now := time.Now().UTC()
	ask := func(item string, deadline time.Time) {
		err := f.st.Update(f.ctx, func(tx store.Tx) error {
			_, err := tx.Append(th.ID,
				conversation.Entry{Turn: turn.ID, Item: item, Body: conversation.ToolCall{Tool: "browser_click", Server: "browser", Response: "r"}},
				conversation.Entry{Turn: turn.ID, Item: item, Body: conversation.ClientAsked{Stage: conversation.ClientDescribe, Device: "mac", DeviceName: "Mac", Deadline: deadline}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	f.st.Update(f.ctx, func(tx store.Tx) error {
		_, err := tx.Append(th.ID, conversation.Entry{Turn: turn.ID, Body: conversation.ModelResponded{Response: "r"}})
		return err
	})
	ask("late", now.Add(-time.Second))
	ask("soon", now.Add(time.Minute))
	if got := must[[]Request](t)(f.a.DeviceRequests(f.ctx, "u", "mac")); len(got) != 2 {
		t.Fatalf("the device's calls %+v", got)
	}

	next, err := f.a.expire(f.ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	v := f.view(th.ID)
	late, _ := v.ItemOf("late")
	soon, _ := v.ItemOf("soon")
	if late.Status != conversation.Errored || !strings.Contains(late.Error, "did not answer within 2m0s") || !strings.Contains(late.Error, "nothing was done") {
		t.Errorf("the late call %s: %q", late.Status, late.Error)
	}
	if !soon.WaitsForClient() || !next.Equal(soon.Client.Deadline) {
		t.Errorf("the next deadline %v, the other call %+v", next, soon.Client)
	}
}

func TestADeviceThatCannotDescribeACallFailsItUnrun(t *testing.T) {
	f := setup(t)
	f.a.st = workingStore{f.st}
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	turn := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "press the button", Device: "mac"}))
	err := f.st.Update(f.ctx, func(tx store.Tx) error {
		_, err := tx.Append(th.ID,
			conversation.Entry{Turn: turn.ID, Body: conversation.ModelResponded{Response: "r"}},
			conversation.Entry{Turn: turn.ID, Item: "c1", Body: conversation.ToolCall{Tool: "browser_click", Server: "browser", Response: "r"}},
			conversation.Entry{Turn: turn.ID, Item: "c1", Body: conversation.ClientAsked{Stage: conversation.ClientDescribe, Device: "mac", DeviceName: "Mac", Deadline: time.Now().UTC().Add(time.Minute)}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.a.Report(f.ctx, "u", th.ID, "c1", "mac", DeviceResult{Output: "clicked"}); err != ErrNoSuchRequest {
		t.Fatalf("an undescribed call ran: %v", err)
	}
	if err := f.a.Report(f.ctx, "u", th.ID, "c1", "mac", DeviceResult{Error: "no page is open"}); err != nil {
		t.Fatal(err)
	}
	if it, _ := f.view(th.ID).ItemOf("c1"); it.Status != conversation.Errored || it.Error != "no page is open" {
		t.Errorf("the call %s: %q", it.Status, it.Error)
	}
}

func TestSteerCancelsOnlyPendingDeviceDescriptions(t *testing.T) {
	f := setup(t)
	th := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "chat"))
	turn := sent(t)(f.a.Send(f.ctx, "u", th.ID, Input{Text: "open the shop", Device: "mac"}))
	entry := func(item string, body conversation.Body) conversation.Entry {
		return conversation.Entry{Turn: turn.ID, Item: item, Body: body}
	}
	call := conversation.ToolCall{Tool: "browser_click", Server: "browser", Response: "r"}
	if err := f.st.Update(f.ctx, func(tx store.Tx) error {
		return tx.Advance(th.ID,
			entry("", conversation.ModelResponded{Response: "r"}),
			entry("pending", call), entry("pending", conversation.ClientAsked{Stage: conversation.ClientDescribe, Device: "mac", Deadline: time.Now().Add(time.Minute)}),
			entry("sent", call), entry("sent", conversation.ToolStarted{}),
			entry("sent", conversation.ClientAsked{Stage: conversation.ClientCall, Device: "mac", Deadline: time.Now().Add(time.Minute)}))
	}); err != nil {
		t.Fatal(err)
	}
	must[conversation.Turn](t)(f.a.Steer(f.ctx, "u", th.ID, turn.ID, Input{Text: "stop clicking"}))
	v := f.view(th.ID)
	pending, _ := v.ItemOf("pending")
	sentCall, _ := v.ItemOf("sent")
	if pending.Status != conversation.Declined || !sentCall.WaitsForClient() {
		t.Fatalf("pending %s, sent %s", pending.Status, sentCall.Status)
	}
	if err := f.a.Describe(f.ctx, "u", th.ID, "pending", "mac", "Click Buy", "shop.example"); err != ErrNoSuchRequest {
		t.Fatalf("late description: %v", err)
	}
	if err := f.a.Report(f.ctx, "u", th.ID, "sent", "mac", DeviceResult{Output: "clicked"}); err != nil {
		t.Fatal(err)
	}
	if got := f.view(th.ID).Waiting(); got != conversation.WaitNone {
		t.Fatalf("still waiting: %v", got)
	}
}
