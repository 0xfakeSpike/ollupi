// Package hub defines the coordinator role and its conversation policy.
package hub

import (
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/policy"
)

const (
	Main                    agent.Name = "hub-main-agent"
	Provider                           = "hub"
	Folder                             = "super-agent"
	Name                               = "Super Agent"
	ReadWorkspaceReadmeTool            = "read_workspace_readme"
	ListModelsTool                     = "list_models"
	SetModelTool                       = "set_conversation_model"
	ListWorkspacesTool                 = "list_workspaces"
	StartConversationTool              = "start_conversation"
	SendMessageTool                    = "send_message"
	ListConversationsTool              = "list_conversations"
	ReadConversationTool               = "read_conversation"
	AddTodoTool                        = "add_todo"
	UpdateTodoTool                     = "update_todo"
	ListTodosTool                      = "list_todos"
)

// hubCoreTools is what the hub keeps: the conversations it starts and answers,
// what it reads of them, and the plan and questions it shares with a main agent.
var hubCoreTools = []string{StartConversationTool, SendMessageTool, ListModelsTool, SetModelTool, agent.FindConversationsTool, agent.ReadTraceTool,
	agent.PlanTool, agent.AskTool}

func Role(excluded ...string) agent.Role {
	main, _ := agent.RoleOf(agent.FullMain)
	return agent.Role{Name: Main, Kind: agent.MainKind, Rules: hubMainRules, Recalls: true, Core: hubCoreTools, LazyWorkspace: true,
		Own: []policy.Layer{{Of: "the hub's role", Without: append([]string{agent.SubagentsProvider, agent.BrowserProvider}, excluded...),
			Settings: policy.Settings{Rules: policy.Rules{Allow: []string{StartConversationTool, SendMessageTool, SetModelTool}}}}}, Limits: main.Limits}
}
