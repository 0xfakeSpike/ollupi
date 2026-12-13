package account

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/google/uuid"
)

var (
	ErrInvalidName       = errors.New("invalid name")
	ErrInvalidGitHubURL  = errors.New("invalid GitHub repository link")
	ErrWorkspaceArchived = errors.New("the workspace is archived; restore it before starting new work")
	ErrInvalidMCPServer  = errors.New("invalid MCP server")
)

const MemoryProvider = "memory"

type Settings struct {
	Redaction    bool
	RedactionKey string
	Memory       bool
	Learn        bool
	Permissions  policy.Settings
	// Model is the connection a new conversation starts with; empty starts
	// with the user's first model.
	Model string
	// LearnModel is the connection that learns memories from finished turns;
	// empty learns none.
	LearnModel string
}

func (s Settings) Layer() policy.Layer {
	l := policy.Layer{Of: "your permission settings", Settings: s.Permissions}
	if !s.Memory {
		l.Without = []string{MemoryProvider}
	}
	return l
}

type WorkspaceKind string

const (
	RadarWorkspace   WorkspaceKind = "radar"
	ProjectWorkspace WorkspaceKind = "project"
	// HubWorkspace is the user's coordinator for conversations across projects.
	HubWorkspace WorkspaceKind = "hub"
	// ScratchWorkspace is the folder of an environment itself: every
	// environment has one, made and deleted with it, and a conversation
	// started in no workspace is in it.
	ScratchWorkspace WorkspaceKind = "scratch"
)

var WorkspaceKinds = []WorkspaceKind{ProjectWorkspace, HubWorkspace, ScratchWorkspace, RadarWorkspace}

// ScratchName is what an environment's scratch workspace is called when it
// is made.
const ScratchName = "Scratch"

type Workspace struct {
	ID   string
	Name string
	// Environment and Root describe a saved checkout or an environment-owned
	// workspace. A repository project can also run in other environments.
	Environment string
	// Root is a saved folder. Scratch uses its environment's folder. Hubs
	// bind a folder on first file access, and repository checkouts can be derived.
	Root         string
	GitHubURL    string
	Kind         WorkspaceKind
	Instructions string
	Providers    Providers
	Settings     policy.Settings
	Created      time.Time
	Updated      time.Time
	Archived     *time.Time
}

func (w Workspace) Layer() policy.Layer {
	return policy.Layer{Of: fmt.Sprintf("the permission settings of workspace %q", w.Name), Settings: w.Settings}
}

const githubSSH = "git@github.com:"

var githubRepository = regexp.MustCompile(`(?i)^(https://github\.com/|git@github\.com:)([a-z0-9_.-]{1,100})/([a-z0-9_.-]{1,104})/?$`)

func githubRepositoryParts(value string) (prefix, slug string) {
	if parts := githubRepository.FindStringSubmatch(strings.TrimSpace(value)); len(parts) == 4 {
		owner, repo := parts[2], strings.TrimSuffix(parts[3], ".git")
		if owner != "." && owner != ".." && repo != "" && repo != "." && repo != ".." && len(repo) <= 100 {
			return parts[1], owner + "/" + repo
		}
	}
	return "", ""
}

// GitHubRepositoryURL normalizes a GitHub link and keeps its transport.
func GitHubRepositoryURL(value string) (string, error) {
	prefix, slug := githubRepositoryParts(value)
	if slug == "" {
		return "", fmt.Errorf("%w: use https://github.com/owner/repository or git@github.com:owner/repository.git", ErrInvalidGitHubURL)
	}
	if strings.EqualFold(prefix, githubSSH) {
		return githubSSH + slug + ".git", nil
	}
	return "https://github.com/" + slug, nil
}

func SameGitHubRepository(a, b string) bool {
	_, left := githubRepositoryParts(a)
	_, right := githubRepositoryParts(b)
	return left != "" && strings.EqualFold(left, right)
}

func (w Workspace) RepositoryProject() bool {
	return w.Kind == ProjectWorkspace && w.GitHubURL != ""
}

// GitHubRepositoryKey is the canonical owner/repository checkout key.
func GitHubRepositoryKey(value string) string {
	_, slug := githubRepositoryParts(value)
	return strings.ToLower(slug)
}

type Providers struct {
	Enabled  []string `json:"enabled,omitempty"`
	Disabled []string `json:"disabled,omitempty"`
}

const maxInstructionsRunes = 20_000

func Instructions(text string) (string, error) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) > maxInstructionsRunes {
		return "", fmt.Errorf("%w: instructions must be at most %d characters", ErrInvalidName, maxInstructionsRunes)
	}
	return text, nil
}

// Scratch is whether the workspace is its environment's own folder.
func (w Workspace) Scratch() bool { return w.Kind == ScratchWorkspace }

// Kept is whether the workspace's folder is one its environment keeps, its
// own (scratch) or the hub's.
func (w Workspace) Kept() bool {
	return w.Kind == ScratchWorkspace || w.Kind == HubWorkspace || w.Kind == RadarWorkspace
}

// NewScratch is the scratch workspace of environment e, made with it.
func NewScratch(e Environment) Workspace {
	return Workspace{ID: uuid.NewString(), Name: ScratchName, Environment: e.ID, Kind: ScratchWorkspace, Created: e.Created, Updated: e.Created}
}

func (w Workspace) Usable() error {
	if w.Archived != nil {
		return fmt.Errorf("workspace %s: %w", w.Name, ErrWorkspaceArchived)
	}
	return nil
}

type TodoStatus string

const (
	TodoOpen    TodoStatus = "open"
	TodoHanded  TodoStatus = "handed"
	TodoDone    TodoStatus = "done"
	TodoDropped TodoStatus = "dropped"
)

var TodoStatuses = []TodoStatus{TodoOpen, TodoHanded, TodoDone, TodoDropped}

// Todo is a task of the user's: something they want done, in which project, and which conversation works on it.
// Ended is when it entered done or dropped, and nil while it is open or handed.
type Todo struct {
	ID        int64
	Parent    int64
	Title     string
	Workspace string
	Thread    string
	Status    TodoStatus
	Notes     string
	Result    string
	Created   time.Time
	Updated   time.Time
	Ended     *time.Time
}

// Environment is one sandbox a user's conversations can run in: a sandbox
// of one of the deployment's providers (pkg/sandbox), made the first time a
// conversation needs it. Config is what the user chose for it; State is
// what the provider keeps of it, as a cloud sandbox's id, and is never shown.
type Environment struct {
	ID       string
	Name     string
	Provider string
	Config   json.RawMessage
	State    json.RawMessage
	Created  time.Time
	Updated  time.Time
}

// NewEnvironment is an environment not made yet: a new id, a sandbox of
// provider with config, and no state.
func NewEnvironment(name, provider string, config json.RawMessage) Environment {
	return Environment{ID: uuid.NewString(), Name: name, Provider: provider, Config: config}
}

type Thread struct {
	ID          string
	Title       string
	Settings    policy.Settings
	Workspace   string
	Environment string
	Parent      string
	ParentItem  string
	Role        string
	Created     time.Time
	Updated     time.Time
	Archived    *time.Time
	Replied     *time.Time
	Read        *time.Time

	// NextConnection overrides the last turn's model until the next turn is queued.
	NextConnection string
}

func (t Thread) Layer() policy.Layer {
	return policy.Layer{Of: "this conversation's permission settings", Settings: t.Settings}
}

func Deployment(s policy.Settings) policy.Layer {
	return policy.Layer{Of: "the default permission settings", Settings: s, Shared: true}
}

func Layers(deployment policy.Layer, optIn []string, s Settings, w Workspace, conversation policy.Layer) []policy.Layer {
	off := slices.DeleteFunc(slices.Clone(optIn), func(p string) bool { return slices.Contains(w.Providers.Enabled, p) })
	off = append(off, w.Providers.Disabled...)
	out := []policy.Layer{deployment, s.Layer(), w.Layer(), {Of: "the providers of this workspace", Without: off}}
	return append(out, conversation)
}

const maxNameRunes = 120

// User is one user of the deployment: the id their data is kept under and
// the name people see them by, empty until someone names them.
type User struct {
	ID   string
	Name string
}

// UserName is a user's name as kept: 1 to 120 characters, trimmed.
func UserName(name string) (string, error) {
	return Name("a user's name", name)
}

func Title(title string, required bool) (string, error) {
	title = strings.TrimSpace(title)
	if (required && title == "") || len([]rune(title)) > maxNameRunes {
		return "", fmt.Errorf("%w: a title must be 1 to %d characters", ErrInvalidName, maxNameRunes)
	}
	return title, nil
}

func Name(what, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > maxNameRunes {
		return "", fmt.Errorf("%w: %s must be 1 to %d characters", ErrInvalidName, what, maxNameRunes)
	}
	return name, nil
}

type MCPServer struct {
	Name    string
	Command string
	Args    []string
	Env     map[string]string
	URL     string
	Headers map[string]string
}

type MCPStatus struct {
	Name      string
	Connected bool
	Tools     int
	Skipped   []string
	Error     string
}

var serverName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

func (s MCPServer) Check(providers []string) error {
	switch {
	case !serverName.MatchString(s.Name) || strings.Contains(s.Name, policy.ProviderSeparator):
		return fmt.Errorf("%w: the name %q must be 1 to 32 letters, digits, '-' or '_', start with a letter or digit, and not contain %q", ErrInvalidMCPServer, s.Name, policy.ProviderSeparator)
	case slices.Contains(providers, s.Name):
		return fmt.Errorf("%w: %q names tools this agent already has", ErrInvalidMCPServer, s.Name)
	case (s.Command == "") == (s.URL == ""):
		return fmt.Errorf("%w: give either a command (stdio) or a URL (HTTP)", ErrInvalidMCPServer)
	case s.Command == "" && (len(s.Args) > 0 || len(s.Env) > 0):
		return fmt.Errorf("%w: args and env are for a command; this server has a URL", ErrInvalidMCPServer)
	case s.URL == "" && len(s.Headers) > 0:
		return fmt.Errorf("%w: headers are for a URL; this server has a command", ErrInvalidMCPServer)
	}
	return nil
}

type CronJob struct {
	ID      string
	Thread  string
	Name    string
	Spec    string
	Prompt  string
	Times   *int
	Runs    int
	Paused  bool
	NextRun time.Time
	Created time.Time
}
