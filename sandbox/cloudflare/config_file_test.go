package cloudflare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPortableCloudflareConfig(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "data")
	if got, err := LoadConfig(home); err != nil || got != (Config{}) {
		t.Fatal("an unconfigured home should have no Cloudflare bridge")
	}
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(data, "cloudflare-sandbox.json")
	const fixture = `{"url":"https://sandbox.example.com/","token":"fixture-token"}`
	if err := os.WriteFile(file, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(home)
	if err != nil || got.BaseURL != "https://sandbox.example.com" || got.APIKey != "fixture-token" {
		t.Fatalf("the portable file was not loaded: %v", err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(home); err == nil || !strings.Contains(err.Error(), "mode 600") {
		t.Fatal("a credential file readable by other users was accepted")
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"url":"https://sandbox.example.com?key=fixture-token","token":"fixture-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(home); err == nil || strings.Contains(err.Error(), "fixture-token") {
		t.Fatal("a URL with a query was accepted or exposed")
	}
}
