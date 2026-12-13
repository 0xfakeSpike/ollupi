package gateway

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/ask"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/cron"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/jsonrpc"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/wshub"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/run"
	"github.com/0xfakeSpike/ollupi/skill"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool"
	"github.com/0xfakeSpike/ollupi/tool/kit"
	"github.com/coder/websocket"
)

//go:generate go test -run ^TestProtocolSchema$ . -update

const (
	errNotInitialized    = -32002
	errNotFound          = -32004
	errNoActiveTurn      = -32010
	errTurnMismatch      = -32011
	errNoSuchRequest     = -32012
	errWorkspaceArchived = -32014
	errThreadArchived    = -32015
	errThreadBusy        = -32016
	errSearchTimedOut    = -32017
	errRefused           = -32018
	errNoHub             = -32021
	errForbidden         = -32022
)

const (
	methodInitialize  = "initialize"
	methodInitialized = "initialized"
)

const (
	notifyThreadChanged      = "thread/changed"
	notifyTurnChanged        = "turn/changed"
	notifyItemChanged        = "item/changed"
	notifyItemDelta          = "item/delta"
	notifyWorkspaceChanged   = "workspace/changed"
	notifyEnvironmentChanged = "environment/changed"
	notifyCronChanged        = "cron/changed"
	notifySettingsChanged    = "settings/changed"
	notifyMCPServerChanged   = "mcpServer/changed"
	notifyMemoryChanged      = "memory/changed"
	notifyTodoChanged        = "todo/changed"
	notifySkillChanged       = "skill/changed"
	notifyCatalogChanged     = "catalog/changed"
	notifyModelChanged       = "model/changed"
	notifyUserChanged        = "user/changed"
	notifyError              = "error"
)

const (
	requestApproval  = "item/toolCall/requestApproval"
	requestUserInput = "item/tool/requestUserInput"
)

type Reconnect string

const (
	ReconnectNever      Reconnect = "never"
	ReconnectSoon       Reconnect = "soon"
	ReconnectBackoff    Reconnect = "backoff"
	ReconnectRetryAfter Reconnect = "retryAfter"
)

type Ending struct {
	Name      string    `json:"name"`
	Reconnect Reconnect `json:"reconnect"`
}

var protocol = struct {
	methods             map[string]method
	notifications       map[string]reflect.Type
	serverRequests      map[string]serverRequest
	clientNotifications map[string]reflect.Type
	errors              map[int]string
	closes              map[int]Ending
	handshakes          map[int]Ending
	limits              Limits
	paths               map[string]string
}{
	methods: map[string]method{
		methodInitialize:               handleThen((*conn).initialize),
		"thread/start":                 handle((*conn).threadStart),
		"thread/resume":                read(handleThen(threadPage(true))),
		"thread/read":                  read(handleThen(threadPage(false))),
		"thread/list":                  read(handle((*conn).threadList)),
		"thread/updatePermissions":     handle((*conn).threadPermissions),
		"thread/rename":                handle((*conn).threadRename),
		"thread/archive":               handle((*conn).threadArchive),
		"thread/markRead":              handle((*conn).threadMarkRead),
		"thread/delete":                handle((*conn).threadDelete),
		"turn/start":                   handle((*conn).turnStart),
		"turn/steer":                   handle((*conn).turnSteer),
		"turn/interrupt":               handle((*conn).turnInterrupt),
		"model/list":                   read(handle((*conn).modelList)),
		"tool/list":                    read(handle((*conn).toolList)),
		"mcpServer/list":               read(handle((*conn).mcpServerList)),
		"mcpServer/set":                handle((*conn).mcpServerSet),
		"mcpServer/delete":             handle((*conn).mcpServerDelete),
		"workspace/list":               read(handle((*conn).workspaceList)),
		"workspace/add":                handle((*conn).workspaceAdd),
		"workspace/linkRepository":     handle((*conn).workspaceLinkRepository),
		"workspace/rename":             handle((*conn).workspaceRename),
		"workspace/archive":            handle((*conn).workspaceArchive),
		"workspace/startRadar":         handle((*conn).workspaceStartRadar),
		"radar/route":                  handle((*conn).radarRoute),
		"radar/log":                    handle((*conn).radarLog),
		"workspace/startHub":           handle((*conn).workspaceStartHub),
		"workspace/updatePermissions":  handle((*conn).workspacePermissions),
		"workspace/updateInstructions": handle((*conn).workspaceInstructions),
		"workspace/updateProviders":    handle((*conn).workspaceProviders),
		"workspace/resolve":            read(handle((*conn).workspaceResolve)),
		"workspace/listFiles":          read(handle((*conn).workspaceListFiles)),
		"workspace/readFile":           read(handle((*conn).workspaceReadFile)),
		"workspace/statFile":           read(handle((*conn).workspaceStatFile)),
		"workspace/changes":            read(handle((*conn).workspaceChanges)),
		"workspace/diff":               read(handle((*conn).workspaceDiff)),
		"workspace/stage":              handle((*conn).workspaceStage),
		"workspace/unstage":            handle((*conn).workspaceUnstage),
		"workspace/discard":            handle((*conn).workspaceDiscard),
		"workspace/commit":             handle((*conn).workspaceCommit),
		"terminal/open":                handle((*conn).terminalOpen),
		"terminal/resize":              handle((*conn).terminalResize),
		"terminal/close":               handle((*conn).terminalClose),
		"environment/list":             read(handle((*conn).environmentList)),
		"environment/listFolders":      read(handle((*conn).environmentListFolders)),
		"environment/makeFolder":       handle((*conn).environmentMakeFolder),
		"environment/add":              handle((*conn).environmentAdd),
		"environment/rename":           handle((*conn).environmentRename),
		"environment/delete":           handle((*conn).environmentDelete),
		"cron/list":                    read(handle((*conn).cronList)),
		"cron/create":                  handle((*conn).cronCreate),
		"cron/pause":                   handle((*conn).cronPause),
		"cron/delete":                  handle((*conn).cronDelete),
		"memory/list":                  read(handle((*conn).memoryList)),
		"memory/status":                read(handle((*conn).memoryStatus)),
		"memory/update":                handle((*conn).memoryUpdate),
		"memory/move":                  handle((*conn).memoryMove),
		"memory/review":                handle((*conn).memoryReview),
		"memory/forget":                handle((*conn).memoryForget),
		"skill/list":                   read(handle((*conn).skillList)),
		"skill/read":                   read(handle((*conn).skillRead)),
		"skill/set":                    handle((*conn).skillSet),
		"skill/delete":                 handle((*conn).skillDelete),
		"skill/parse":                  read(handle((*conn).skillParse)),
		"catalog/read":                 operator(read(handle((*conn).catalogRead))),
		"catalog/set":                  operator(handle((*conn).catalogSet)),
		"user/read":                    read(handle((*conn).userRead)),
		"user/update":                  handle((*conn).userUpdate),
		"user/list":                    operator(read(handle((*conn).userList))),
		"user/create":                  operator(handle((*conn).userCreate)),
		"user/delete":                  operator(handle((*conn).userDelete)),
		"usage/query":                  read(handle((*conn).usageQuery)),
		"presence/record":              handle((*conn).presenceRecord),
		"presence/summary":             read(handle((*conn).presenceSummary)),
		"search":                       read(handle((*conn).search)),
		"todo/list":                    handle((*conn).todoList),
		"todo/add":                     handle((*conn).todoAdd),
		"todo/update":                  handle((*conn).todoUpdate),
		"settings/read":                read(handle((*conn).settingsRead)),
		"settings/update":              handle((*conn).settingsUpdate),
		"settings/updatePermissions":   handle((*conn).settingsPermissions),
		"clientTool/list":              read(handle((*conn).clientToolList)),
		"clientTool/describe":          handle((*conn).clientToolDescribe),
		"clientTool/result":            handle((*conn).clientToolResult),
		"clientTool/readFile":          read(handle((*conn).clientToolReadFile)),
	},
	notifications: map[string]reflect.Type{
		notifyThreadChanged:      reflect.TypeFor[ThreadChangedNotification](),
		notifyTurnChanged:        reflect.TypeFor[TurnChangedNotification](),
		notifyItemChanged:        reflect.TypeFor[ItemChangedNotification](),
		notifyItemDelta:          reflect.TypeFor[DeltaNotification](),
		notifyWorkspaceChanged:   reflect.TypeFor[WorkspaceChangedNotification](),
		notifyEnvironmentChanged: reflect.TypeFor[EnvironmentChangedNotification](),
		notifyCronChanged:        reflect.TypeFor[CronChangedNotification](),
		notifySettingsChanged:    reflect.TypeFor[SettingsChangedNotification](),
		notifyMCPServerChanged:   reflect.TypeFor[MCPServerChangedNotification](),
		notifyMemoryChanged:      reflect.TypeFor[MemoryChangedNotification](),
		notifyTodoChanged:        reflect.TypeFor[TodoChangedNotification](),
		notifySkillChanged:       reflect.TypeFor[SkillChangedNotification](),
		notifyCatalogChanged:     reflect.TypeFor[CatalogChangedNotification](),
		notifyModelChanged:       reflect.TypeFor[ModelChangedNotification](),
		notifyUserChanged:        reflect.TypeFor[UserChangedNotification](),
		notifyError:              reflect.TypeFor[ErrorNotification](),
	},
	serverRequests: map[string]serverRequest{
		requestApproval:  {reflect.TypeFor[ApprovalRequestParams](), reflect.TypeFor[ApprovalResponse]()},
		requestUserInput: {reflect.TypeFor[UserInputRequestParams](), reflect.TypeFor[UserInputResponse]()},
	},
	clientNotifications: map[string]reflect.Type{
		methodInitialized: reflect.TypeFor[Empty](),
	},
	errors: map[int]string{
		jsonrpc.CodeParseError:     "parseError",
		jsonrpc.CodeInvalidRequest: "invalidRequest",
		jsonrpc.CodeMethodNotFound: "methodNotFound",
		jsonrpc.CodeInvalidParams:  "invalidParams",
		jsonrpc.CodeInternalError:  "internalError",
		jsonrpc.CodeServerError:    "serverError",
		errNotInitialized:          "notInitialized",
		errNotFound:                "notFound",
		errNoActiveTurn:            "noActiveTurn",
		errTurnMismatch:            "turnMismatch",
		errNoSuchRequest:           "noSuchRequest",
		errWorkspaceArchived:       "workspaceArchived",
		errThreadArchived:          "threadArchived",
		errThreadBusy:              "threadBusy",
		errSearchTimedOut:          "searchTimedOut",
		errRefused:                 "refused",
		errNoHub:                   "noHub",
		errForbidden:               "forbidden",
	},
	closes: map[int]Ending{
		int(websocket.StatusGoingAway):       {"goingAway", ReconnectSoon},
		int(websocket.StatusAbnormalClosure): {"abnormal", ReconnectBackoff},
		int(websocket.StatusPolicyViolation): {"policyViolation", ReconnectBackoff},
		int(websocket.StatusMessageTooBig):   {"messageTooBig", ReconnectBackoff},
		int(websocket.StatusInternalError):   {"internalError", ReconnectBackoff},
		int(wshub.StatusReplaced):            {"replaced", ReconnectNever},
	},
	handshakes: map[int]Ending{
		http.StatusUnauthorized:        {"unauthorized", ReconnectNever},
		http.StatusForbidden:           {"forbidden", ReconnectNever},
		http.StatusInternalServerError: {"internalError", ReconnectBackoff},
		http.StatusServiceUnavailable:  {"unavailable", ReconnectRetryAfter},
	},
	limits: Limits{SearchRunes: app.MaxSearchRunes, SearchTerms: app.MaxSearchTerms, SkillBytes: skill.MaxBytes,
		DeviceOutputBytes: app.MaxDeviceOutputBytes, DeviceFileBytes: app.MaxDeviceFileBytes, MessageBytes: maxMessageBytes,
		DeviceWaitSeconds: int(run.ClientWait / time.Second)},
	paths: map[string]string{"attachment": AttachmentPath, "upload": UploadPath, "workspaceFile": WorkspaceFilePath, "terminal": TerminalPath},
}

type Limits struct {
	SearchRunes int `json:"searchRunes"`
	SearchTerms int `json:"searchTerms"`
	SkillBytes  int `json:"skillBytes"`
	// MessageBytes is the largest message a client may send; a device's
	// result, its files in base64 among it, fits in one.
	MessageBytes int `json:"messageBytes"`
	// DeviceOutputBytes is the most of a device's output the agent reads,
	// and DeviceFileBytes the largest file a device reads or saves.
	DeviceOutputBytes int `json:"deviceOutputBytes"`
	DeviceFileBytes   int `json:"deviceFileBytes"`
	// DeviceWaitSeconds is how long a call waits for its device at each
	// stage before it fails.
	DeviceWaitSeconds int `json:"deviceWaitSeconds"`
}

type method struct {
	params, result reflect.Type
	call           func(c *conn, ctx context.Context, params json.RawMessage) (any, func(), *jsonrpc.Error)
	read           bool
	// operator is a method only the deployment's operator may call; a user's
	// connection is answered forbidden.
	operator bool
}

func read(m method) method {
	m.read = true
	return m
}

func operator(m method) method {
	m.operator = true
	return m
}

func concurrent(name string) bool {
	return protocol.methods[name].read
}

type serverRequest struct {
	params, result reflect.Type
}

func handle[P, R any](h func(*conn, context.Context, P) (R, error)) method {
	return handleThen(func(c *conn, ctx context.Context, p P) (R, func(), error) {
		r, err := h(c, ctx, p)
		return r, nil, err
	})
}

func handleThen[P, R any](h func(*conn, context.Context, P) (R, func(), error)) method {
	return method{
		params: reflect.TypeFor[P](),
		result: reflect.TypeFor[R](),
		call: func(c *conn, ctx context.Context, raw json.RawMessage) (any, func(), *jsonrpc.Error) {
			var p P
			if err := jsonrpc.DecodeParams(raw, &p); err != nil {
				return nil, nil, err
			}
			result, after, err := h(c, ctx, p)
			if err != nil {
				return nil, nil, serverError(err)
			}
			return result, after, nil
		},
	}
}

//go:embed protocol.schema.json
var protocolSchema []byte

var protocolSHA256 = func() string {
	sum := sha256.Sum256(protocolSchema)
	return hex.EncodeToString(sum[:])
}()

type Empty struct{}

type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeParams struct {
	ClientInfo ClientInfo `json:"clientInfo"`
	// Device names the user's device the connection is from; a connection
	// from one picks up the calls handed to it (clientTool/list, and the
	// items whose client names it).
	Device *DeviceInfo `json:"device,omitempty"`
	// Tools are the tools the device runs, for as long as it stays
	// connected: the agent sees them from its next run on.
	Tools []DeviceProvider `json:"tools,omitempty"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeResult struct {
	ServerInfo     ServerInfo `json:"serverInfo"`
	ProtocolSHA256 string     `json:"protocolSha256"`
}

type ThreadStartParams struct {
	// FirstMessage uses a fresh UUID v4 as its threadId. Repeat it to recover the same thread.
	// A hub may already have a current conversation. Always use the returned
	// thread ID: the message is queued there, keyed by the proposed UUID.
	FirstMessage   *TurnStartParams `json:"firstMessage,omitempty"`
	ApprovalPolicy string           `json:"approvalPolicy,omitempty"`
	// WorkspaceID is the workspace to start in; omitted, the scratch
	// workspace of EnvironmentID, or of the user's first environment.
	WorkspaceID   string `json:"workspaceId,omitempty"`
	EnvironmentID string `json:"environmentId,omitempty"`
	Title         string `json:"title,omitempty"`
}

type ThreadPermissionsParams struct {
	ThreadID string `json:"threadId"`
	policy.Settings
}

type ThreadPageParams struct {
	ThreadID  string `json:"threadId"`
	BeforeSeq int64  `json:"beforeSeq,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type ThreadPageResult struct {
	ThreadView
	HasMore bool `json:"hasMore"`
}

type ThreadResult struct {
	Thread ThreadRow `json:"thread"`
}

type ThreadListParams struct {
	WorkspaceID *string       `json:"workspaceId,omitempty"`
	Archived    bool          `json:"archived,omitempty"`
	After       *ThreadCursor `json:"after,omitempty"`
	Limit       int           `json:"limit,omitempty"`
}

type ThreadCursor struct {
	UpdatedAt time.Time `json:"updatedAt"`
	CreatedAt time.Time `json:"createdAt"`
	ID        string    `json:"id"`
}

type ThreadRenameParams struct {
	ThreadID string `json:"threadId"`
	Title    string `json:"title"`
}

type ThreadMarkReadParams struct {
	ThreadID string `json:"threadId"`
}

type ThreadArchiveParams struct {
	ThreadID string `json:"threadId"`
	Archived *bool  `json:"archived"`
}

type ThreadDeleteParams struct {
	ThreadID string `json:"threadId"`
}

type ThreadChangedNotification struct {
	ThreadID string     `json:"threadId"`
	Thread   *ThreadRow `json:"thread"`
	Seq      int64      `json:"seq"`
}

type TurnChangedNotification struct {
	ThreadID string  `json:"threadId"`
	Turn     TurnRow `json:"turn"`
	Seq      int64   `json:"seq"`
}

type ItemChangedNotification struct {
	ThreadID string  `json:"threadId"`
	Item     ItemRow `json:"item"`
	Seq      int64   `json:"seq"`
}

type DeltaNotification struct {
	ThreadID string                `json:"threadId"`
	TurnID   string                `json:"turnId"`
	ItemID   string                `json:"itemId"`
	Type     conversation.ItemKind `json:"type"`
	Delta    string                `json:"delta"`
	Offset   int                   `json:"offset"`
}

type ErrorNotification struct {
	ThreadID string `json:"threadId,omitempty"`
	TurnID   string `json:"turnId,omitempty"`
	ItemID   string `json:"itemId,omitempty"`
	Message  string `json:"message"`
}

type ThreadListResult struct {
	Data    []ThreadRow `json:"data"`
	HasMore bool        `json:"hasMore"`
	Seq     int64       `json:"seq"`
}

type ModelListResult struct {
	Data    []llm.Model `json:"data"`
	Default string      `json:"default"`
	Seq     int64       `json:"seq"`
}

// ModelChangedNotification is the models a user chooses among after the
// catalog changed, and the one their conversations now start with.
type ModelChangedNotification struct {
	Data    []llm.Model `json:"data"`
	Default string      `json:"default"`
	Seq     int64       `json:"seq"`
}

// ModelProviderRow is one provider of the catalog, an API account with its
// key, and the models it serves, in order. Only the operator reads or
// writes it.
type ModelProviderRow struct {
	ID      string                  `json:"id"`
	API     account.ModelAPI        `json:"api"`
	BaseURL string                  `json:"baseUrl,omitempty"`
	APIKey  string                  `json:"apiKey,omitempty"`
	Models  []account.ProviderModel `json:"models"`
}

// UserRow is a user of the deployment: the id a connection's token names,
// and the name people see them by, empty until someone names them.
type UserRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type UserResult struct {
	User UserRow `json:"user"`
}

type UserListResult struct {
	Data []UserRow `json:"data"`
	Seq  int64     `json:"seq"`
}

type UserCreateParams struct {
	Name string `json:"name"`
}

type UserDeleteParams struct {
	ID string `json:"id"`
}

type UserUpdateParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UserChangedNotification is a user after they were made or renamed: the
// operator hears of every user, a user only of themself.
type UserChangedNotification struct {
	User UserRow `json:"user"`
	Seq  int64   `json:"seq"`
}

type CatalogResult struct {
	Data []ModelProviderRow `json:"data"`
	Seq  int64              `json:"seq"`
}

// CatalogSetParams replaces the catalog whole: the first provider's first
// model is the one a user starts with until they choose.
type CatalogSetParams struct {
	Data []ModelProviderRow `json:"data"`
}

type CatalogChangedNotification struct {
	Data []ModelProviderRow `json:"data"`
	Seq  int64              `json:"seq"`
}

type ToolDescriptor struct {
	Provider    string           `json:"provider"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Annotations tool.Annotations `json:"annotations"`
	InputSchema map[string]any   `json:"input_schema"`
	// Roles are the agents whose role keeps the tool.
	Roles []agent.Name `json:"roles"`
}

type ToolListResult struct {
	Data []ToolDescriptor `json:"data"`
}

type MCPServerListResult struct {
	Data []MCPServer `json:"data"`
	Seq  int64       `json:"seq"`
}

type MCPServer struct {
	MCPServerConfig
	Status *MCPServerStatus `json:"status,omitempty"`
	// Roles are the agents whose role keeps the server's tools.
	Roles []agent.Name `json:"roles"`
}

type MCPServerStatus struct {
	Name         string   `json:"name"`
	Connected    bool     `json:"connected"`
	Tools        int      `json:"tools"`
	SkippedTools []string `json:"skippedTools,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type MCPServerDeleteParams struct {
	Name string `json:"name"`
}

type MCPServerChangedNotification struct {
	Name   string     `json:"name"`
	Server *MCPServer `json:"server"`
	Seq    int64      `json:"seq"`
}

type SkillListResult struct {
	Data []SkillRow `json:"data"`
	Seq  int64      `json:"seq"`
}

type SkillNameParams struct {
	Name string `json:"name"`
}

type SkillReadResult struct {
	Skill        SkillRow    `json:"skill"`
	Instructions string      `json:"instructions"`
	Files        []SkillFile `json:"files"`
}

type SkillSetParams struct {
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Version      string       `json:"version,omitempty"`
	Instructions string       `json:"instructions"`
	Roles        []agent.Name `json:"roles"`
	Files        []SkillFile  `json:"files,omitempty"`
}

// SkillParseParams is a skill folder in the Agent Skills format, as a client
// read it: the folder's name, which is the skill's, and its files by their
// paths in it, SKILL.md among them, each in base64.
type SkillParseParams struct {
	Folder string            `json:"folder"`
	Files  []SkillFolderFile `json:"files"`
}

type SkillFolderFile struct {
	Path       string `json:"path"`
	Data       string `json:"data"`
	Executable bool   `json:"executable,omitempty"`
}

// SkillParseResult is the folder's skill as skill/set takes it, without the
// agents it is given to, which the person chooses. Skipped are the files
// ollupi keeps none of.
type SkillParseResult struct {
	Skill   SkillFields `json:"skill"`
	Skipped []string    `json:"skipped"`
}

type SkillFields struct {
	Name         string      `json:"name"`
	Description  string      `json:"description"`
	Version      string      `json:"version,omitempty"`
	Instructions string      `json:"instructions"`
	Files        []SkillFile `json:"files"`
}

type SkillResult struct {
	Skill SkillRow `json:"skill"`
}

type SkillChangedNotification struct {
	Name  string    `json:"name"`
	Skill *SkillRow `json:"skill"`
	Seq   int64     `json:"seq"`
}

// UserInput is a part of a message: "text" with Text; "upload", a file
// the person uploaded (POST to the upload path), with UploadID; or
// "workspaceFile", a file of a workspace, with WorkspaceID and Path
// relative to its root.
type UserInput struct {
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	UploadID    string `json:"uploadId,omitempty"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path,omitempty"`
}

// UploadResult answers an upload: the id a message names the file by, and
// the file as it will be attached.
type UploadResult struct {
	UploadID string `json:"uploadId"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"`
}

type TurnStartParams struct {
	ClientRequestID string      `json:"clientRequestId,omitempty"`
	ThreadID        string      `json:"threadId"`
	Input           []UserInput `json:"input"`
	Connection      string      `json:"connection,omitempty"`
}

type TurnSteerParams struct {
	ClientRequestID string      `json:"clientRequestId,omitempty"`
	ThreadID        string      `json:"threadId"`
	Input           []UserInput `json:"input"`
	ExpectedTurnID  string      `json:"expectedTurnId"`
}

type TurnSteerResult struct {
	TurnID string `json:"turnId"`
}

type TurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type TurnResult struct {
	Turn TurnRow `json:"turn"`
}

type WorkspaceListResult struct {
	Data []WorkspaceRow `json:"data"`
	Seq  int64          `json:"seq"`
}

type WorkspaceAddParams struct {
	// Path alone registers a local folder in the This Computer environment.
	// With a repository URL it imports an existing checkout.
	Path      string `json:"path,omitempty"`
	Name      string `json:"name,omitempty"`
	GitHubURL string `json:"githubUrl,omitempty"`
	// EnvironmentID is the environment whose folder path is; omitted, the
	// user's first.
	EnvironmentID string `json:"environmentId,omitempty"`
}

type WorkspaceLinkRepositoryParams struct {
	WorkspaceID string `json:"workspaceId"`
	GitHubURL   string `json:"githubUrl"`
}

type WorkspaceRenameParams struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
}

type WorkspaceArchiveParams struct {
	WorkspaceID string `json:"workspaceId"`
	Archived    *bool  `json:"archived"`
}

type WorkspaceInstructionsParams struct {
	WorkspaceID  string `json:"workspaceId"`
	Instructions string `json:"instructions"`
}

type WorkspaceProvidersParams struct {
	WorkspaceID string `json:"workspaceId"`
	account.Providers
}

type WorkspacePermissionsParams struct {
	WorkspaceID string `json:"workspaceId"`
	policy.Settings
}

type WorkspaceResult struct {
	Workspace WorkspaceRow `json:"workspace"`
}

type WorkspaceChangedNotification struct {
	Workspace WorkspaceRow `json:"workspace"`
	Seq       int64        `json:"seq"`
}

type EnvironmentListResult struct {
	Data []EnvironmentRow `json:"data"`
	Seq  int64            `json:"seq"`
	// Providers are the sandboxes the deployment offers an environment of,
	// the one every user's first environment is of first.
	Providers []SandboxProviderRow `json:"providers"`
}

type SandboxProviderRow struct {
	// The first environment of this provider accepts local folder workspaces.
	LocalFolders bool   `json:"localFolders,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	// Endpoint, TokenConfigured and RootPath are connection metadata for operators.
	Endpoint        string `json:"endpoint,omitempty"`
	TokenConfigured bool   `json:"tokenConfigured,omitempty"`
	RootPath        string `json:"rootPath,omitempty"`
}

type EnvironmentAddParams struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	// Config is what the provider makes the sandbox of: a template, a
	// region. Omitted, it is the provider's default.
	Config map[string]any `json:"config,omitempty"`
}

type EnvironmentRenameParams struct {
	EnvironmentID string `json:"environmentId"`
	Name          string `json:"name"`
}

type EnvironmentDeleteParams struct {
	EnvironmentID string `json:"environmentId"`
}

type EnvironmentResult struct {
	Environment EnvironmentRow `json:"environment"`
}

type EnvironmentChangedNotification struct {
	EnvironmentID string          `json:"environmentId"`
	Environment   *EnvironmentRow `json:"environment"`
	Seq           int64           `json:"seq"`
}

type CronListParams struct {
	ThreadID string `json:"threadId,omitempty"`
}

type CronListResult struct {
	Data []CronJobRow `json:"data"`
	Seq  int64        `json:"seq"`
}

type CronChangedNotification struct {
	ID       string      `json:"id"`
	ThreadID string      `json:"threadId"`
	Job      *CronJobRow `json:"job"`
	Seq      int64       `json:"seq"`
}

type CronCreateParams struct {
	ThreadID string `json:"threadId"`
	Name     string `json:"name"`
	Spec     string `json:"spec"`
	Prompt   string `json:"prompt"`
	Times    *int   `json:"times,omitempty"`
}

type CronPauseParams struct {
	ThreadID string `json:"threadId"`
	Name     string `json:"name"`
	Paused   *bool  `json:"paused"`
}

type CronDeleteParams struct {
	ThreadID string `json:"threadId"`
	Name     string `json:"name"`
}

type CronResult struct {
	Job CronJobRow `json:"job"`
}

type MemoryListParams struct {
	Scope       memory.Scope `json:"scope"`
	WorkspaceID string       `json:"workspaceId,omitempty"`
}

type MemoryListResult struct {
	Data []MemoryRow `json:"data"`
	Seq  int64       `json:"seq"`
}

type MemoryUpdateParams struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type MemoryMoveParams struct {
	ID string `json:"id"`
}

type MemoryForgetParams struct {
	ID string `json:"id"`
}

type MemoryResult struct {
	Memory MemoryRow `json:"memory"`
}

type MemoryChangedNotification struct {
	Memory MemoryRow `json:"memory"`
	Seq    int64     `json:"seq"`
}

type UsageQueryParams struct {
	From          time.Time        `json:"from"`
	To            time.Time        `json:"to"`
	GroupBy       store.UsageGroup `json:"groupBy"`
	OffsetMinutes int              `json:"offsetMinutes,omitempty"`
}

type UsageQueryResult struct {
	Data []UsageRow `json:"data"`
}

// UsageRow is one bucket of the aggregation: a day (YYYY-MM-DD in the caller's
// time zone), a workspace ID, an API's name or a model name, with the API that
// served the rows and how many model responses it adds up. Provider is the
// API's name for a model grouping, and empty otherwise.
type UsageRow struct {
	Key      string `json:"key"`
	Provider string `json:"provider,omitempty"`
	Calls    int64  `json:"calls"`
	conversation.Usage
}

// PresenceRecordParams appends stretches of time the user spent in the app.
type PresenceRecordParams struct {
	Rows []PresenceInput `json:"rows"`
}

// PresenceInput is one stretch: what the app was showing, and when. Sending the
// same id again only extends the stretch it already recorded.
type PresenceInput struct {
	ID          string              `json:"id"`
	ThreadID    string              `json:"threadId,omitempty"`
	WorkspaceID string              `json:"workspaceId,omitempty"`
	State       store.PresenceState `json:"state"`
	Start       time.Time           `json:"start"`
	End         time.Time           `json:"end"`
}

type PresenceSummaryParams struct {
	From          time.Time           `json:"from"`
	To            time.Time           `json:"to"`
	GroupBy       store.PresenceGroup `json:"groupBy"`
	OffsetMinutes int                 `json:"offsetMinutes,omitempty"`
}

type PresenceSummaryResult struct {
	Data []PresenceRow `json:"data"`
}

// PresenceRow is one bucket of the aggregation: a thread ID, a
// workspace ID, a day (YYYY-MM-DD in the caller's time zone) or "" for the
// whole app, and the seconds it holds.
type PresenceRow struct {
	Key     string `json:"key"`
	Seconds int64  `json:"seconds"`
}

type SearchParams struct {
	Query       string `json:"query"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

type SearchResult struct {
	Found
	Memories []MemoryRow `json:"memories"`
}

type SettingsUpdateParams struct {
	Redaction *bool `json:"redaction,omitempty"`
	Memory    *bool `json:"memory,omitempty"`
	Learn     *bool `json:"learn,omitempty"`
	// Model is the one of the deployment's models a new conversation starts
	// with; empty is the first.
	Model *string `json:"model,omitempty"`
	// LearnModel is the one of the deployment's models that learns the
	// user's memories; empty learns none.
	LearnModel *string `json:"learnModel,omitempty"`
}

type SettingsReadResult struct {
	SettingsRow
	Seq int64 `json:"seq"`
}

type SettingsChangedNotification struct {
	SettingsRow
	Seq int64 `json:"seq"`
}

type SettingsPermissionsParams struct {
	policy.Settings
}

type ApprovalRequestParams struct {
	ThreadID           string                  `json:"threadId"`
	TurnID             string                  `json:"turnId"`
	ItemID             string                  `json:"itemId"`
	ApprovalID         string                  `json:"approvalId"`
	Server             string                  `json:"server"`
	Tool               string                  `json:"tool"`
	Arguments          json.RawMessage         `json:"arguments"`
	PreparedExecution  json.RawMessage         `json:"preparedExecution,omitempty"`
	Reason             string                  `json:"reason,omitempty"`
	Content            string                  `json:"content,omitempty"`
	SuggestedRules     []string                `json:"suggestedRules,omitempty"`
	Escalated          bool                    `json:"escalated,omitempty"`
	AvailableDecisions []conversation.Decision `json:"availableDecisions"`
}

type ApprovalResponse struct {
	Decision conversation.Decision `json:"decision"`
}

type UserInputRequestParams struct {
	ThreadID  string         `json:"threadId"`
	TurnID    string         `json:"turnId"`
	ItemID    string         `json:"itemId"`
	Questions []ask.Question `json:"questions"`
}

type UserInputResponse struct {
	Answers ask.Answers `json:"answers"`
	Skipped bool        `json:"skipped,omitempty"`
}

type TodoListParams struct {
	Statuses []account.TodoStatus `json:"statuses,omitempty"`
	Limit    int                  `json:"limit,omitempty"`
}

type TodoListResult struct {
	Data []TodoRow `json:"data"`
	More bool      `json:"more,omitempty"`
	Seq  int64     `json:"seq"`
}

type TodoAddParams struct {
	Title    string `json:"title"`
	Notes    string `json:"notes,omitempty"`
	ParentID int64  `json:"parentId,omitempty"`
}

// TodoUpdateParams changes the fields it names of a todo: a field left out stays as it is, and "" or a parentId of 0 clears it.
type TodoUpdateParams struct {
	ID       int64               `json:"id"`
	ParentID *int64              `json:"parentId,omitempty"`
	Title    *string             `json:"title,omitempty"`
	Status   *account.TodoStatus `json:"status,omitempty"`
	Notes    *string             `json:"notes,omitempty"`
	Result   *string             `json:"result,omitempty"`
	ThreadID *string             `json:"threadId,omitempty"`
}

type TodoResult struct {
	Todo TodoRow `json:"todo"`
}

type TodoChangedNotification struct {
	Todo TodoRow `json:"todo"`
	Seq  int64   `json:"seq"`
}

var errorCodes = []struct {
	err  error
	code int
}{
	{store.ErrNotFound, errNotFound},
	{app.ErrNoActiveTurn, errNoActiveTurn},
	{app.ErrTurnMismatch, errTurnMismatch},
	{app.ErrNoSuchRequest, errNoSuchRequest},
	{account.ErrWorkspaceArchived, errWorkspaceArchived},
	{app.ErrThreadBusy, errThreadBusy},
	{app.ErrCheckoutChanged, errThreadBusy},
	{app.ErrNoHub, errNoHub},
	{app.ErrThreadArchived, errThreadArchived},
	{app.ErrQueueFull, errThreadBusy},
	{conversation.ErrRefused, errRefused},
	{app.ErrEnvironmentInUse, jsonrpc.CodeInvalidParams},
	{app.ErrFirstEnvironment, jsonrpc.CodeInvalidParams},
	{app.ErrScratchWorkspace, jsonrpc.CodeInvalidParams},
	{app.ErrNotARepository, jsonrpc.CodeInvalidParams},
	{app.ErrNoTerminal, errNotFound},
	{app.ErrInvalidEnvironment, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidMessage, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidAnswer, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidDecision, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidPath, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidQuery, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidPresence, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidTodo, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidDeviceFile, jsonrpc.CodeInvalidParams},
	{app.ErrInvalidUser, jsonrpc.CodeInvalidParams},
	{app.ErrSearchTimedOut, errSearchTimedOut},
	{account.ErrInvalidModelProvider, jsonrpc.CodeInvalidParams},
	{account.ErrInvalidName, jsonrpc.CodeInvalidParams},
	{account.ErrInvalidGitHubURL, jsonrpc.CodeInvalidParams},
	{account.ErrInvalidMCPServer, jsonrpc.CodeInvalidParams},
	{account.ErrUnknownModel, jsonrpc.CodeInvalidParams},
	{policy.ErrInvalidSettings, jsonrpc.CodeInvalidParams},
	{memory.ErrInvalidChange, jsonrpc.CodeInvalidParams},
	{skill.ErrInvalid, jsonrpc.CodeInvalidParams},
	{kit.ErrUnknownTool, jsonrpc.CodeInvalidParams},
	{kit.ErrInvalidArguments, jsonrpc.CodeInvalidParams},
	{cron.ErrInvalidJob, jsonrpc.CodeInvalidParams},
}

func serverError(err error) *jsonrpc.Error {
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	for _, e := range errorCodes {
		if errors.Is(err, e.err) {
			return jsonrpc.Errorf(e.code, "%v", err)
		}
	}
	return jsonrpc.Errorf(jsonrpc.CodeServerError, "the request could not be completed")
}
