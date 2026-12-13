package app

import (
	"strings"
	"sync"
	"testing"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

func TestConcurrentHubStartsKeepBothMessagesAndRetryKeys(t *testing.T) {
	f := setup(t)
	hub := must[account.Workspace](t)(f.a.StartHub(f.ctx, "u"))
	ids := [2]string{uuid.NewString(), uuid.NewString()}
	var inputs [2]Input
	var rows [2]store.Thread
	var errs [2]error
	for i, id := range ids {
		upload := must[conversation.Attachment](t)(f.a.Upload(f.ctx, "u", "test.txt", "text/plain", []byte(id)))
		inputs[i] = Input{Text: id, Attachments: []AttachmentInput{{Upload: upload.ID}}}
	}
	start := func(i int) (store.Thread, error) {
		return f.a.StartWithMessage(f.ctx, "u", hub.ID, "", ids[i], ids[i], "", inputs[i])
	}
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() { rows[i], errs[i] = start(i) })
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || rows[0].ID != rows[1].ID {
		t.Fatalf("rows %v, errors %v", rows, errs)
	}
	id := rows[0].ID
	for i := range ids {
		if retry := must[store.Thread](t)(start(i)); retry.ID != id {
			t.Fatal("retry switched thread")
		}
	}
	v := f.view(id)
	if len(v.Turns) != 2 || len(v.Items) != 2 {
		t.Fatalf("turns %d items %d", len(v.Turns), len(v.Items))
	}
	texts := map[string]bool{}
	for _, it := range v.Items {
		texts[it.Text] = true
		if len(it.Attachments) != 1 || !strings.HasPrefix(it.Attachments[0].File, id+"/") || string(f.blobs.files[it.Attachments[0].File]) != it.Text {
			t.Fatalf("attachment on %+v", it)
		}
	}
	if !texts[ids[0]] || !texts[ids[1]] || len(f.blobs.files) != 2 {
		t.Fatalf("texts %v files %v", texts, f.blobs.files)
	}
	if again := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", hub.ID, "", "ignored")); again.ID != id || again.Title != id {
		t.Fatalf("unexpected hub %+v", again)
	}
	for _, turn := range v.Turns {
		if err := f.a.Interrupt(f.ctx, "u", id, turn.ID); err != nil {
			t.Fatal(err)
		}
	}
	must[store.Thread](t)(f.a.ArchiveThread(f.ctx, "u", id, true))
	fresh := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", hub.ID, "", "next"))
	if fresh.ID == id {
		t.Fatal("returned archived thread")
	}
	for i := range ids {
		if retry := must[store.Thread](t)(start(i)); retry.ID != id {
			t.Fatal("retry after archive queued a new turn")
		}
	}
	must[store.Thread](t)(f.a.ArchiveThread(f.ctx, "u", id, false))
	current := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", hub.ID, "", ""))
	if current.ID != fresh.ID || len(f.view(current.ID).Turns) != 0 {
		t.Fatal("restoring history replaced the current conversation")
	}
}

func TestHubIsScopedToUserAndOtherWorkspacesStillAllowMultipleThreads(t *testing.T) {
	f := setup(t)
	if err := f.a.EnsureUser(f.ctx, "v"); err != nil {
		t.Fatal(err)
	}
	first := must[account.Workspace](t)(f.a.StartHub(f.ctx, "u"))
	second := must[account.Workspace](t)(f.a.StartHub(f.ctx, "v"))
	a := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", first.ID, "", "a"))
	b := must[store.Thread](t)(f.a.StartThread(f.ctx, "v", second.ID, "", "b"))
	if a.ID == b.ID {
		t.Fatal("shared conversations across users")
	}
	must[store.Thread](t)(f.a.ArchiveThread(f.ctx, "u", a.ID, true))
	must[store.Thread](t)(f.a.ArchiveThread(f.ctx, "u", a.ID, false))
	if again := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", first.ID, "", "")); again.ID != a.ID {
		t.Fatal("restore did not recover the only conversation")
	}
	x := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "a"))
	y := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", "", "", "b"))
	if x.ID == y.ID {
		t.Fatal("unrelated threads merged")
	}
}
