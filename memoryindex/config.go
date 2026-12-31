package memoryindex

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Configured resolves one index for a host. GUI launches need no shell
// environment. An explicit URL (including an empty one) overrides the file.
func Configured(home string) (*Index, error) {
	if endpoint, ok := os.LookupEnv("OLLUPI_MEMORY_EMBEDDING_URL"); ok {
		return New(endpoint, os.Getenv("OLLUPI_MEMORY_EMBEDDING_MODEL"))
	}
	if home == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(home, "memory-embedding.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		URL   string `json:"url"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return New(cfg.URL, cfg.Model)
}
