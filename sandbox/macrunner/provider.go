// Package macrunner connects an Ollupi environment to a preconfigured Mac runner.
package macrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

const root = "/workspace"

var jobName = regexp.MustCompile("^[a-z0-9-]+$")

type Provider struct {
	base, token string
	client      *http.Client
}

func New(address, token string) (*Provider, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, errors.New("Mac runner requires an HTTPS URL (HTTP only on loopback)")
	}
	if ok, _ := regexp.MatchString("^[a-f0-9]{64}$", token); !ok {
		return nil, errors.New("Mac runner requires a 32-byte hex token")
	}
	return &Provider{strings.TrimRight(u.String(), "/"), token, &http.Client{
		Timeout:       35 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (*Provider) Name() string                       { return "Mac Sandbox" }
func (p *Provider) Endpoint() string                 { return p.base }
func (*Provider) EnvironmentRoot(sandbox.Env) string { return root }

func (*Provider) Check(config json.RawMessage) error {
	switch strings.TrimSpace(string(config)) {
	case "", "null", "{}":
		return nil
	default:
		return errors.New("Mac runner workspace is configured on the runner")
	}
}
func (*Provider) Remove(context.Context, sandbox.Env) error { return nil }
func (p *Provider) Open(ctx context.Context, _ sandbox.Env) (sandbox.Box, error) {
	if err := p.request(ctx, http.MethodGet, "/health", nil); err != nil {
		return nil, err
	}
	m := &machine{p}
	return &box{Box: sandbox.Remote(m, []string{root}, "Mac runner: read-only files and configured jobs")}, nil
}

func (p *Provider) request(ctx context.Context, method, route string, target any) error {
	req, err := http.NewRequestWithContext(ctx, method, p.base+route, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	res, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("Mac runner unavailable: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusNotFound {
			return fs.ErrNotExist
		}
		return fmt.Errorf("Mac runner: %s", res.Status)
	}
	if target == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 7<<20)).Decode(target)
}

type machine struct{ provider *Provider }
type reply struct {
	Stdout, Stderr, Signal string
	Truncated              bool
	ExitCode               *int
}

func (m *machine) Run(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	if c.FullAccess || !jobName.MatchString(c.Program) || len(c.Args) != 0 || len(c.Env) != 0 ||
		(c.Cwd != "" && c.Cwd != root) {
		return sandbox.Result{}, errors.New("Mac runner executes configured job names at /workspace without arguments or environment overrides")
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	var out reply
	if err := m.provider.request(ctx, http.MethodPost, "/v1/jobs/"+c.Program, &out); err != nil {
		return sandbox.Result{}, err
	}
	if out.ExitCode == nil {
		return sandbox.Result{}, errors.New("Mac runner did not return an exit code")
	}
	return sandbox.Result{Stdout: out.Stdout, Stderr: out.Stderr, ExitCode: *out.ExitCode, Signal: out.Signal, Truncated: out.Truncated}, nil
}

func (m *machine) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	rel, ok := strings.CutPrefix(path.Clean(name), root+"/")
	if !ok {
		return nil, fs.ErrPermission
	}
	var out reply
	if err := m.provider.request(ctx, http.MethodGet, "/v1/file?path="+url.QueryEscape(rel), &out); err != nil {
		return nil, err
	}
	if out.ExitCode == nil || *out.ExitCode != 0 {
		return nil, errors.New("Mac runner file read failed")
	}
	return io.NopCloser(strings.NewReader(out.Stdout)), nil
}

func (m *machine) Stat(ctx context.Context, name string) (fs.FileInfo, error) {
	if name == root {
		return fileInfo{name: path.Base(name), mode: fs.ModeDir | 0555}, nil
	}
	r, err := m.Open(ctx, name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	size, err := io.Copy(io.Discard, r)
	if err != nil {
		return nil, err
	}
	return fileInfo{name: path.Base(name), mode: 0444, size: size}, nil
}

type fileInfo struct {
	name string
	mode fs.FileMode
	size int64
}

func (f fileInfo) Name() string       { return f.name }
func (f fileInfo) Size() int64        { return f.size }
func (f fileInfo) Mode() fs.FileMode  { return f.mode }
func (f fileInfo) ModTime() time.Time { return time.Time{} }
func (f fileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fileInfo) Sys() any           { return nil }

func (*machine) Start(context.Context, sandbox.Command, io.Writer) (sandbox.Process, error) {
	return nil, errors.ErrUnsupported
}
func (*machine) ReadDir(context.Context, string) ([]fs.DirEntry, error) {
	return nil, errors.ErrUnsupported
}
func (*machine) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return errors.ErrUnsupported
}
func (*machine) Terminal(context.Context, sandbox.TerminalSpec) (sandbox.Terminal, error) {
	return nil, errors.ErrUnsupported
}
func (*machine) Close() error { return nil }

type box struct{ sandbox.Box }

func (*box) Folder(context.Context, string) (string, error) { return "", errors.ErrUnsupported }
func (*box) CheckWrite([]string, string) error              { return errors.ErrUnsupported }
func (*box) MakeDir(context.Context, string) error          { return errors.ErrUnsupported }
func (*box) Move(context.Context, string, string) error     { return errors.ErrUnsupported }
func (*box) Trash(context.Context, string) error            { return errors.ErrUnsupported }
