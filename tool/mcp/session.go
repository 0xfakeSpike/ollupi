package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ollupi/ollupi/account"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

type Session struct {
	name    string
	title   string
	timeout time.Duration
	sess    *mcp.ClientSession
	tools   map[string]*mcp.Tool
	specs   []kit.Spec
	skipped []string
	stderr  *tail

	mu   sync.Mutex
	down error
}

func connect(ctx, running context.Context, client *mcp.Client, box sandbox.Box, s account.MCPServer) (*Session, error) {
	out := &Session{name: s.Name, timeout: defaultCallTimeout, tools: map[string]*mcp.Tool{}}
	var transport mcp.Transport
	if s.Command != "" {
		cwd := box.Roots()[0]
		program, err := box.Executable(ctx, s.Command, cwd)
		if err != nil {
			return nil, err
		}
		out.stderr = &tail{}
		// A server is the user's own program: it runs with their full access
		// where the sandbox can give it, as it would outside ollupi.
		process, err := box.Start(running, sandbox.Command{Program: program, Args: s.Args, Cwd: cwd, Env: s.Env, FullAccess: box.CanEscalate()}, out.stderr)
		if err != nil {
			return nil, err
		}
		defer func() {
			if out.sess == nil {
				process.Close()
			}
		}()
		transport = &mcp.IOTransport{Reader: newStdioMessages(process), Writer: process}
	} else {
		endpoint, err := url.Parse(s.URL)
		if err != nil {
			return nil, fmt.Errorf("mcp: url: %w", err)
		}
		httpClient := &http.Client{Transport: serverTransport{base: box.Transport(), host: endpoint.Host, headers: s.Headers}}
		transport = &mcp.StreamableClientTransport{Endpoint: s.URL, HTTPClient: httpClient}
	}
	sess, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, out.withStderr(err)
	}
	out.sess = sess
	if info := sess.InitializeResult().ServerInfo; info != nil {
		out.title = info.Name
	}
	for t, err := range sess.Tools(ctx, nil) {
		if err != nil {
			sess.Close()
			return nil, out.withStderr(fmt.Errorf("list tools: %w", err))
		}
		name := s.Name + policy.ProviderSeparator + t.Name
		_, isObject := t.InputSchema.(map[string]any)
		_, taken := out.tools[name]
		_, err := kit.ResolveSchema(t.InputSchema)
		if !toolName.MatchString(name) || taken || !isObject || err != nil {
			out.skipped = append(out.skipped, t.Name)
			continue
		}
		out.tools[name] = t
		out.specs = append(out.specs, toSpec(name, t))
	}
	go func() {
		err := sess.Wait()
		out.mu.Lock()
		if err == nil {
			err = errors.New("closed by the server")
		}
		out.down = out.withStderr(fmt.Errorf("disconnected: %w", err))
		out.mu.Unlock()
	}()
	return out, nil
}

func (s *Session) withStderr(err error) error {
	if s.stderr == nil {
		return err
	}
	if text := s.stderr.String(); text != "" {
		return fmt.Errorf("%w; stderr: %s", err, text)
	}
	return err
}

func (s *Session) Name() (string, string) {
	if s.title != "" && s.title != s.name {
		return s.name, fmt.Sprintf("Tools from the MCP server %q (%s).", s.name, s.title)
	}
	return s.name, fmt.Sprintf("Tools from the MCP server %q.", s.name)
}

func (s *Session) Tools(context.Context) ([]kit.Spec, error) {
	return s.specs, nil
}

func toSpec(name string, t *mcp.Tool) kit.Spec {
	spec := kit.Spec{Name: name, Description: t.Description, InputSchema: t.InputSchema}
	if t.Annotations != nil {
		spec.Annotations = tool.Annotations{
			Title:           t.Annotations.Title,
			DestructiveHint: t.Annotations.DestructiveHint,
			IdempotentHint:  t.Annotations.IdempotentHint,
		}
	}
	return spec
}

const metaCaller = "ollupi/caller"

type caller struct {
	ThreadID    string `json:"threadId"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Subagent    bool   `json:"subagent,omitempty"`
}

func (s *Session) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	t := s.tools[c.Tool]
	params := &mcp.CallToolParams{Name: t.Name, Arguments: c.Arguments}
	if c.Thread != "" {
		params.Meta = mcp.Meta{metaCaller: caller{ThreadID: c.Thread, WorkspaceID: c.Workspace, Subagent: c.Subagent}}
	}
	call, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	res, err := s.sess.CallTool(call, params)
	if err != nil {
		if call.Err() != nil && ctx.Err() == nil {
			return kit.Result{}, fmt.Errorf("mcp: %q did not answer within %s; the call may still have taken effect, so check before repeating it", s.name, s.timeout)
		}
		return kit.Result{}, err
	}
	return callResult(res)
}

func callResult(res *mcp.CallToolResult) (kit.Result, error) {
	text := joinTextContent(res.Content)
	if res.IsError {
		msg := text
		if msg == "" && res.StructuredContent != nil {
			data, _ := json.Marshal(res.StructuredContent)
			msg = string(data)
		}
		if msg == "" {
			msg = "tool error"
		}
		return kit.Result{Output: msg}, errors.New(msg)
	}
	if res.StructuredContent == nil {
		return kit.Result{Output: text}, nil
	}
	// Servers often repeat the structured payload as JSON for compatibility.
	// Keep independent notes (including warnings) without duplicating that echo.
	if text != "" && !echoesJSON(text, res.StructuredContent) {
		return kit.Result{Output: map[string]any{"structuredContent": res.StructuredContent, "content": text}}, nil
	}
	return kit.Result{Output: res.StructuredContent}, nil
}

func echoesJSON(text string, value any) bool {
	if !json.Valid([]byte(text)) {
		return false
	}
	var parsed any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if dec.Decode(&parsed) != nil {
		return false
	}
	actual, _ := json.Marshal(parsed)
	expected, err := json.Marshal(value)
	return err == nil && string(actual) == string(expected)
}

func joinTextContent(content []mcp.Content) string {
	var parts []string
	for _, c := range content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, fmt.Sprintf("[image: %s, %d bytes, not shown]", c.MIMEType, len(c.Data)))
		case *mcp.AudioContent:
			parts = append(parts, fmt.Sprintf("[audio: %s, %d bytes, not shown]", c.MIMEType, len(c.Data)))
		case *mcp.ResourceLink:
			parts = append(parts, fmt.Sprintf("[resource: %s %s]", c.Name, c.URI))
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else if c.Resource != nil {
				parts = append(parts, fmt.Sprintf("[resource: %s, %s, %d bytes, not shown]", c.Resource.URI, c.Resource.MIMEType, len(c.Resource.Blob)))
			}
		default:
			parts = append(parts, fmt.Sprintf("[%T, not shown]", c))
		}
	}
	return strings.Join(parts, "\n")
}

type serverTransport struct {
	base    http.RoundTripper
	host    string
	headers map[string]string
}

func (t serverTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, cancel := r.Context(), context.CancelFunc(func() {})
	if r.Method == http.MethodDelete {
		ctx, cancel = context.WithTimeout(ctx, closeTimeout)
	}
	r = r.Clone(ctx)
	if strings.EqualFold(r.URL.Host, t.host) {
		for k, v := range t.headers {
			r.Header.Set(k, v)
		}
	}
	res, err := t.base.RoundTrip(r)
	if err != nil {
		cancel()
		return nil, err
	}
	res.Body = cancelOnClose{ReadCloser: limitBody(res), cancel: cancel}
	return res, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnClose) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailBytes = 2048

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - tailBytes; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
