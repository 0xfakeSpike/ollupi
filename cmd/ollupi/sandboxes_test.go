package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/endpoints"
)

func TestServeUsesTheSameWorkspaceProviderForMacEndpoints(t *testing.T) {
	for _, key := range []string{"OLLUPI_MAC_SANDBOX_URL",
		"OLLUPI_MAC_SANDBOX_TOKEN", "OLLUPI_MAC_SANDBOX_MODE", "OLLUPI_MAC_SANDBOX_EPHEMERAL", "OLLUPI_MAC_SANDBOX_ROOT_PATH", "OLLUPI_MAC_SANDBOX_LOCAL_FOLDERS"} {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	settings, err := endpoints.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	remoteMac := endpoints.Endpoint{Driver: endpoints.MacWorkspace, URL: "https://mac-mini.lan:59191", Token: strings.Repeat("a", 64)}
	localMac := endpoints.Endpoint{Driver: endpoints.MacWorkspace, URL: "http://127.0.0.1:59191", Token: strings.Repeat("b", 64)}
	for id, endpoint := range map[string]endpoints.Endpoint{
		endpoints.Cloudflare: {Driver: endpoints.Cloudflare, URL: "https://sandbox.example.com", Token: "fixture-token"},
		endpoints.Mac:        remoteMac,
	} {
		if err := settings.Put(id, endpoint); err != nil {
			t.Fatal(err)
		}
	}
	settings.Close()

	var nas options
	const cloudRoot = "/workspace/projects"
	if err := configureSandboxes(home, cloudRoot, &nas); err != nil {
		t.Fatal(err)
	}
	address, ok := nas.sandboxes["mac"].(interface{ Endpoint() string })
	if !ok || address.Endpoint() != remoteMac.URL {
		t.Fatal("startup did not select the saved Mac endpoint")
	}
	if _, ok := nas.sandboxes["mac"].(interface{ RootPath() string }); ok {
		t.Fatal("an independent Mac runner's root cannot be inferred")
	}
	cloud, ok := nas.sandboxes["cloudflare"].(interface{ RootPath() string })
	if !ok || cloud.RootPath() != cloudRoot {
		t.Fatal("standalone startup did not expose the configured Cloudflare root")
	}

	t.Setenv("OLLUPI_MAC_SANDBOX_URL", localMac.URL)
	t.Setenv("OLLUPI_MAC_SANDBOX_TOKEN", localMac.Token)
	t.Setenv("OLLUPI_MAC_SANDBOX_MODE", "workspace")
	t.Setenv("OLLUPI_MAC_SANDBOX_EPHEMERAL", "1")
	t.Setenv("OLLUPI_MAC_SANDBOX_LOCAL_FOLDERS", "1")
	const localRoot = "/Volumes/dev/sandbox"
	t.Setenv("OLLUPI_MAC_SANDBOX_ROOT_PATH", localRoot)
	var desktop options
	if err := configureSandboxes(home, "/workspace", &desktop); err != nil {
		t.Fatal(err)
	}
	local, ok := desktop.sandboxes["mac"].(interface {
		Endpoint() string
		RootPath() string
		LocalFolders() bool
		EnvironmentRoot(sandbox.Env) string
	})
	if !ok || !local.LocalFolders() || local.Endpoint() != localMac.URL || local.RootPath() != localRoot || desktop.sandboxes["cloudflare"] == nil {
		t.Fatal("startup did not select the ephemeral Mac and saved Cloudflare endpoints")
	}
	if root := local.EnvironmentRoot(sandbox.Env{User: "u", ID: "e"}); root != localRoot+"/u/e" {
		t.Fatalf("Mac environment root = %q", root)
	}
	t.Setenv("OLLUPI_MAC_SANDBOX_URL", remoteMac.URL)
	var remote options
	if err := configureSandboxes(home, "/workspace", &remote); err != nil {
		t.Fatal(err)
	}
	if remote.sandboxes["mac"].(interface{ LocalFolders() bool }).LocalFolders() {
		t.Fatal("a remote runner offered folders from this computer")
	}
	for _, opts := range []options{nas, desktop} {
		if len(opts.sandboxes) != 2 {
			t.Fatalf("expected two configured providers, got %d", len(opts.sandboxes))
		}
	}
	settings, err = endpoints.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if saved, err := settings.Get(endpoints.Mac); err != nil || saved != remoteMac {
		t.Fatalf("ephemeral startup changed the saved Mac settings: %v", err)
	}
}

func TestServeIgnoresCloudflareEnvironmentVariables(t *testing.T) {
	t.Setenv("OLLUPI_MAC_SANDBOX_URL", "")
	t.Setenv("SANDBOX_API_URL", "https://sandbox.example.com")
	t.Setenv("SANDBOX_API_KEY", "fixture-token")
	home := t.TempDir()

	var first options
	if err := configureSandboxes(home, "", &first); err != nil {
		t.Fatal(err)
	}
	if first.sandboxes[endpoints.Cloudflare] != nil {
		t.Fatal("startup registered Cloudflare from obsolete environment variables")
	}
	settings, err := endpoints.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if got, err := settings.Get(endpoints.Cloudflare); err != nil || got != (endpoints.Endpoint{}) {
		t.Fatal("startup persisted Cloudflare from obsolete environment variables")
	}
	saved := endpoints.Endpoint{Driver: endpoints.Cloudflare, URL: "https://saved.example.com", Token: "saved-token"}
	if err := settings.Put(endpoints.Cloudflare, saved); err != nil {
		t.Fatal(err)
	}
	var restarted options
	if err := configureSandboxes(home, "", &restarted); err != nil {
		t.Fatal(err)
	}
	p, ok := restarted.sandboxes[endpoints.Cloudflare].(interface{ Endpoint() string })
	if !ok || p.Endpoint() != saved.URL {
		t.Fatal("startup did not use the saved Cloudflare bridge")
	}
	if got, err := settings.Get(endpoints.Cloudflare); err != nil || got != saved {
		t.Fatal("startup modified the saved Cloudflare bridge")
	}
}

func TestServeLoadsSavedCloudflareRootWithFlagOverride(t *testing.T) {
	t.Setenv("OLLUPI_MAC_SANDBOX_URL", "")
	home := t.TempDir()
	settings, err := endpoints.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	const address, savedRoot = "https://sandbox.example.com", "/workspace/saved"
	err = settings.Put(endpoints.Cloudflare, endpoints.Endpoint{
		Driver: endpoints.Cloudflare, URL: address, Token: "fixture", RootPath: savedRoot,
	})
	settings.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ flag, want string }{
		{"", savedRoot},
		{"/workspace/override", "/workspace/override"},
		{"", savedRoot},
	} {
		var o options
		if err := configureSandboxes(home, tc.flag, &o); err != nil {
			t.Fatal(err)
		}
		if p := o.sandboxes[endpoints.Cloudflare].(interface{ RootPath() string }); p.RootPath() != tc.want {
			t.Errorf("flag %q gave root %q, want %q", tc.flag, p.RootPath(), tc.want)
		}
	}
}

func TestServeLinuxSingleWorkspace(t *testing.T) {
	t.Setenv("OLLUPI_MAC_SANDBOX_URL", "")
	t.Setenv("OLLUPI_LINUX_SANDBOX_USER", "owner")
	t.Setenv("OLLUPI_LINUX_SANDBOX_TOKEN", strings.Repeat("a", 64))
	home := t.TempDir()
	var opts options
	t.Setenv("OLLUPI_LINUX_SANDBOX_URL", "http://example.invalid")
	if err := configureSandboxes(home, "", &opts); err == nil {
		t.Fatal("accepted plain HTTP off loopback")
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("a", 64) {
			t.Error("missing token")
		}
		switch r.URL.Path {
		case "/v1/workspaces/open":
			io.WriteString(w, `{"Roots":["/app"],"Summary":"Linux task sandbox"}`)
		case "/v1/workspaces/close":
			io.WriteString(w, "null")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer web.Close()
	t.Setenv("OLLUPI_LINUX_SANDBOX_URL", web.URL)
	if err := configureSandboxes(home, "", &opts); err != nil {
		t.Fatal(err)
	}
	p := opts.sandboxes["linux"]
	if p == nil || p.Name() != "Linux Sandbox" {
		t.Fatal("missing Linux provider")
	}
	if _, err := p.Open(t.Context(), sandbox.Env{User: "other", ID: "e"}); !errors.Is(err, os.ErrPermission) {
		t.Fatal("profile restriction", err)
	}
	b, err := p.Open(t.Context(), sandbox.Env{User: "owner", ID: "e"})
	if err != nil {
		t.Fatal(err)
	}
	if b.CanEscalate() || b.Roots()[0] != "/app" {
		t.Error("unexpected capabilities")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OLLUPI_LINUX_SANDBOX_URL", "")
	t.Setenv("OLLUPI_LINUX_SANDBOX_TOKEN", "")
	if err := configureSandboxes(home, "", &opts); err != nil || opts.sandboxes["linux"] != nil {
		t.Fatal("reused a one-task credential", err)
	}
}
