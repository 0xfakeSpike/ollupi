package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/cloudflare"
	"github.com/0xfakeSpike/ollupi/sandbox/endpoints"
	"github.com/0xfakeSpike/ollupi/sandbox/macrunner"
)

func configureSandboxes(home, cloudflareURL, cloudflareRoot string, opts *options) error {
	store, err := endpoints.Open(home)
	if err != nil {
		return err
	}
	defer store.Close()
	opts.sandboxes = make(map[string]sandbox.Provider)

	bridge := endpoints.Endpoint{
		Driver: endpoints.Cloudflare,
		URL:    firstOf(cloudflareURL, os.Getenv("SANDBOX_API_URL")),
		Token:  os.Getenv("SANDBOX_API_KEY"),
	}
	var savedRoot string
	if bridge.URL == "" {
		if err := store.MigrateCloudflare(home); err != nil {
			return fmt.Errorf("migrate Cloudflare sandbox settings: %w", err)
		}
	} else if cloudflareRoot == "" {
		saved, err := store.Get(endpoints.Cloudflare)
		if err != nil {
			return err
		}
		savedRoot = saved.RootPath
	}
	if err := configureEndpoint(store, endpoints.Cloudflare, bridge, true, func(e endpoints.Endpoint) error {
		if e.Driver != endpoints.Cloudflare {
			return errors.New("expected the Cloudflare driver")
		}
		p, err := cloudflare.New(cloudflare.Config{BaseURL: e.URL, APIKey: e.Token, Root: firstOf(cloudflareRoot, e.RootPath, savedRoot)})
		if err == nil {
			opts.sandboxes[endpoints.Cloudflare] = p
		}
		return err
	}); err != nil {
		return err
	}
	if bridge.URL != "" {
		if err := store.MigrateCloudflare(home); err != nil {
			return fmt.Errorf("migrate Cloudflare sandbox settings: %w", err)
		}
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
			if err == nil {
				opts.sandboxes[endpoints.Mac] = p
				if root := os.Getenv("OLLUPI_MAC_SANDBOX_ROOT_PATH"); mac.URL != "" && root != "" {
					opts.sandboxes[endpoints.Mac] = describedMacWorkspace{Workspace: p, rootPath: root}
				}
			}
			return err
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

// The launcher can describe the root it configured on its runner. Independent
// runners know their own root and need no directory configuration on Ollupi.
type describedMacWorkspace struct {
	*macrunner.Workspace
	rootPath string
}

func (p describedMacWorkspace) RootPath() string { return p.rootPath }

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
