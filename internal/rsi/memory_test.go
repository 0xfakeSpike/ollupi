package rsi

import (
	"context"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/store"
)

func (f *fixture) memories(place memory.Place) []memory.Memory {
	f.t.Helper()
	var out []memory.Memory
	if err := f.st.Read(context.Background(), func(r store.Reader) (err error) {
		out, err = r.Memories("u", place)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) appliedLesson() Lesson {
	f.t.Helper()
	l := Lesson{
		ID: "l", Task: "task", SourceTurn: "t1", Thread: "th", User: "u", Workspace: "w",
		Kind: "preference", Scope: "workspace", Text: "Use pnpm, not npm.", Trigger: "install the deps",
		Status: "active", Created: f.now,
		Evidence: LessonEvidence{Turn: "t1", NextTurn: "t2", Item: "t2-m", Message: "用 pnpm", Paths: []string{"package.json"}},
	}
	if err := f.bs.PutLesson(l); err != nil {
		f.t.Fatal(err)
	}
	return l
}

func TestApplyMemoryWritesOneNoteAndUpdatesIt(t *testing.T) {
	f := setup(t)
	l := f.appliedLesson()
	id, err := ApplyMemory(context.Background(), f.st, l, "", f.now)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("no memory id")
	}
	notes := f.memories(memory.Local("w"))
	if len(notes) != 1 {
		t.Fatalf("notes %+v", notes)
	}
	m := notes[0]
	if m.ID != id || m.Topic != "package.json" || m.Kind != memory.Preference || m.Text != l.Text {
		t.Errorf("memory %+v", m)
	}
	if len(m.Sources) != 1 || m.Sources[0].Thread != "th" || m.Sources[0].Item != "t2-m" {
		t.Errorf("sources %+v", m.Sources)
	}
	if m.Status != memory.Active || m.UserEdited {
		t.Errorf("status %+v", m)
	}

	// Applying again with the recorded id updates the same note.
	l.MemoryID = id
	l.Text = "Use pnpm."
	again, err := ApplyMemory(context.Background(), f.st, l, "", f.now)
	if err != nil {
		t.Fatal(err)
	}
	if again != id {
		t.Errorf("second apply made %s", again)
	}
	notes = f.memories(memory.Local("w"))
	if len(notes) != 1 || notes[0].Text != "Use pnpm." {
		t.Errorf("notes after the update %+v", notes)
	}

	// A different lesson may not reuse the title.
	other := l
	other.ID, other.MemoryID, other.Text = "l2", "", "Something else."
	if _, err := ApplyMemory(context.Background(), f.st, other, "", f.now); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("topic collision: %v", err)
	}
	// Unless it asks for its own title.
	if _, err := ApplyMemory(context.Background(), f.st, other, "pnpm", f.now); err != nil {
		t.Errorf("explicit topic: %v", err)
	}
	if notes = f.memories(memory.Local("w")); len(notes) != 2 {
		t.Errorf("notes after a second topic %+v", notes)
	}
}

func TestApplyMemoryKeepsAGlobalLessonGlobal(t *testing.T) {
	f := setup(t)
	l := f.appliedLesson()
	l.Scope = "global"
	id, err := ApplyMemory(context.Background(), f.st, l, "pnpm", f.now)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.memories(memory.Local("w"))) != 0 {
		t.Error("a global lesson landed in the workspace memories")
	}
	global := f.memories(memory.GlobalPlace)
	if len(global) != 1 || global[0].ID != id || global[0].Origin != "w" {
		t.Errorf("global memories %+v", global)
	}
}

func TestApplyMemoryRefusesWhatIsNotReady(t *testing.T) {
	f := setup(t)
	base := f.appliedLesson()
	cases := []struct {
		name   string
		change func(l *Lesson)
		want   string
	}{
		{"not active", func(l *Lesson) { l.Status = "candidate" }, "verify and activate"},
		{"a skill is not a memory", func(l *Lesson) { l.Kind = "skill" }, "skill proposals"},
		{"no text", func(l *Lesson) { l.Text = "  " }, "1 to 4000"},
		{"workspace lesson without a workspace", func(l *Lesson) { l.Workspace = "" }, "needs a workspace"},
	}
	for _, c := range cases {
		l := base
		l.ID = "case-" + c.name
		c.change(&l)
		if _, err := ApplyMemory(context.Background(), f.st, l, "", f.now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if notes := f.memories(memory.Local("w")); len(notes) != 0 {
		t.Errorf("a refused apply wrote %+v", notes)
	}
}

func TestUnapplyForgetsTheNoteAndBlocksReapplying(t *testing.T) {
	f := setup(t)
	l := f.appliedLesson()
	id, err := ApplyMemory(context.Background(), f.st, l, "", f.now)
	if err != nil {
		t.Fatal(err)
	}
	l.MemoryID = id
	if err := UnapplyMemory(context.Background(), f.st, l, f.now); err != nil {
		t.Fatal(err)
	}
	notes := f.memories(memory.Local("w"))
	if len(notes) != 1 || notes[0].Status != memory.Forgotten || notes[0].Text != "" {
		t.Errorf("notes after unapply %+v", notes)
	}
	if _, err := ApplyMemory(context.Background(), f.st, l, "", f.now); err == nil || !strings.Contains(err.Error(), "forgot") {
		t.Errorf("reapply after forget: %v", err)
	}
	if err := UnapplyMemory(context.Background(), f.st, Lesson{ID: "l"}, f.now); err == nil {
		t.Error("unapplying a lesson without a memory was allowed")
	}
}
