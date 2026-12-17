package products

import (
	"slices"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/policy"
)

// Every role takes the runtime's own notices as instructions, and a role is told
// to ask the user only when it has the tool to do so.
func TestRulesAskOnlyWhereTheRoleCanAndHeedRuntimeNotices(t *testing.T) {
	for _, name := range Names {
		r, _ := RoleOf(name)
		if name != RadarMain && !strings.Contains(r.Rules, "[runtime]") {
			t.Errorf("%s does not count runtime notices among its instructions", name)
		}
		readOnly := name == agent.ExploreSub || name == agent.VerifySub
		if canAsk := name != RadarMain && !readOnly; canAsk != strings.Contains(strings.ToLower(r.Rules), "ask with "+agent.AskTool) {
			t.Errorf("%s: can ask %v, but its rules disagree about asking with %s", name, canAsk, agent.AskTool)
		}
		if readOnly && strings.Contains(r.Rules, "unless the task asked for exactly that") {
			t.Errorf("%s may change things when its task asks", name)
		}
	}
}

func TestOnlyTheHubHandsOutWork(t *testing.T) {
	box := policy.Toolbox{Tools: []policy.Tool{
		{Name: "radar_decide", Provider: RadarProvider},
		{Name: agent.StartConversationTool, Provider: HubProvider},
		{Name: agent.SendMessageTool, Provider: HubProvider},
		{Name: agent.ListModelsTool, Provider: HubProvider},
		{Name: agent.SetModelTool, Provider: HubProvider},
		{Name: agent.AddTodoTool, Provider: HubProvider},
		{Name: agent.UpdateTodoTool, Provider: HubProvider},
		{Name: agent.ListTodosTool, Provider: HubProvider},
		{Name: agent.ReadFileTool, Provider: agent.WorkspaceProvider},
		{Name: agent.WriteFileTool, Provider: agent.WorkspaceProvider, Content: true},
		{Name: agent.EditFileTool, Provider: agent.WorkspaceProvider, Content: true},
		{Name: agent.ClaudeTool, Provider: agent.WorkspaceProvider, Content: true},
		{Name: string(agent.GeneralSub), Provider: agent.SubagentsProvider},
		{Name: agent.RunCommandTool, Provider: agent.WorkspaceProvider, Content: true},
	}}
	for _, name := range Names {
		role, _ := RoleOf(name)
		checker, err := policy.New(slices.Concat(role.Own, []policy.Layer{{Of: "deployment", Settings: policy.Settings{ApprovalPolicy: string(policy.OnRequest)}}}), nil, box)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var visible []string
		for _, tl := range checker.Tools() {
			visible = append(visible, tl.Name)
		}
		for _, tool := range []string{agent.StartConversationTool, agent.SendMessageTool, agent.ListModelsTool, agent.SetModelTool} {
			if slices.Contains(visible, tool) != (name == HubMain) {
				t.Errorf("%s: wrong visibility for %s in %q", name, tool, visible)
			}
		}
		if name == HubMain {
			for _, free := range []string{agent.SendMessageTool, agent.SetModelTool} {
				if d := checker.Decide(policy.Call{Tool: free}, conversation.View{}); d.Verdict != policy.Run {
					t.Errorf("the hub's %s: %+v", free, d)
				}
			}
			for _, todo := range []string{agent.AddTodoTool, agent.UpdateTodoTool, agent.ListTodosTool} {
				if !slices.Contains(visible, todo) {
					t.Errorf("the hub cannot keep its todos with %s: it sees %q", todo, visible)
				}
			}
			if slices.Contains(visible, string(agent.GeneralSub)) {
				t.Errorf("the hub sees %q", visible)
			}
		}
	}
}

func TestHavingNamesTheRolesThatKeepATool(t *testing.T) {
	cases := []struct {
		provider string
		want     []agent.Name
	}{
		{HubProvider, []agent.Name{HubMain}},
		{agent.ConversationsProvider, []agent.Name{agent.FullMain, agent.CompactMain, HubMain}},
		{agent.SubagentsProvider, []agent.Name{agent.FullMain, agent.CompactMain}},
		{"github", []agent.Name{agent.FullMain, agent.CompactMain, agent.GeneralSub, HubMain}},
		{agent.WebProvider, []agent.Name{agent.FullMain, agent.CompactMain, agent.GeneralSub, agent.ExploreSub, HubMain}},
		{agent.WorkspaceProvider, []agent.Name{agent.FullMain, agent.CompactMain, agent.GeneralSub, agent.ExploreSub, agent.VerifySub, HubMain}},
		{agent.LoaderProvider, []agent.Name{agent.FullMain, agent.CompactMain, agent.GeneralSub, agent.ExploreSub, agent.VerifySub, HubMain}},
	}
	for _, c := range cases {
		if got := Having(policy.Tool{Name: "x", Provider: c.provider}); !slices.Equal(got, c.want) {
			t.Errorf("Having(%s) = %v, want %v", c.provider, got, c.want)
		}
	}
}
