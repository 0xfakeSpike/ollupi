package main

import (
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/sandbox/endpoints"
)

func TestServeReadsRoleSpecificSandboxEndpoints(t *testing.T) {
	for _, key := range []string{"SANDBOX_API_URL", "SANDBOX_API_KEY", "OLLUPI_MAC_SANDBOX_URL",
		"OLLUPI_MAC_SANDBOX_TOKEN", "OLLUPI_MAC_SANDBOX_MODE", "OLLUPI_MAC_SANDBOX_DESKTOP"} {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	settings, err := endpoints.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	remoteMac := endpoints.Endpoint{Driver: endpoints.MacWorkspace, URL: "https://mac-mini.lan:59191", Token: strings.Repeat("a", 64)}
	localMac := endpoints.Endpoint{Driver: endpoints.Desktop, URL: "http://127.0.0.1:59191", Token: strings.Repeat("b", 64)}
	for id, endpoint := range map[string]endpoints.Endpoint{
		endpoints.Cloudflare: {Driver: endpoints.Cloudflare, URL: "https://sandbox.example.com", Token: "fixture-token"},
		endpoints.Mac:        remoteMac,
		endpoints.Desktop:    localMac,
	} {
		if err := settings.Put(id, endpoint); err != nil {
			t.Fatal(err)
		}
	}
	settings.Close()

	var nas options
	if err := configureSandboxes(home, "", "/workspace", &nas); err != nil {
		t.Fatal(err)
	}
	address, ok := nas.sandboxes["mac"].(interface{ Endpoint() string })
	if !ok || address.Endpoint() != remoteMac.URL || nas.legacyMacAddress != "" || nas.legacyMacToken != "" {
		t.Fatal("standalone startup did not select the remote Mac endpoint")
	}
	if nas.sandboxes["cloudflare"] == nil {
		t.Fatal("standalone startup did not register the Cloudflare provider")
	}

	t.Setenv("OLLUPI_MAC_SANDBOX_DESKTOP", "1")
	var desktop options
	if err := configureSandboxes(home, "", "/workspace", &desktop); err != nil {
		t.Fatal(err)
	}
	if desktop.legacyMacAddress != localMac.URL || desktop.legacyMacToken != localMac.Token ||
		desktop.sandboxes["mac"] != nil || desktop.sandboxes["cloudflare"] == nil {
		t.Fatal("Desktop startup did not select the managed Mac and Cloudflare endpoints")
	}
}

func TestServePersistsExplicitBridgeEndpoint(t *testing.T) {
	t.Setenv("OLLUPI_MAC_SANDBOX_DESKTOP", "")
	t.Setenv("OLLUPI_MAC_SANDBOX_URL", "")
	t.Setenv("SANDBOX_API_URL", "https://sandbox.example.com")
	t.Setenv("SANDBOX_API_KEY", "fixture-token")
	home := t.TempDir()

	var first options
	if err := configureSandboxes(home, "", "/workspace", &first); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SANDBOX_API_URL", "")
	t.Setenv("SANDBOX_API_KEY", "")
	var restarted options
	if err := configureSandboxes(home, "", "/workspace", &restarted); err != nil || restarted.sandboxes["cloudflare"] == nil {
		t.Fatalf("the saved bridge was not loaded after restart: %v", err)
	}
}
