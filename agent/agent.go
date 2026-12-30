package agent

import (
	"fmt"
	"slices"

	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/policy"
)

type Name string

const (
	FullMain    Name = "full-main-agent"
	CompactMain Name = "compact-main-agent"
	GeneralSub  Name = "general-sub-agent"
	VerifySub   Name = "verify-sub-agent"
)

var Names = []Name{FullMain, CompactMain, GeneralSub, VerifySub}

// Kind says where a role's reply goes: back to the agent that launched it, or to the user.
type Kind string

const (
	// Main answers the user in the conversation it runs.
	MainKind Kind = "main"
	// Reporting answers the agent that launched it, which is the only one that reads the reply.
	ReportingKind Kind = "reporting"
)

const (
	ReadFileTool          = "read_file"
	RunCommandTool        = "run_command"
	EditFileTool          = "edit_file"
	WriteFileTool         = "write_file"
	GrepTool              = "grep"
	GlobTool              = "glob"
	PlanTool              = "update_plan"
	AskTool               = "request_user_input"
	ReadOutputTool        = "read_tool_output"
	LoadToolsTool         = "load_tools"
	ListSkillsTool        = "list_skills"
	ReadSkillResourceTool = "read_skill_resource"
	FindConversationsTool = "find_conversations"
	ReadTraceTool         = "read_conversation_trace"
	LoaderProvider        = "deferred_tools"
	BrowserProvider       = "browser"
	WebProvider           = "web"
	OutputsProvider       = "context"
	SkillsProvider        = "skills"
	PlanProvider          = "plan"
	SubagentsProvider     = "subagents"
	CronProvider          = "cron"
	WorkspaceProvider     = "workspace"
	ConversationsProvider = "conversations"
)

type Role struct {
	Name    Name
	Kind    Kind
	Rules   string
	Own     []policy.Layer
	Core    []string
	Recalls bool
	// A role may supply its own browser instructions, request a fresh
	// transcript on scheduled runs or defer opening a directory until needed.
	OwnBrowserRules bool
	FreshScheduled  bool
	LazyWorkspace   bool
	Limits
}

// AnswersUser says whether the role's reply is shown to the user, rather than to the agent that launched it.
func (r Role) AnswersUser() bool { return r.Kind != ReportingKind }

// Reporting says whether a role's reply goes back to the agent that launched it.
func Reporting(name string) bool { return roles[Name(name)].Kind == ReportingKind }

type Limits struct {
	MaxModelCalls          int
	MaxToolCalls           int
	MaxConsecutiveFailures int
}

var standard = Limits{MaxModelCalls: 200, MaxToolCalls: 400, MaxConsecutiveFailures: 10}

var readOnly = policy.Settings{Rules: policy.Rules{Deny: []string{EditFileTool, WriteFileTool}}}

var deep = Limits{MaxModelCalls: 400, MaxToolCalls: 1_200, MaxConsecutiveFailures: 10}

// All main turns share the same initial tools. CompactMain is a stored role alias.
var coreTools = []string{RunCommandTool, ReadFileTool, EditFileTool, WriteFileTool, GrepTool, GlobTool}

// readCoreTools is coreTools for a role that may not change files.
var readCoreTools = []string{RunCommandTool, ReadFileTool, GrepTool, GlobTool, ReadOutputTool}

var roles = map[Name]Role{
	FullMain: {Name: FullMain, Kind: MainKind, Rules: fullMainRules, Recalls: true, Core: coreTools,
		Own: []policy.Layer{{Of: "the main agent's role"}}, Limits: standard},
	CompactMain: {Name: CompactMain, Kind: MainKind, Rules: fullMainRules, Recalls: true, Core: coreTools,
		Own: []policy.Layer{{Of: "the main agent's role"}}, Limits: standard},
	GeneralSub: {Name: GeneralSub, Kind: ReportingKind, Rules: generalSubRules, Recalls: true, Core: coreTools,
		Own: []policy.Layer{{Of: "the general subagent's role", Without: []string{SubagentsProvider, CronProvider, ConversationsProvider}}}, Limits: deep},
	VerifySub: {Name: VerifySub, Kind: ReportingKind, Rules: verifySubRules, Recalls: true, Core: readCoreTools,
		Own: []policy.Layer{{Of: "the verify subagent's role", Providers: []string{WorkspaceProvider, BrowserProvider, OutputsProvider, SkillsProvider, PlanProvider, LoaderProvider},
			Settings: readOnly}}, Limits: standard},
}

func RoleOf(name Name) (Role, bool) {
	r, ok := roles[name]
	return r, ok
}

// Having names the roles whose own layers keep a tool, in the order of Names: the agents that can be
// offered it, before a workspace or a conversation's settings take any away.
func Having(t policy.Tool) []Name {
	out := []Name{}
	for _, name := range Names {
		if policy.Kept(roles[name].Own, t) {
			out = append(out, name)
		}
	}
	return out
}

type Action interface{ action() }

type Wait struct{}

type RunTools struct{ Calls []conversation.Item }

type SkipTools struct {
	Calls  []conversation.Item
	Reason string
}

type CallModel struct {
	NoTools bool
	Notice  *conversation.Notice
}

type Finish struct{}

func (Wait) action()      {}
func (RunTools) action()  {}
func (SkipTools) action() {}
func (CallModel) action() {}
func (Finish) action()    {}

func Next(v conversation.View, r Role) Action {
	turn, ok := v.Active()
	if !ok || v.Waiting() != conversation.WaitNone {
		return Wait{}
	}
	items := v.ItemsOf(turn.ID)
	var runnable []conversation.Item
	for _, it := range items {
		if it.Kind == conversation.ItemToolCall && it.Status == conversation.Pending {
			runnable = append(runnable, it)
		}
	}
	from := fresh(items)
	stopped := stop(v, turn.ID, items, from, r)
	switch {
	case len(runnable) > 0 && stopped != "":
		return SkipTools{Calls: runnable, Reason: stopped}
	case len(runnable) > 0:
		return RunTools{Calls: runnable}
	case v.Answered(turn.ID):
		return Finish{}
	}
	told := slices.ContainsFunc(items[from:], func(it conversation.Item) bool { return it.Kind == conversation.ItemNotice })
	if told {
		return CallModel{NoTools: true}
	}
	if stopped != "" {
		notice := concludeNotice
		if r.Kind == ReportingKind {
			notice = concludeReportNotice
		}
		return CallModel{NoTools: true, Notice: &conversation.Notice{Text: fmt.Sprintf(notice, stopped)}}
	}
	return CallModel{}
}

func stop(v conversation.View, turn string, items []conversation.Item, from int, r Role) string {
	if i := slices.IndexFunc(items[from:], declined); i >= 0 {
		return fmt.Sprintf("the user declined %s", items[from+i].Call.Tool)
	}
	calls := 0
	for _, it := range items {
		if it.Kind == conversation.ItemToolCall && it.Status != conversation.Pending {
			calls++
		}
	}
	if calls >= r.MaxToolCalls {
		return fmt.Sprintf("reached the tool call limit (%d)", r.MaxToolCalls)
	}
	failed, last := 0, ""
	for i := len(items) - 1; i >= from; i-- {
		it := items[i]
		if it.Kind != conversation.ItemToolCall {
			continue
		}
		if it.Status != conversation.Errored {
			break
		}
		if failed == 0 {
			last = it.Error
		}
		failed++
	}
	if failed >= r.MaxConsecutiveFailures {
		return fmt.Sprintf("%d consecutive invalid or failed tool calls; last: %s", failed, last)
	}
	if responses(v, turn) >= r.MaxModelCalls {
		return fmt.Sprintf("reached the model call limit (%d)", r.MaxModelCalls)
	}
	return ""
}

func declined(it conversation.Item) bool {
	return it.Kind == conversation.ItemToolCall && it.Status == conversation.Declined
}

func fresh(items []conversation.Item) int {
	called := map[string]bool{}
	for _, it := range items {
		if it.Kind == conversation.ItemToolCall {
			called[it.Response] = true
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind == conversation.ItemUserMessage || it.Kind == conversation.ItemAgentMessage && !called[it.Response] {
			return i + 1
		}
	}
	return 0
}

func responses(v conversation.View, turn string) int {
	n := 0
	for _, r := range v.Responses {
		if r.Turn == turn && !r.Compaction {
			n++
		}
	}
	return n
}

// VerificationSource identifies ways to observe the deliverable. A skill,
// a plan or a handle to a command in another session cannot supply evidence.
func VerificationSource(t policy.Tool) bool {
	if !policy.Kept(roles[VerifySub].Own, t) {
		return false
	}
	switch t.Provider {
	case WorkspaceProvider:
		return t.Name == ReadFileTool || t.Name == GlobTool || t.Name == GrepTool || t.Name == RunCommandTool
	case BrowserProvider:
		return t.Name == "browser_snapshot" || t.Name == "browser_screenshot" || t.Name == "browser_tabs"
	}
	return false
}

// VerificationRestriction is shared by direct calls and deferred discovery.
func VerificationRestriction(role Name, tool string) string {
	if role == VerifySub && (tool == WriteFileTool || tool == EditFileTool) {
		return "Verify cannot create or edit files. Use available observations, existing tests or a short inline check. If blocked, report INCONCLUSIVE."
	}
	return ""
}

// Launchable drops the subagent tools whose role could not work here at all: a subagent is offered
// only when the tools it would keep are still visible, since the rest it could only fail with.
// Which roles there are comes from the table, not from a list repeated here.
func Launchable(visible []policy.Tool) []policy.Tool {
	out := slices.Clone(visible)
	for _, role := range roles {
		if role.Kind == MainKind {
			continue
		}
		workable := slices.ContainsFunc(visible, func(t policy.Tool) bool {
			if role.Name == VerifySub {
				return VerificationSource(t)
			}
			return t.Provider != PlanProvider && t.Provider != OutputsProvider && t.Provider != LoaderProvider && policy.Kept(role.Own, t)
		})
		if !workable {
			out = slices.DeleteFunc(out, func(t policy.Tool) bool { return t.Name == string(role.Name) })
		}
	}
	return out
}

// Old threads retain their stored role as a permission boundary. It is never
// registered as a tool or accepted as a role for a new delegation.
const legacyInvestigator = "explore-sub-agent"

// CurrentName maps stored roles to the current wire and skill catalog names.
func CurrentName(name Name) Name {
	if name == legacyInvestigator {
		return GeneralSub
	}
	return name
}

func RestrictedCommands(name Name) bool {
	return name == VerifySub || name == legacyInvestigator
}

// ResolveTurn applies the original restrictions when resuming an investigation.
func ResolveTurn(name Name, resolve func(Name) (Role, bool)) (Role, bool) {
	r, ok := resolve(CurrentName(name))
	if !ok || name != legacyInvestigator {
		return r, ok
	}
	r.Name = name
	r.Core = readCoreTools
	r.Rules = generalTask + readOnlySubRules + generalReport
	r.Own = append(slices.Clone(r.Own), policy.Layer{
		Of: "the original investigation", Settings: readOnly,
		Providers: []string{WorkspaceProvider, WebProvider, BrowserProvider, OutputsProvider, SkillsProvider, PlanProvider, LoaderProvider},
	})
	return r, true
}
