package workspace

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
)

func TestVersionedLineRange(t *testing.T) {
	_, read, _ := readFixture(t)
	value, err := read(ToolReadFile, map[string]any{"path": "lines.txt", "offset": 2, "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	out := value.(ReadFileOutput)
	file := fileChange{exists: true, before: "one\ntwo\nthree\nfour\nfive\n"}
	if out.Version != sha(file.before) {
		t.Fatal(out)
	}
	c := tool.Call{Tool: ToolEditFile, Arguments: map[string]any{"version": out.Version, "edits": []any{map[string]any{"start_line": 2, "end_line": 3, "new_text": "X\n"}}}}
	if got, err := newContent(file, c); err != nil || got != "one\nX\nfour\nfive\n" {
		t.Fatal(got, err)
	}
	for _, v := range []string{"old", ""} {
		c.Arguments["version"] = v
		if _, err := newContent(file, c); err == nil {
			t.Fatal("missing version check")
		}
	}
}
func TestVisualFileDeliveredOnlyWithImageInput(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 11, 8))); err != nil {
		t.Fatal(err)
	}
	box := sandbox.Remote(machineWith(map[string]string{"figure.png": b.String()}), []string{machineRoot}, "test")
	p, err := New(Options{Boxes: sandbox.Fixed(box), SavePreview: func(_ context.Context, thread, name string, data []byte) (conversation.Attachment, error) {
		cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
		if e != nil || cfg.Width != 11 || cfg.Height != 8 || thread != "t" {
			t.Fatal(e, cfg, thread)
		}
		return conversation.Attachment{Name: name, Kind: "image"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := kit.New(t.Context(), nil, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, vision := range []bool{true, false} {
		res := k.Invoke(t.Context(), tool.Call{Caller: tool.Caller{Thread: "t", Images: vision}, Tool: ToolReadFile, Arguments: map[string]any{"path": "figure.png"}})
		if res.Error != "" || (len(res.Attachments) == 1) != vision || !strings.Contains(string(res.Output), "image/png") {
			t.Fatal(res.Error, string(res.Output), res.Attachments)
		}
	}
}
func TestCommandLogIsBoundedAndIsolated(t *testing.T) {
	c := tool.Call{Caller: tool.Caller{User: "a", Thread: "t", Environment: "e"}, Arguments: map[string]any{"task": "id", "action": "read"}}
	s := &session{owner: owned(c), state: "running"}
	s.Write([]byte(strings.Repeat("a", logLimit+50)))
	m := sessions{live: map[string]*session{"id": s}}
	out, err := m.control(t.Context(), c)
	if err != nil || out.Output.(map[string]any)["dropped"] != 50 {
		t.Fatal(err)
	}
	c.Thread = "other"
	if _, err = m.control(t.Context(), c); err == nil {
		t.Fatal("cross-thread access")
	}
}
