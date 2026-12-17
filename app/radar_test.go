package app

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/products"
	"github.com/0xfakeSpike/ollupi/prompt"
	"github.com/0xfakeSpike/ollupi/store"
)

func TestRadarRouting(t *testing.T) {
	f := setup(t)
	radar := must[account.Workspace](t)(f.a.StartRadar(f.ctx, "u"))
	if again := must[account.Workspace](t)(f.a.StartRadar(f.ctx, "u")); again.ID != radar.ID {
		t.Fatal("not a single radar")
	}
	scan := must[store.Thread](t)(f.a.StartThread(f.ctx, "u", radar.ID, "", "read X"))
	q := provider.Models[0]
	q.Name = "qwen4"
	local := account.ModelProvider{ID: "test", API: account.OpenAI, Models: []account.ProviderModel{q}, BaseURL: "https://remote.example/v1"}
	f.a.catalog = catalog{provider, local}
	if _, _, err := f.a.Send(f.ctx, "u", scan.ID, Input{Text: "scan"}); err == nil {
		t.Fatal("accepted a paid default or remote qwen")
	}
	local.BaseURL = "http://127.0.0.1:9931/v1"
	f.a.catalog = catalog{provider, local}
	turn := sent(t)(f.a.Send(f.ctx, "u", scan.ID, Input{Text: "scan", Connection: "main/big"}))
	if turn.Model.Connection != "test/qwen4" || turn.Role != string(products.RadarMain) {
		t.Fatal(turn)
	}
	project := func(name string) account.Workspace {
		return must[account.Workspace](t)(f.a.AddWorkspace(f.ctx, "u", "", "", name, "https://github.com/example/"+name))
	}
	me, other := project("me"), project("other")
	report := func(id, tool string, res DeviceResult) {
		t.Helper()
		if err := f.st.Update(f.ctx, func(tx store.Tx) error {
			_, err := tx.Append(scan.ID, conversation.Entry{Turn: turn.ID, Body: conversation.ModelResponded{Response: id}},
				conversation.Entry{Turn: turn.ID, Item: id, Body: conversation.ToolCall{Tool: tool, Call: id, Arguments: "{}", Server: "browser", Response: id}},
				conversation.Entry{Turn: turn.ID, Item: id, Body: conversation.ToolStarted{}},
				conversation.Entry{Turn: turn.ID, Item: id, Body: conversation.ClientAsked{Stage: conversation.ClientCall, Device: "mac", DeviceName: "Mac", Deadline: time.Now().Add(time.Minute)}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.a.Report(f.ctx, "u", scan.ID, id, "mac", res); err != nil {
			t.Fatal(err)
		}
	}
	posts := DeviceResult{Output: `[{"id":"102","author":"dev","text":"role","photos":1},{"id":"103","author":"dev","text":"repeat"}]`}
	report("one", "browser_x_feed", posts)
	var pngFile bytes.Buffer
	if err := png.Encode(&pngFile, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	report("two", "browser_x_photo", DeviceResult{Output: "Photo", Files: []DeviceFile{{Name: "x.png", Data: pngFile.Bytes()}}})
	v := f.view(scan.ID)
	it := v.Items[len(v.Items)-1]
	if len(it.Attachments) != 1 || !bytes.Equal(pngFile.Bytes(), f.blobs.files[it.Attachments[0].File]) {
		t.Fatalf("photo not stored: %+v", it)
	}
	promptImages := func(v conversation.View) int {
		req, err := prompt.NewWindow("qwen4", llm.Limits{Context: 65536, Output: 8192}).Build(prompt.Context{Items: prompt.Transcript(v), Responses: v.Responses})
		if err != nil {
			t.Fatal(err)
		}
		images := 0
		for _, msg := range req.Messages {
			for _, part := range msg.Parts {
				if part.Type == llm.PartImage {
					images++
				}
			}
		}
		return images
	}
	if promptImages(v) != 1 {
		t.Fatal("photo missing in model prompt")
	}
	decide := func(ids ...string) ([]account.RadarTarget, error) {
		return f.a.DecideRadar(f.ctx, "u", scan.ID, []RadarDecision{{ID: "102", Workspaces: ids, Reason: "hiring"}, {ID: "103", Reason: "skip"}})
	}
	if _, err := decide(me.ID, radar.ID); err == nil {
		t.Fatal("accepted non-project target")
	}
	items, _, err := f.a.RadarLog(f.ctx, "u")
	if err != nil || len(items) != 2 || items[0].Reason != "" || items[1].Reason != "" {
		t.Fatalf("partial transaction: %+v %v", items, err)
	}
	dispatched := must[[]account.RadarTarget](t)(decide(me.ID, me.ID, other.ID))
	if len(dispatched) != 2 {
		t.Fatalf("targets %v", dispatched)
	}
	for _, d := range dispatched {
		dst := f.view(d.ThreadID)
		if len(dst.Turns) != 1 || dst.Turns[0].Model.Connection != "test/qwen4" || len(dst.Items) == 0 || dst.Items[0].From == nil || !dst.Items[0].From.Review || !strings.Contains(dst.Items[0].Text, "https://x.com/dev/status/102") {
			t.Fatal(dst)
		}
	}
	if retry := must[[]account.RadarTarget](t)(decide(me.ID)); len(retry) != 0 {
		t.Fatal("duplicate thread")
	}
	report("three", "browser_x_feed", posts)
	v = f.view(scan.ID)
	if got := string(v.Items[len(v.Items)-1].Result.Output); got != `"[]"` {
		t.Fatal(got)
	}
	if promptImages(v) != 0 {
		t.Fatal("replayed photo")
	}
	report("more", "browser_x_feed", DeviceResult{Output: `[{"id":"102","author":"dev","photos":2},{"id":"103","author":"dev","photos":3}]`})
	v = f.view(scan.ID)
	if got := string(v.Items[len(v.Items)-1].Result.Output); strings.Contains(got, "102") || !strings.Contains(got, "103") || !strings.Contains(got, "repeat") {
		t.Fatal(got)
	}
	retry := []RadarDecision{{ID: "103", Workspaces: []string{me.ID}, Reason: "new evidence"}}
	routed := must[[]account.RadarTarget](t)(f.a.DecideRadar(f.ctx, "u", scan.ID, retry))
	if len(routed) != 1 || !strings.Contains(f.view(routed[0].ThreadID).Items[0].Text, "https://x.com/dev/status/103/photo/3") {
		t.Fatal(routed)
	}
	if again := must[[]account.RadarTarget](t)(f.a.DecideRadar(f.ctx, "u", scan.ID, retry)); len(again) != 0 {
		t.Fatal("duplicate re-evaluation")
	}
	items, _, err = f.a.RadarLog(f.ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Post.ID == "103" && item.Reason != "new evidence" {
			t.Fatal(item)
		}
	}
	report("snapshot", "browser_snapshot", DeviceResult{Output: `[{"id":"404","author":"dev","text":"not a feed"}]`})
	if _, err := f.a.DecideRadar(f.ctx, "u", scan.ID, []RadarDecision{{ID: "404", Reason: "unverified"}}); err == nil {
		t.Fatal("accepted an ID from a generic snapshot")
	}
	report("screen", "browser_screenshot", DeviceResult{Output: "Viewport", Files: []DeviceFile{{Name: "viewport.png", Data: pngFile.Bytes()}}})
	if promptImages(f.view(scan.ID)) != 1 {
		t.Fatal("screenshot missing from the next inference")
	}
	if _, err := f.a.DecideRadar(f.ctx, "another", scan.ID, []RadarDecision{{ID: "102", Reason: "retry"}}); err == nil {
		t.Fatal("cross-user")
	}
}
