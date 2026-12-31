package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/conversation"
)

var base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func kept(id string, place Place, topic string, kind Kind, text string) Memory {
	return Memory{ID: id, User: "u", Place: place, Topic: topic, Kind: kind, Text: text, Status: Active,
		Sources: []Source{{Thread: "old", Item: id}}, Created: base, Updated: base}
}

func same(s string) string { return s }

func TestRecallShowsGlobalAndLocalNotesThatFit(t *testing.T) {
	w := Local("w")
	memories := []Memory{
		kept("g", GlobalPlace, "language", Preference, "Answers in Chinese."),
		kept("l", w, "build", Fact, "Builds with make."),
		{ID: "r", Place: Place{Scope: Workspace, Workspace: "w"}, Topic: "old", Text: "Retired.", Status: Retired},
	}
	memories[0].Profile = true
	r := Recall(memories, 2000, "how does this build?")
	if !strings.Contains(r.Text, "Global memories") || !strings.Contains(r.Text, "this conversation's workspace") || len(r.Memories) != 2 {
		t.Fatalf("recalled %d: %s", len(r.Memories), r.Text)
	}
	if strings.Contains(r.Text, "Retired.") {
		t.Error("a retired note is recalled")
	}
	for i := range 40 {
		memories = append(memories, kept(fmt.Sprint("x", i), w, fmt.Sprint("topic ", i), Fact, strings.Repeat("a long note ", 20)))
	}
	if r := Recall(memories, 1500, "long note"); !strings.Contains(r.Text, "find them with "+SearchTool) {
		t.Errorf("the notes that do not fit are not counted: %s", r.Text)
	}
	if r := Recall(nil, 2000, ""); r.Text != "" || r.Memories != nil {
		t.Errorf("nothing to recall: %+v", r)
	}
}

func TestRecallPrefersTheCurrentRequestAndKeepsStablePreferences(t *testing.T) {
	w := Local("w")
	memories := []Memory{
		kept("x", GlobalPlace, "editor", Fact, "Deploys with Helm."),
		kept("y", GlobalPlace, "language", Preference, "Answers in Chinese."),
		kept("z", w, "testing", Procedure, "Runs the Go race detector."),
	}
	memories[1].Profile = true
	r := Recall(memories, 2000, "run the go tests")
	if len(r.Memories) != 2 || r.Memories[0].ID != "y" || r.Memories[1].ID != "z" {
		t.Fatalf("recalled %+v", r.Memories)
	}
	if r := Recall(memories, 2000, "is this in the helmet?"); len(r.Memories) != 1 || r.Memories[0].ID != "y" {
		t.Fatalf("common words and partial words recalled %+v", r.Memories)
	}
}

func TestSearchFindsActiveNotesByWordsAndHan(t *testing.T) {
	memories := []Memory{
		kept("a", GlobalPlace, "editor", Fact, "Uses vim for editing."),
		kept("b", GlobalPlace, "部署", Preference, "部署前先跑测试。"),
		{ID: "c", Topic: "editor", Text: "Uses emacs.", Status: Forgotten},
	}
	if got := Search(memories, "vim editor", 5); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("by words: %+v", got)
	}
	if got := Search(memories, "怎么部署", 5); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("by Han: %+v", got)
	}
}

type log struct {
	t *testing.T
	v conversation.View
}

func (l *log) add(turn, item string, b conversation.Body) {
	l.t.Helper()
	e := conversation.Entry{Seq: l.v.Head + 1, Turn: turn, Item: item, At: base.Add(time.Duration(l.v.Head) * time.Second), Body: b}
	if err := conversation.Check(l.v, e); err != nil {
		l.t.Fatal(err)
	}
	l.v.Apply(e)
}

func endedTurn(t *testing.T, messages int, size int) conversation.View {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{})
	for i := range messages {
		l.add("t", fmt.Sprint("m", i), conversation.UserMessage{Text: strings.Repeat("x", size)})
	}
	l.add("t", "", conversation.ModelResponded{Response: "r"})
	l.add("t", "c", conversation.ToolCall{Tool: "run_command", Arguments: `{"command":"make"}`, Response: "r"})
	l.add("t", "c", conversation.ToolStarted{})
	l.add("t", "c", conversation.ToolResult{Output: json.RawMessage(`"ok"`)})
	l.add("t", "a", conversation.AgentMessage{Text: "built", Response: "r"})
	l.add("t", "", conversation.TurnEnded{Status: conversation.Completed})
	return l.v
}

func TestATurnsEvidenceLeavesOutWhatAForgottenNoteWasLearnedFrom(t *testing.T) {
	v := endedTurn(t, 2, 10)
	forgotten := Memory{ID: "f", Place: Local("w"), Topic: "x", Status: Forgotten, Sources: []Source{{Thread: "th", Item: "m1"}}}
	b := Gather("u", "th", "w", v, "t", []Memory{forgotten})
	var items []string
	for _, e := range b.Evidence {
		items = append(items, e.Source.Item)
	}
	if strings.Join(items, ",") != "m0,c,a" || b.Scope != Workspace || b.Status != conversation.Completed {
		t.Fatalf("evidence %v of %+v", items, b)
	}
	var call map[string]any
	if err := json.Unmarshal(b.Evidence[1].Data, &call); err != nil || call["tool"] != "run_command" || call["result"] != `"ok"` {
		t.Errorf("the call's evidence: %v %v", call, err)
	}
}

func TestEvidenceIsSlicedToFitAndNotesAreShownBesideIt(t *testing.T) {
	b := Gather("u", "th", "w", endedTurn(t, 6, 1500), "t", nil)
	count := 0
	for len(b.Evidence) > 0 {
		part := FirstSlice(b, 2500)
		if len(part.Evidence) == 0 {
			t.Fatal("no progress")
		}
		if _, _, err := Prompt(part, 2500); err != nil {
			t.Fatal(err)
		}
		b.Evidence = b.Evidence[len(part.Evidence):]
		count++
	}
	if count < 2 {
		t.Fatal("expected multiple slices")
	}
	small := Gather("u", "th", "w", endedTurn(t, 1, 10), "t", []Memory{kept("k", Local("w"), "build", Fact, "Builds with make.")})
	payload, _, err := Prompt(small, 8000)
	if err != nil || !strings.Contains(payload, `"id":"k"`) {
		t.Errorf("the note is not shown: %v %s", err, payload)
	}
}

func TestParseKeepsScopesAndRefusesWhatItCannotTrust(t *testing.T) {
	global := kept("g", GlobalPlace, "language", Preference, "Answers in English.")
	edited := kept("e", Local("w"), "style", Preference, "Short answers.")
	edited.UserEdited = true
	b := Batch{Place: Place{Scope: Workspace, Workspace: "w"}, Thread: "th", Turn: "t",
		Evidence: []Evidence{{Source: Source{Thread: "th", Item: "i1"}, Data: []byte(`{"type":"userMessage"}`)}}, Existing: []Memory{global, edited}}
	op := func(fields, sources string) string {
		return `{"operations":[{` + fields + `,"sources":[` + sources + `]}]}`
	}
	fresh := `{"thread":"th","item":"i1"}`
	for _, c := range []struct {
		content, err, scope string
	}{
		{op(`"action":"add","scope":"global","topic":"Editor","kind":"preference","text":"Uses vim."`, fresh), "", "global"},
		{op(`"action":"add","scope":"workspace","topic":"Build","kind":"fact","text":"Builds with make."`, fresh), "", ""},
		{op(`"action":"add","scope":"global","topic":"Build","kind":"decision","text":"Builds with make."`, fresh), "", ""},
		{op(`"action":"update","id":"g","topic":"language","text":"Answers in Chinese.","kind":"preference"`, fresh), "", "global"},
		{op(`"action":"update","id":"g","topic":"language","text":"Ships on Fridays.","kind":"procedure"`, fresh), "only preferences and facts", ""},
		{op(`"action":"update","id":"g","topic":"tongue","text":"Answers in Chinese.","kind":"preference"`, fresh), "", "global"},
		{op(`"action":"add","topic":"Build","kind":"fact","text":"Builds."`, `{"thread":"th","item":"nope"}`), "unknown evidence", ""},
		{op(`"action":"update","id":"g","topic":"language","text":"Answers in Chinese.","kind":"preference"`, `{"thread":"old","item":"g"}`), "no current evidence", ""},
		{op(`"action":"update","id":"missing","text":"x","kind":"fact"`, fresh), "unavailable", ""},
	} {
		ops, err := Parse(c.content, b, same)
		switch {
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: got %v, want an error about %q", c.content, err, c.err)
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", c.content, err)
		case c.err == "" && ops[0].Scope != c.scope:
			t.Errorf("%s: scope %q, want %q", c.content, ops[0].Scope, c.scope)
		}
	}
	ops, err := Parse(op(`"action":"update","id":"e","topic":"style","text":"Long answers.","kind":"preference"`, fresh), b, same)
	if err != nil || len(ops) != 0 {
		t.Errorf("an edit of the user's is changed: %+v %v", ops, err)
	}
	ops, err = Parse(op(`"action":"update","id":"g","topic":"tongue","text":"Answers in Chinese.","kind":"preference"`, fresh), b, same)
	if err != nil || len(ops) != 1 || ops[0].Topic != "language" {
		t.Errorf("a rewritten topic is kept: %+v %v", ops, err)
	}
	ops, err = Parse(op(`"action":"retire","id":"g","topic":"tongue"`, fresh), b, same)
	if err != nil || len(ops) != 1 || ops[0].Topic != "language" {
		t.Errorf("a rewritten topic on a retire is kept: %+v %v", ops, err)
	}
}

func TestApplyAddsToAKeptTopicAndPlacesNotesByScope(t *testing.T) {
	local := kept("l", Local("w"), "build", Fact, "Builds with go.")
	forgotten := Memory{ID: "f", Place: Place{Scope: Workspace, Workspace: "w"}, Topic: "secret", Status: Forgotten, Sources: []Source{{Thread: "th", Item: "bad"}}}
	b := Batch{User: "u", Place: Place{Scope: Workspace, Workspace: "w"}, Existing: []Memory{local, forgotten}}
	src := []Source{{Thread: "th", Item: "i1"}}
	ops := []Operation{
		{Action: Add, Topic: "build", Kind: Fact, Text: "Builds with make.", Sources: src},
		{Action: Add, Scope: "global", Topic: "editor", Kind: Preference, Text: "Uses vim.", Sources: src},
		{Action: Add, Topic: "secret", Kind: Fact, Text: "Back again.", Sources: src},
		{Action: Add, Topic: "other", Kind: Fact, Text: "From forgotten evidence.", Sources: []Source{{Thread: "th", Item: "bad"}}},
	}
	n := 0
	changed := Apply(b, ops, base.Add(time.Hour), func() string { n++; return fmt.Sprint("new", n) })
	if len(changed) != 2 {
		t.Fatalf("changed %+v", changed)
	}
	if changed[0].ID != "l" || changed[0].Text != "Builds with make." || !changed[0].Updated.Equal(base.Add(time.Hour)) {
		t.Errorf("the kept topic: %+v", changed[0])
	}
	if g := changed[1]; g.Scope != Global || g.Workspace != "" || g.Origin != "w" || g.User != "u" {
		t.Errorf("the global note: %+v", g)
	}
}

func TestTheUserMovesEditsAndForgetsNotes(t *testing.T) {
	m := kept("l", Local("w"), "editor", Preference, "Uses vim.")
	g, err := Move(m, nil, base)
	if err != nil || g.Scope != Global || g.Origin != "w" || g.Workspace != "" {
		t.Fatalf("moved global: %+v %v", g, err)
	}
	back, err := Move(g, nil, base)
	if err != nil || back.Place != Local("w") || back.Origin != "" {
		t.Fatalf("moved back: %+v %v", back, err)
	}
	if _, err := Move(m, []Memory{kept("x", GlobalPlace, "editor", Fact, "")}, base); err == nil {
		t.Error("moved onto a kept topic")
	}
	e, err := Edit(m, "  Uses helix. ", base)
	if err != nil || e.Text != "Uses helix." || !e.UserEdited {
		t.Errorf("edited: %+v %v", e, err)
	}
	f := Forget(m, base)
	if _, err := Edit(f, "again", base); err == nil || f.Text != "" {
		t.Error("a forgotten note is edited")
	}
	if err := (Place{Scope: Workspace}).Check(); err == nil {
		t.Error("a workspace place without a workspace")
	}
}

func TestATurnThatKeepsFailingIsSkipped(t *testing.T) {
	var s State
	j := Job{Turn: Cursor{Seq: 3, Thread: "th", Turn: "t"}}
	for range MaxAttempts - 1 {
		s.Fail(j, Failure{Code: ModelRequest, Error: "down"}, base)
		if s.Next(base) != -1 || len(s.Jobs) != 1 || s.Next(base.Add(time.Hour)) != 0 {
			t.Fatalf("retry: %+v", s)
		}
		j, s.Jobs = s.Jobs[0], nil
	}
	s.Fail(j, Failure{Code: ModelRequest, Error: "down"}, base)
	if s.Next(base) != -1 || len(s.Jobs) != 0 || s.Skipped != 1 || s.LastSkip == nil || s.NextAttempt != nil {
		t.Fatalf("not skipped: %+v", s)
	}
}

func TestTechnologyPreferenceRequiresRelevantTask(t *testing.T) {
	m := kept("ts", GlobalPlace, "前端语言", Preference, "我更喜欢 TypeScript 而不是 JavaScript")
	for _, withMetadata := range []bool{false, true} {
		if withMetadata {
			m.AppliesTo = "选择 Web 前端技术栈时，不适用于无关工作"
			m.Keywords = []string{"typescript", "javascript", "前端", "语言选型", "技术栈"}
		}
		for _, query := range []string{"", "继续", "修复 ollupi-ios 项目的 SwiftUI 导航问题", "写一个 Swift 测试", "我更喜欢 Swift", "检查相关工作"} {
			if r := Recall([]Memory{m}, 983, query); len(r.Memories) != 0 {
				t.Errorf("unrelated %q: %s", query, r.Text)
			}
		}
		if r := Recall([]Memory{m}, 983, "前端使用 TypeScript 吗"); len(r.Memories) != 1 {
			t.Errorf("missed: %+v", m)
		}
	}
	if len(Search([]Memory{m}, "JavaScript", 1)) != 1 {
		t.Error("explicit search missed the note")
	}
}

func TestUnmatchedWorkspaceTopicOnlyShowsItsTitle(t *testing.T) {
	m := kept("build", Local("ios"), "Xcode signing", Procedure, "Run the special command.")
	m.AppliesTo = "archive distribution"
	r := Recall([]Memory{m}, 983, "add a view")
	if len(r.Memories) != 1 || r.Memories[0].Text != "" || strings.Contains(r.Text, m.Text) || !strings.Contains(r.Text, m.Topic) {
		t.Fatalf("topic index: %+v", r)
	}
	if got := Search([]Memory{m}, m.Topic, 1); len(got) != 1 || got[0].Text != m.Text {
		t.Errorf("lookup: %+v", got)
	}
}

func TestGlobalFactsRequireCurrentUserEvidence(t *testing.T) {
	existing := kept("role", GlobalPlace, "role", Fact, "Backend engineer")
	user := Source{Thread: "th", Item: "user"}
	tool := Source{Thread: "th", Item: "tool"}
	b := Batch{Place: Local("w"), Existing: []Memory{existing}, Evidence: []Evidence{
		{Source: user, Data: []byte(`{"type":"userMessage","text":"I am a designer."}`)},
		{Source: tool, Data: []byte(`{"type":"toolCall"}`)},
		{Source: Source{Thread: "th", Item: "agent"}, Data: []byte(`{"type":"agentMessage"}`)},
		{Source: Source{Thread: "th", Item: "hub"}, Data: []byte(`{"type":"delegated"}`)},
	}}
	parse := func(op Operation) []Operation {
		t.Helper()
		data, err := json.Marshal(map[string][]Operation{"operations": {op}})
		if err != nil {
			t.Fatal(err)
		}
		ops, err := Parse(string(data), b, same)
		if err != nil {
			t.Fatal(err)
		}
		return ops
	}
	for _, op := range []Operation{
		{Action: Add, Scope: "global", Topic: "occupation", Kind: Fact, Text: "Designer", Profile: true},
		{Action: Update, ID: "role", Kind: Fact, Text: "Designer", Profile: true},
		{Action: Retire, ID: "role"},
	} {
		for _, e := range b.Evidence[1:] {
			op.Sources = []Source{existing.Sources[0], e.Source}
			if got := parse(op); len(got) != 0 {
				t.Errorf("%s accepted indirect evidence: %+v", op.Action, got)
			}
		}
		op.Sources = []Source{user, tool}
		got := parse(op)
		if len(got) != 1 || got[0].Scope != "global" || got[0].Profile || len(got[0].Sources) != 1 || got[0].Sources[0] != user {
			t.Errorf("%s: expected only the user's evidence and no automatic inclusion: %+v", op.Action, got)
		}
	}
	local := Operation{Action: Add, Scope: "workspace", Topic: "build", Kind: Fact, Text: "Uses make.", Sources: []Source{tool}}
	if got := parse(local); len(got) != 1 || got[0].Scope != "" {
		t.Errorf("lost a tool-backed workspace fact: %+v", got)
	}
}

func TestProfileRequiresRepeatedHumanEvidence(t *testing.T) {
	b := Batch{Place: Local("w")}
	makeNote := func(kind, item, condition string) []Memory {
		t.Helper()
		b.Evidence = []Evidence{{Source: Source{Thread: "th", Item: item}, Data: []byte(`{"type":"` + kind + `"}`)}}
		content := `{"operations":[{"action":"add","scope":"global","profile":true,"topic":"reply","kind":"preference","text":"Short answers","appliesTo":"` + condition + `","sources":[{"thread":"th","item":"` + item + `"}]}]}`
		ops, err := Parse(content, b, same)
		if err != nil {
			t.Fatal(err)
		}
		return Apply(b, ops, base, func() string { return "n" })
	}
	for _, k := range []string{"agentMessage", "toolCall", "delegated"} {
		if ms := makeNote(k, "s", ""); len(ms) != 0 {
			t.Errorf("learned from %s: %+v", k, ms)
		}
	}
	b.Existing = makeNote("userMessage", "a", "")
	if len(b.Existing) != 1 || b.Existing[0].Profile || makeNote("userMessage", "a", "")[0].Profile {
		t.Fatal("one user message counted more than once")
	}
	if !makeNote("userMessage", "b", "")[0].Profile || makeNote("userMessage", "b", "frontend")[0].Profile {
		t.Fatal("a profile needs repeated unconditional evidence")
	}
	b.Existing[0].VerifiedPreference = false
	if makeNote("userMessage", "b", "")[0].Profile {
		t.Fatal("trusted an unchecked historical source")
	}
}

func TestDelayedEvidenceCannotOverwriteNewerDecision(t *testing.T) {
	m := kept("build", Local("ios"), "build", Decision, "New choice")
	m.EvidenceSeq = 12
	b := Batch{Place: m.Place, Existing: []Memory{m}, EndedSeq: 10}
	ops := []Operation{{Action: Add, Topic: m.Topic, Kind: m.Kind, Text: "Stale choice"}, {Action: Retire, ID: m.ID}}
	if changed := Apply(b, ops, base, nil); len(changed) > 0 {
		t.Fatalf("overwrote newer decision: %+v", changed)
	}
}
