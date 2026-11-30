// Package server puts one ollupi server together: ollupi's own host (the
// store, the models, the flows that run turns, learn memory and send
// scheduled tasks, the app and its gateway, its tools) with the sandbox
// providers that conversations can run in, the profile it starts with,
// and Serve to run it. The desktop's backend and a standalone `ollupi serve`
// differ only in what they pass here: the browser's tools, sandbox
// providers, and the profile and skills a new deployment starts with.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/auth"
	"github.com/0xfakeSpike/ollupi/gateway"
	ollupi "github.com/0xfakeSpike/ollupi/host"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/skill"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/tool/kit"
	"golang.org/x/sync/errgroup"
)

// Profile is the profile a new store starts with.
type Profile struct {
	// ID names it: the part of every token after its dot.
	ID string
	// Name is what people see it by; empty leaves it unnamed.
	Name string
}

// Config is what a server is built from.
type Config struct {
	// Home is the server's folder, used for data when DataHome is empty.
	Home string
	// DataHome holds the store and the attachments; empty means Home.
	DataHome string
	// Name is what the server calls itself, to the agent and to MCP servers.
	Name string
	// Token is the gateway's secret: a connection's token is it, a dot and
	// the profile the connection acts as.
	Token string
	// OperatorToken is the operator's secret, given the same way: a
	// connection with it acts as the profile and as the deployment's
	// operator.
	OperatorToken string
	// AllowedOrigins are WebSocket origin patterns beyond loopback, e.g. the
	// packaged renderer's app://ollupi.
	AllowedOrigins []string
	// AllowedHosts are Host header names beyond localhost, e.g. behind a
	// reverse proxy that keeps the public name.
	AllowedHosts []string
	// Tools are the deployment's own tool providers, as the app's browser.
	Tools []kit.Provider
	// Sandboxes are the other providers a profile's environments can be
	// of, by provider ID.
	// Each environment is a sandbox of exactly one, and a profile may have
	// environments of several: switching environment switches the sandbox.
	Sandboxes map[string]sandbox.Provider
	// Sandbox is the default provider for a new profile. A single provider
	// is selected automatically.
	Sandbox string
	// First is the profile a store without one starts with.
	First Profile
	// StarterSkills, when set, gives every new profile its first skills.
	StarterSkills func() ([]skill.Package, error)
}

// Server is a built backend and the gateway that serves it.
type Server struct {
	*ollupi.Host
	authenticate auth.Authenticate
}

// New builds the server within ctx, which the users' MCP servers run in. It
// does not listen or run anything.
func New(ctx context.Context, cfg Config) (_ *Server, err error) {
	if strings.TrimSpace(cfg.First.ID) == "" {
		return nil, errors.New("server: the first profile's id is required")
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = Name
	}
	dataHome := cfg.DataHome
	if dataHome == "" {
		dataHome = cfg.Home
	}

	// The store is the host's, made below; a call reaches these only once it
	// is.
	var st store.Store
	var users *app.App
	authenticate := auth.Profiles(cfg.Token, cfg.OperatorToken, func(ctx context.Context) []string { return Profiles(ctx, st) })
	var welcome func(context.Context, string) error
	if cfg.StarterSkills != nil {
		welcome = func(ctx context.Context, user string) error {
			return giveStarterSkills(ctx, users, cfg.StarterSkills, user)
		}
	}

	sandboxID := cfg.Sandbox
	sandboxes := make(map[string]sandbox.Provider, len(cfg.Sandboxes))
	for id, p := range cfg.Sandboxes {
		if p == nil {
			return nil, fmt.Errorf("server: sandbox %q has no provider", id)
		}
		sandboxes[id] = p
	}
	if sandboxID == "" && len(sandboxes) == 1 {
		for id := range sandboxes {
			sandboxID = id
		}
	}
	if sandboxID == "" {
		return nil, errors.New("server: configure an external sandbox and select the default with --default-sandbox if more than one is offered")
	}
	if _, ok := sandboxes[sandboxID]; !ok {
		return nil, fmt.Errorf("server: the first sandbox %q is not one this server offers", sandboxID)
	}

	h, err := ollupi.New(ctx, ollupi.Config{
		Home:  dataHome,
		Name:  cfg.Name,
		Tools: cfg.Tools,
		// The app's Super Agent is ollupi's hub: the user's one hub
		// workspace hands work out to the project workspaces.
		Hub:       sandboxID != "mac",
		Sandboxes: sandboxes,
		Sandbox:   sandboxID,
		Gateway: &gateway.Options{
			Authenticate: authenticate,
			// A user the operator makes starts with the deployment's skills.
			Welcome:        welcome,
			AllowedOrigins: cfg.AllowedOrigins,
			AllowedHosts:   cfg.AllowedHosts,
		},
	})
	if err != nil {
		return nil, err
	}
	st, users = h.Store, h.App
	s := &Server{Host: h, authenticate: authenticate}
	if err := s.firstProfile(ctx, cfg); err != nil {
		h.Close()
		return nil, err
	}
	return s, nil
}

// Authenticate names the identity a connection's token acts as. It does not
// make profiles: a token names one the store holds.
func (s *Server) Authenticate(ctx context.Context, token string) (auth.Identity, error) {
	if s.Host == nil {
		return auth.Identity{}, auth.ErrUnknownToken
	}
	return s.authenticate(ctx, token)
}

// Profiles are the users of the store, by id.
func (s *Server) Profiles(ctx context.Context) []string { return Profiles(ctx, s.Host.Store) }

// Serve serves the gateway on ln and runs ollupi's flows until ctx ends or
// one of them fails, then releases the store.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	defer func() {
		if err := s.Host.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "server: not closed:", err)
		}
	}()
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.Host.Run(ctx) })
	g.Go(func() error { return s.Host.Gateway.Serve(ctx, ln) })
	// Each profile's MCP servers connect and list their tools now rather
	// than in the first turn; one that cannot is skipped, and mcpServer/list
	// says why.
	for _, user := range Profiles(ctx, s.Host.Store) {
		g.Go(func() error {
			s.Host.Users.Tools(ctx, user)
			return nil
		})
	}
	return g.Wait()
}

// firstProfile makes a store without users its first, as cfg says.
func (s *Server) firstProfile(ctx context.Context, cfg Config) error {
	if len(Profiles(ctx, s.Host.Store)) > 0 {
		return nil
	}
	if err := s.Host.App.EnsureUser(ctx, cfg.First.ID); err != nil {
		return err
	}
	if cfg.First.Name != "" {
		if _, err := s.Host.App.RenameUser(ctx, cfg.First.ID, cfg.First.Name); err != nil {
			return err
		}
	}
	if cfg.StarterSkills != nil {
		return giveStarterSkills(ctx, s.Host.App, cfg.StarterSkills, cfg.First.ID)
	}
	return nil
}

// giveStarterSkills gives a profile the skills the deployment starts it with.
func giveStarterSkills(ctx context.Context, users *app.App, starter func() ([]skill.Package, error), profile string) error {
	pkgs, err := starter()
	if err != nil {
		return err
	}
	for _, p := range pkgs {
		if _, err := users.SetSkill(ctx, profile, p); err != nil {
			return err
		}
	}
	return nil
}

// Name is what a server calls itself, to the agent and to MCP servers.
const Name = "ollupi"

// Profiles lists the users the store holds.
func Profiles(ctx context.Context, st store.Store) []string {
	if st == nil {
		return nil
	}
	var users []string
	_ = st.Read(ctx, func(r store.Reader) error {
		var err error
		users, err = r.Users()
		return err
	})
	return users
}
