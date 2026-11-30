package endpoints

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyEndpointTableKeepsSavedConnectionsAndRoot(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sandbox-settings.sqlite")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE sandbox_endpoints (id TEXT PRIMARY KEY, driver TEXT NOT NULL, url TEXT NOT NULL, token TEXT NOT NULL);
		INSERT INTO sandbox_endpoints VALUES ('cloudflare', 'cloudflare', 'https://sandbox.example.com', 'fixture-token')`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	legacy := Endpoint{Driver: Cloudflare, URL: "https://sandbox.example.com", Token: "fixture-token"}
	if got, err := store.Get(Cloudflare); err != nil || got != legacy {
		t.Fatal("the old credential was not preserved", err)
	}
	const root = "/workspace/projects"
	settings := legacy
	settings.RootPath = root
	if err := store.Put(Cloudflare, settings); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(Cloudflare, legacy); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(Cloudflare); err != nil || got != settings {
		t.Fatal("saving credentials lost the root", err)
	}
	if info, err := os.Stat(filepath.Join(dir, Database)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("deployment settings are not private: %v", err)
	}
}

func TestDeploymentImportsSandboxSettingsOnlyOnce(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "data")
	store, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	current := Endpoint{Driver: Cloudflare, URL: "https://current.example.com", Token: "current-token", RootPath: "/workspace/current"}
	if err := store.Put(Cloudflare, current); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// The legacy file can arrive after an initially empty deployment was opened,
	// for example when copying data to a new machine.
	path := filepath.Join(dir, legacyDatabase)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err := old.Exec(`CREATE TABLE sandbox_endpoints (id TEXT PRIMARY KEY, driver TEXT NOT NULL, url TEXT NOT NULL, token TEXT NOT NULL, root_path TEXT);
		INSERT INTO sandbox_endpoints VALUES
		 ('cloudflare', 'cloudflare', 'https://older.example.com', 'older-token', '/workspace/older'),
		 ('mac', 'mac-workspace', 'https://runner.example.com', 'fixture', '/var/workspaces');
		CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO settings VALUES ('local-cloudflare-sandbox', 'encrypted-fixture')`); err != nil {
		t.Fatal(err)
	}

	store, err = Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(Cloudflare); err != nil || got != current {
		t.Fatal("an older credential replaced current settings", err)
	}
	legacyMac := Endpoint{Driver: MacWorkspace, URL: "https://runner.example.com", Token: "fixture", RootPath: "/var/workspaces"}
	if got, err := store.Get(Mac); err != nil || got != legacyMac {
		t.Fatal("the legacy Mac connection and base directory were not preserved", err)
	}
	var saved string
	if err := store.db.QueryRow(`SELECT value FROM settings WHERE key='local-cloudflare-sandbox'`).Scan(&saved); err != nil || saved != "encrypted-fixture" {
		t.Fatal("the legacy Desktop setting was not preserved", err)
	}
	if _, err := store.db.Exec(`DELETE FROM sandbox_endpoints WHERE id = 'mac'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if got, err := store.Get(Mac); err != nil || got != (Endpoint{}) {
		t.Fatal("reopening deployment restored a deleted legacy endpoint", err)
	}
	if err := old.QueryRow(`SELECT root_path FROM sandbox_endpoints WHERE id='mac'`).Scan(&saved); err != nil || saved != legacyMac.RootPath {
		t.Fatal("the legacy database was modified", err)
	}
}

func TestSandboxSettingsMigrateCloudflareOnce(t *testing.T) {
	home := t.TempDir()
	store, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	dir := filepath.Join(home, "data")
	if info, err := os.Stat(filepath.Join(dir, Database)); err != nil || info.Mode().Perm() != 0o600 {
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
