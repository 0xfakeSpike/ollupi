package endpoints

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxSettingsMigrateCloudflareOnce(t *testing.T) {
	home := t.TempDir()
	store, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dir := filepath.Join(home, "data")
	if info, err := os.Stat(filepath.Join(dir, "sandbox-settings.sqlite")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sandbox settings are not private: %v", err)
	}
	file := filepath.Join(dir, "cloudflare-sandbox.json")
	write := func(url, token string) {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"url": url, "token": token})
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := Endpoint{Driver: Cloudflare, URL: "https://sandbox.example.com", Token: "fixture-token"}
	write(want.URL+"/", want.Token)
	for attempt := 0; attempt < 2; attempt++ {
		if err := store.MigrateCloudflare(home); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Get(Cloudflare); err != nil || got != want {
			t.Fatalf("unexpected Cloudflare settings after attempt %d: %v", attempt, err)
		}
		if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the old configuration still exists: %v", err)
		}
		// A stale source must not replace a credential already in SQLite.
		if attempt == 0 {
			write("https://old.example.com", "stale-token")
		}
	}
}

func TestInvalidCloudflareSourceIsKept(t *testing.T) {
	home := t.TempDir()
	store, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	file := filepath.Join(home, "data", "cloudflare-sandbox.json")
	if err := os.WriteFile(file, []byte(`{"url":"https://sandbox.example.com?key=fixture-token","token":"fixture-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateCloudflare(home); err == nil {
		t.Fatal("invalid bridge URL was migrated")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("the original configuration was removed")
	}
	if e, err := store.Get(Cloudflare); err != nil || e != (Endpoint{}) {
		t.Fatal("an endpoint was stored for the invalid configuration")
	}
}
