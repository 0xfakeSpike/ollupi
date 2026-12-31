package memoryindex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalConfigAndEnvOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OLLUPI_MEMORY_EMBEDDING_URL", "")
	if err := os.Unsetenv("OLLUPI_MEMORY_EMBEDDING_URL"); err != nil {
		t.Fatal(err)
	}
	if x, err := Configured(home); err != nil || x != nil {
		t.Fatal("missing config should leave embedding off")
	}
	file := filepath.Join(home, "memory-embedding.json")
	if err := os.WriteFile(file, []byte(`{"url":"http://127.0.0.1:8998/v1/embeddings","model":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if x, err := Configured(home); err != nil || x == nil || x.model != "test" {
		t.Fatalf("local config: %v %v", x, err)
	}
	t.Setenv("OLLUPI_MEMORY_EMBEDDING_URL", "")
	if x, err := Configured(home); err != nil || x != nil {
		t.Fatal("explicit off ignored")
	}
	t.Setenv("OLLUPI_MEMORY_EMBEDDING_URL", "http://127.0.0.1:9000/v1/embeddings")
	t.Setenv("OLLUPI_MEMORY_EMBEDDING_MODEL", "replaced")
	if x, err := Configured(home); err != nil || x == nil || x.model != "replaced" {
		t.Fatalf("env: %v %v", x, err)
	}
}
