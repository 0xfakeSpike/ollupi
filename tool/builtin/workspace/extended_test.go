package workspace

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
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

func TestLogReadKeepsUTF8AcrossPagesAndWrites(t *testing.T) {
	c := tool.Call{Caller: tool.Caller{Thread: "t"}, Arguments: map[string]any{"task": "x", "action": "read"}}
	s := &session{owner: owned(c), state: "running"}
	m := sessions{live: map[string]*session{"x": s}}
	read := func(offset int) map[string]any {
		t.Helper()
		c.Arguments["offset"] = offset
		res, err := m.control(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		return res.Output.(map[string]any)
	}
	first := strings.Repeat("a", 16383)
	s.Write([]byte(first + "中b"))
	a := read(0)
	b := read(a["next_offset"].(int))
	if a["output"] != first || a["more"] != true || b["output"] != "中b" || b["more"] != false {
		t.Fatal("split character")
	}
	offset := b["next_offset"].(int)
	buf := []byte("🌍")
	s.Write(buf[:2])
	if g := read(offset); g["pending_bytes"] != 2 || g["next_offset"] != offset || g["more"] != false || g["output"] != "" {
		t.Fatal(g)
	}
	s.Write(buf[2:])
	if g := read(offset); g["output"] != "🌍" || g["next_offset"] != offset+4 {
		t.Fatal(g)
	}
	s.Write([]byte("中" + strings.Repeat("b", logLimit-2)))
	if g := read(0); g["dropped"] != offset+4+len("中") || !strings.HasPrefix(g["output"].(string), "b") {
		t.Fatalf("lost alignment: %d", g["dropped"])
	}
	s.Write([]byte{0xff, 0xe4})
	s.state = "exited"
	if g := read(s.offset + len(s.log) - 2); g["output"] != "�" || g["more"] != false || g["pending_bytes"] != nil {
		t.Fatal(g)
	}
}
