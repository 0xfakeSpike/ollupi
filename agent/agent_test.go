package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/policy"
)

type log struct {
	t *testing.T
	v conversation.View
}

func (l *log) add(turn, item string, b conversation.Body) {
	l.t.Helper()
	e := conversation.Entry{Seq: l.v.Head + 1, Turn: turn, Item: item, At: time.Unix(l.v.Head+1, 0), Body: b}
	if err := conversation.Check(l.v, e); err != nil {
		l.t.Fatal(err)
	}
	l.v.Apply(e)
}

func started(t *testing.T) *log {
	l := &log{t: t}
	l.add("t", "", conversation.TurnQueued{Role: string(FullMain)})
	l.add("t", "m", conversation.UserMessage{Text: "do it"})
	return l
}

func full() Role {
	r, _ := RoleOf(FullMain)
	return r
}

func TestATurnCallsTheModelThenItsToolsThenFinishes(t *testing.T) {
	l := started(t)
	if a, ok := Next(l.v, full()).(CallModel); !ok || a.NoTools || a.Notice != nil {
		t.Fatalf("a new turn: %#v", Next(l.v, full()))
	}
	l.add("t", "", conversation.ModelResponded{Response: "r1"})
	l.add("t", "c1", conversation.ToolCall{Tool: "read_file", Response: "r1"})
	l.add("t", "c2", conversation.ToolCall{Tool: "run_command", Response: "r1"})
	l.add("t", "c2", conversation.ApprovalAsked{Approval: "a"})
	if _, ok := Next(l.v, full()).(Wait); !ok {
		t.Fatalf("waiting on an approval: %#v", Next(l.v, full()))
	}
	l.add("t", "c2", conversation.Decided{Decision: conversation.Accept})
	if a, ok := Next(l.v, full()).(RunTools); !ok || len(a.Calls) != 2 {
		t.Fatalf("two calls that may run: %#v", Next(l.v, full()))
	}
	for _, c := range []string{"c1", "c2"} {
		l.add("t", c, conversation.ToolStarted{})
		l.add("t", c, conversation.ToolResult{Output: []byte(`"ok"`)})
	}
	if _, ok := Next(l.v, full()).(CallModel); !ok {
		t.Fatalf("after the results: %#v", Next(l.v, full()))
	}
	l.add("t", "", conversation.ModelResponded{Response: "r2"})
	l.add("t", "a", conversation.AgentMessage{Text: "done", Response: "r2"})
	if _, ok := Next(l.v, full()).(Finish); !ok {
		t.Fatalf("after the answer: %#v", Next(l.v, full()))
	}
}

func TestADeclinedCallStopsToolUseAndTheModelIsToldOnce(t *testing.T) {
	l := started(t)
	l.add("t", "", conversation.ModelResponded{Response: "r1"})
	l.add("t", "c1", conversation.ToolCall{Tool: "run_command", Response: "r1"})
	l.add("t", "c2", conversation.ToolCall{Tool: "read_file", Response: "r1"})
	l.add("t", "c1", conversation.ApprovalAsked{Approval: "a"})
	l.add("t", "c1", conversation.Decided{Decision: conversation.Decline})
	skip, ok := Next(l.v, full()).(SkipTools)
	if !ok || len(skip.Calls) != 1 || skip.Calls[0].ID != "c2" || !strings.Contains(skip.Reason, "declined run_command") {
		t.Fatalf("the call after a decline: %#v", Next(l.v, full()))
	}
	l.add("t", "c2", conversation.ToolResult{Error: "skipped: " + skip.Reason})
	a, ok := Next(l.v, full()).(CallModel)
	if !ok || !a.NoTools || a.Notice == nil || !strings.Contains(a.Notice.Text, "the user declined run_command") {
		t.Fatalf("after a decline: %#v", Next(l.v, full()))
	}
	l.add("t", "n", *a.Notice)
	if a, ok := Next(l.v, full()).(CallModel); !ok || !a.NoTools || a.Notice != nil {
		t.Errorf("told already: %#v", Next(l.v, full()))
	}
	l.add("t", "m2", conversation.UserMessage{Text: "try another way"})
	if a, ok := Next(l.v, full()).(CallModel); !ok || a.NoTools {
		t.Errorf("after new input: %#v", Next(l.v, full()))
	}
}

func TestTheBudgetStopsToolUse(t *testing.T) {
	r := full()
	r.MaxConsecutiveFailures = 2
	l := started(t)
	for i := range 2 {
		resp := fmt.Sprint("r", i)
		l.add("t", "", conversation.ModelResponded{Response: resp})
		call := fmt.Sprint("c", i)
		l.add("t", call, conversation.ToolCall{Tool: "read_file", Response: resp})
		l.add("t", call, conversation.ToolStarted{})
		l.add("t", call, conversation.ToolResult{Error: "no such file"})
	}
	if a, ok := Next(l.v, r).(CallModel); !ok || a.Notice == nil || !strings.Contains(a.Notice.Text, "2 consecutive invalid or failed tool calls") {
		t.Errorf("after two failures: %#v", Next(l.v, r))
	}
	r = full()
	r.MaxModelCalls = 2
	if a, ok := Next(l.v, r).(CallModel); !ok || a.Notice == nil || !strings.Contains(a.Notice.Text, "model call limit (2)") || !strings.Contains(a.Notice.Text, "to the user") {
		t.Errorf("after two responses: %#v", Next(l.v, r))
	}
	sub, _ := RoleOf(GeneralSub)
	sub.MaxModelCalls = 2
	if a, ok := Next(l.v, sub).(CallModel); !ok || a.Notice == nil || !strings.Contains(a.Notice.Text, "report to the agent that launched you") {
		t.Errorf("a subagent at its limit: %#v", Next(l.v, sub))
	}
}

func TestStoredMainRolesUseTheSameCore(t *testing.T) {
	a, _ := RoleOf(FullMain)
	b, _ := RoleOf(CompactMain)
	if len(a.Core) != 6 || !slices.Equal(a.Core, b.Core) || a.Rules != b.Rules {
		t.Fatal("inconsistent main roles")
	}
	for _, name := range Names {
		if r, ok := RoleOf(name); !ok || r.Name != name || r.Rules == "" {
			t.Errorf("role %s: %+v", name, r)
		}
	}
}

func TestSubagentsAppearOnlyWhenTheyHaveTools(t *testing.T) {
	launches := []policy.Tool{
		{Name: string(GeneralSub), Provider: SubagentsProvider},
		{Name: string(VerifySub), Provider: SubagentsProvider},
	}
	plan := policy.Tool{Name: PlanTool, Provider: PlanProvider}
	full := append([]policy.Tool{
		plan,
		{Name: ReadFileTool, Provider: WorkspaceProvider},
		{Name: RunCommandTool, Provider: WorkspaceProvider, Content: true},
		{Name: "browser_click", Provider: BrowserProvider},
	}, launches...)
	for _, name := range []Name{GeneralSub, VerifySub} {
		if !offers(Launchable(full), string(name)) {
			t.Errorf("%s is not offered with a full toolbox", name)
		}
		if !offers(Launchable(full[1:]), string(name)) {
			t.Errorf("%s should work without the plan tool", name)
		}
		if offers(Launchable(append([]policy.Tool{plan}, launches...)), string(name)) {
			t.Errorf("%s has no usable child tools", name)
		}
	}
	got := Launchable(append([]policy.Tool{plan, {Name: "web_search", Provider: WebProvider}, {Name: LoadToolsTool, Provider: LoaderProvider}}, launches...))
	if !offers(got, string(GeneralSub)) {
		t.Errorf("with only web tools, General should stay: %+v", got)
	}
	if offers(got, string(VerifySub)) {
		t.Errorf("with only web tools, the verifier has nothing to work with: %+v", got)
	}
}

func TestARolesKindSaysWhereItsReplyGoes(t *testing.T) {
	for _, name := range []Name{FullMain, CompactMain} {
		r, ok := RoleOf(name)
		if !ok || !r.AnswersUser() || Reporting(string(name)) {
			t.Errorf("%s should answer the user in its own conversation: %+v", name, r)
		}
	}
	for _, name := range []Name{GeneralSub, VerifySub} {
		if !Reporting(string(name)) {
			t.Errorf("%s should report back to the agent that launched it", name)
		}
	}
}

func offers(tools []policy.Tool, name string) bool {
	return slices.ContainsFunc(tools, func(t policy.Tool) bool { return t.Name == name })
}

func TestRestrictedTurnsCannotEdit(t *testing.T) {
	box := policy.Toolbox{Tools: []policy.Tool{
		{Name: ReadFileTool, Provider: WorkspaceProvider},
		{Name: RunCommandTool, Provider: WorkspaceProvider, Content: true},
		{Name: WriteFileTool, Provider: WorkspaceProvider, Content: true},
		{Name: EditFileTool, Provider: WorkspaceProvider, Content: true},
		{Name: "browser_click", Provider: BrowserProvider},
	}}
	cases := map[Name][]string{
		legacyInvestigator: {ReadFileTool, RunCommandTool, "browser_click"},
		VerifySub:          {ReadFileTool, RunCommandTool, "browser_click"},
	}
	edit := Having(policy.Tool{Name: EditFileTool, Provider: WorkspaceProvider})
	for name, want := range cases {
		role, ok := ResolveTurn(name, RoleOf)
		if !ok || !RestrictedCommands(role.Name) {
			t.Fatalf("%s did not retain restricted commands", name)
		}
		checker, err := policy.New(slices.Concat(role.Own, []policy.Layer{{Of: "deployment", Settings: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}}}), nil, box)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var visible []string
		for _, tl := range checker.Tools() {
			visible = append(visible, tl.Name)
		}
		if !slices.Equal(visible, want) {
			t.Errorf("%s sees %q", name, visible)
		}
		if slices.Contains(edit, name) {
			t.Errorf("Having(edit_file) = %v names %s", edit, name)
		}
	}
	if !slices.Contains(edit, GeneralSub) {
		t.Errorf("Having(edit_file) = %v", edit)
	}
}

func TestInvestigationIsGeneralWork(t *testing.T) {
	if _, ok := RoleOf(legacyInvestigator); ok || slices.Contains(Names, legacyInvestigator) {
		t.Fatal("retired investigator is still selectable")
	}
	general, ok := ResolveTurn(GeneralSub, RoleOf)
	if !ok || RestrictedCommands(general.Name) || !strings.Contains(general.Rules, "Cite each finding") {
		t.Fatal("General should be able to implement and investigate")
	}
}
