package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/cloudflare"
	"github.com/0xfakeSpike/ollupi/sandbox/endpoints"
	"github.com/0xfakeSpike/ollupi/sandbox/macrunner"
	"github.com/0xfakeSpike/ollupi/sandbox/workspacerunner"
)

func configureSandboxes(home, cloudflareRoot string, opts *options) error {
	store, err := endpoints.Open(home)
	if err != nil {
		return err
	}
	defer store.Close()
	opts.sandboxes = make(map[string]sandbox.Provider)

	if err := store.MigrateCloudflare(home); err != nil {
		return fmt.Errorf("migrate Cloudflare sandbox settings: %w", err)
	}
	if err := configureEndpoint(store, endpoints.Cloudflare, endpoints.Endpoint{}, false, func(e endpoints.Endpoint) error {
		if e.Driver != endpoints.Cloudflare {
			return errors.New("expected the Cloudflare driver")
		}
		p, err := cloudflare.New(cloudflare.Config{BaseURL: e.URL, APIKey: e.Token, Root: firstOf(cloudflareRoot, e.RootPath)})
		if err == nil {
			opts.sandboxes[endpoints.Cloudflare] = p
		}
		return err
	}); err != nil {
		return err
	}

	// A Linux endpoint owns one private task directory. Never persist its
	// short-lived credentials or let a different profile claim it on restart.
	address, token := strings.TrimSpace(os.Getenv("OLLUPI_LINUX_SANDBOX_URL")), os.Getenv("OLLUPI_LINUX_SANDBOX_TOKEN")
	if address != "" || token != "" {
		client, err := workspacerunner.New(address, token, "Linux Sandbox")
		if err != nil {
			return fmt.Errorf("sandbox endpoint linux: %w", err)
		}
		user := firstOf(strings.TrimSpace(os.Getenv("OLLUPI_LINUX_SANDBOX_USER")), "admin")
		opts.sandboxes[endpoints.Linux] = linuxWorkspace{Workspace: client, user: user}
	}

	mac := endpoints.Endpoint{URL: strings.TrimSpace(os.Getenv("OLLUPI_MAC_SANDBOX_URL")), Token: os.Getenv("OLLUPI_MAC_SANDBOX_TOKEN")}
	mac.Driver = endpoints.MacJobs
	if os.Getenv("OLLUPI_MAC_SANDBOX_MODE") == "workspace" {
		mac.Driver = endpoints.MacWorkspace
	}
	rememberMac := os.Getenv("OLLUPI_MAC_SANDBOX_EPHEMERAL") != "1"
	if err := configureEndpoint(store, endpoints.Mac, mac, rememberMac, func(e endpoints.Endpoint) error {
		switch e.Driver {
		case endpoints.MacWorkspace:
			p, err := macrunner.NewWorkspace(e.URL, e.Token)
			if err != nil {
				return err
			}
			opts.sandboxes[endpoints.Mac] = p
			if root := os.Getenv("OLLUPI_MAC_SANDBOX_ROOT_PATH"); mac.URL != "" && root != "" {
				address, _ := url.Parse(p.Endpoint()) // NewWorkspace validated the endpoint.
				loopback := address.Hostname() == "127.0.0.1" || address.Hostname() == "::1"
				opts.sandboxes[endpoints.Mac] = describedMacWorkspace{
					Workspace: p, rootPath: root,
					localFolders: loopback && os.Getenv("OLLUPI_MAC_SANDBOX_LOCAL_FOLDERS") == "1",
				}
			}
			return nil
		case endpoints.MacJobs:
			p, err := macrunner.New(e.URL, e.Token)
			if err == nil {
				opts.sandboxes[endpoints.Mac] = p
			}
			return err
		default:
			return errors.New("expected a Mac runner driver")
		}
	}); err != nil {
		return err
	}
	return nil
}

type linuxWorkspace struct {
	*workspacerunner.Workspace
	user string
}

func (p linuxWorkspace) Open(ctx context.Context, env sandbox.Env) (sandbox.Box, error) {
	if env.User != p.user || env.ID == "" {
		return nil, os.ErrPermission
	}
	return p.Workspace.Open(ctx, env)
}

// The launcher can describe the root it configured on its runner. Independent
// runners know their own root and need no directory configuration on Ollupi.
type describedMacWorkspace struct {
	*macrunner.Workspace
	rootPath     string
	localFolders bool
}

func (p describedMacWorkspace) LocalFolders() bool { return p.localFolders }

func (p describedMacWorkspace) RootPath() string { return p.rootPath }

func (p describedMacWorkspace) EnvironmentRoot(env sandbox.Env) string {
	if !filepath.IsAbs(p.rootPath) {
		return p.Workspace.EnvironmentRoot(env)
	}
	for _, part := range []string{env.User, env.ID} {
		if !filepath.IsLocal(part) || filepath.Base(part) != part || part == "." {
			return ""
		}
	}
	return filepath.Join(p.rootPath, env.User, env.ID)
}

// Startup without an explicit endpoint uses the saved connection. Persistent
// overrides replace the saved connection; ephemeral overrides last one run.
func configureEndpoint(store *endpoints.Store, id string, explicit endpoints.Endpoint, remember bool, register func(endpoints.Endpoint) error) error {
	e := explicit
	if explicit.URL == "" {
		var err error
		e, err = store.Get(id)
		if err != nil {
			return err
		}
		if e == (endpoints.Endpoint{}) {
			return nil
		}
	}
	if err := register(e); err != nil {
		return fmt.Errorf("sandbox endpoint %s: %w", id, err)
	}
	if explicit.URL != "" && remember {
		return store.Put(id, explicit)
	}
	return nil
}
