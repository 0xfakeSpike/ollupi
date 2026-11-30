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
	if bridge.URL == "" {
		if err := store.MigrateCloudflare(home); err != nil {
			return fmt.Errorf("migrate Cloudflare sandbox settings: %w", err)
		}
	}
	if err := configureEndpoint(store, endpoints.Cloudflare, bridge, func(e endpoints.Endpoint) error {
		if e.Driver != endpoints.Cloudflare {
			return errors.New("expected the Cloudflare driver")
		}
		p, err := cloudflare.New(cloudflare.Config{BaseURL: e.URL, APIKey: e.Token, Root: cloudflareRoot})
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
	if os.Getenv("OLLUPI_MAC_SANDBOX_DESKTOP") == "1" {
		mac.Driver = endpoints.Desktop
		if err := configureEndpoint(store, endpoints.Desktop, mac, func(e endpoints.Endpoint) error {
			if e.Driver != endpoints.Desktop {
				return errors.New("expected the Desktop Mac driver")
			}
			if _, err := macrunner.NewDesktop(e.URL, e.Token); err != nil {
				return err
			}
			opts.legacyMacAddress, opts.legacyMacToken = e.URL, e.Token
			return nil
		}); err != nil {
			return err
		}
		if opts.legacyMacAddress == "" {
			return errors.New("the Desktop Mac sandbox endpoint has not been saved")
		}
		return nil
	}

	mac.Driver = endpoints.MacJobs
	if os.Getenv("OLLUPI_MAC_SANDBOX_MODE") == "workspace" {
		mac.Driver = endpoints.MacWorkspace
	}
	return configureEndpoint(store, endpoints.Mac, mac, func(e endpoints.Endpoint) error {
		switch e.Driver {
		case endpoints.MacWorkspace:
			p, err := macrunner.NewWorkspace(e.URL, e.Token)
			if err == nil {
				opts.sandboxes[endpoints.Mac] = p
			}
			return err
		case endpoints.MacJobs:
			p, err := macrunner.New(e.URL, e.Token)
			if err == nil {
				opts.sandboxes[endpoints.Mac] = p
			}
			return err
		default:
			return errors.New("expected a standalone Mac driver")
		}
	})
}

// An explicit configuration replaces this deployment's stored endpoint.
// Startup without overrides uses the database row.
func configureEndpoint(store *endpoints.Store, id string, explicit endpoints.Endpoint, register func(endpoints.Endpoint) error) error {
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
	if explicit.URL != "" {
		return store.Put(id, explicit)
	}
	return nil
}
