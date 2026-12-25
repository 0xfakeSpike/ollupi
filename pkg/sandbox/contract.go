package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"regexp"
	"time"
)

type Box interface {
	Run(ctx context.Context, c Command) (Result, error)
	Start(ctx context.Context, c Command, stderr io.Writer) (Process, error)
	Stat(ctx context.Context, path string) (fs.FileInfo, error)
	ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error)
	Open(ctx context.Context, path string) (io.ReadCloser, error)
	WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error
	Move(ctx context.Context, from, to string) error
	// Folder is the folder the environment keeps for name, beside its own
	// (Roots()[0]), made the first time it is asked for: a workspace of its
	// own that is no project, as a hub's.
	Folder(ctx context.Context, name string) (string, error)
	// MakeDir makes a folder, its parent being there, as a person does.
	MakeDir(ctx context.Context, path string) error
	// Trash moves a file or folder to the machine's trash, where a person
	// finds it and puts it back.
	Trash(ctx context.Context, path string) error
	// Terminal starts a person's login shell in a folder, with full
	// access, as their own terminal does.
	Terminal(ctx context.Context, spec TerminalSpec) (Terminal, error)
	Canonical(ctx context.Context, path string) (string, error)
	Directory(ctx context.Context, path string) (string, error)
	Executable(ctx context.Context, program, cwd string) (string, error)
	Same(ctx context.Context, a, b string) bool

	Enforced() bool
	CanEscalate() bool
	Summary() string
	Roots() []string
	Fingerprint() any
	Check(dir string) error
	CheckRead(path string) error
	CheckWrite(roots []string, path string) error
	Transport() http.RoundTripper
	Close() error
}

// CommandStarter is an optional extension for runners supporting live I/O.
type CommandStarter interface {
	StartCommand(context.Context, Command, io.Writer, bool) (CommandStream, error)
}
type CommandStream interface {
	Process
	Wait() (int, error)
	CloseInput() error
}

type Process interface {
	io.ReadWriteCloser
}

func ReadFile(ctx context.Context, b Box, path string, limit int64) ([]byte, error) {
	f, err := b.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("sandbox: %s has more than %d bytes", path, limit)
	}
	return body, nil
}

type Provider interface {
	// Name is what a person calls the provider's sandboxes; the first
	// environment of a user is named it.
	Name() string
	// Check says whether config is one this provider can make a sandbox of:
	// what a user chose for an environment (a template, a region). Empty is
	// the provider's default.
	Check(config json.RawMessage) error
	// Open gives the box of an environment, making its sandbox when the
	// environment has none yet and resuming the one it has otherwise. The
	// box is the caller's until it closes it.
	Open(ctx context.Context, env Env) (Box, error)
	// Remove gets rid of an environment's sandbox for good, once its
	// environment is deleted. A sandbox that is gone already is no error.
	Remove(ctx context.Context, env Env) error
}

// Env is one environment as its provider sees it.
type Env struct {
	User string
	ID   string
	// Config is what the user chose for it, which Check accepted.
	Config json.RawMessage
	// State is what the provider kept of the sandbox last time (Keep), as a
	// cloud sandbox's id: nil before the sandbox is made.
	State json.RawMessage
	// Keep records state for the next Open, before the box is handed out:
	// a sandbox made is found again after a restart.
	Keep func(state json.RawMessage) error
}

// Boxes finds the box of one of a user's environments; an empty
// environment is the user's first.
type Boxes func(ctx context.Context, user, environment string) (Box, error)

// Fixed is Boxes that gives b for every user and environment, for a tool
// used on its own.
func Fixed(b Box) Boxes {
	return func(context.Context, string, string) (Box, error) { return b, nil }
}

type Command struct {
	Program string
	Args    []string
	Cwd     string
	Env     map[string]string
	Timeout time.Duration
	Roots   []string
	// FullAccess runs the command with full access, without the limits the
	// Box puts on commands. A Box that cannot give full access refuses it.
	FullAccess bool
}

type Result struct {
	Stdout, Stderr string
	ExitCode       int
	Signal         string
	// TimedOut says the command was stopped for running past Command.Timeout,
	// which its exit code alone does not tell from a crash.
	TimedOut  bool
	Truncated bool
	Denials   []string
}

type TerminalSpec struct {
	Cwd  string
	Cols int
	Rows int
	// Env adds to or overrides the shell's environment.
	Env map[string]string
}

// Terminal is a running shell: what it prints is read, what the person
// types is written. Close ends it.
type Terminal interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	// Wait waits for the shell to end and answers its exit code.
	Wait() (int, error)
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ValidateEnvNames(names []string) error {
	for _, k := range names {
		if !envName.MatchString(k) {
			return fmt.Errorf("sandbox: invalid environment variable name %q", k)
		}
	}
	return nil
}
