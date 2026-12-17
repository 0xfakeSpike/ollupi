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
