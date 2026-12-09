// Package home finds the folder a deployment keeps its data in.
package home

import (
	"os"
	"path/filepath"
)

// Default is OLLUPI_HOME when set, and ~/.ollupi otherwise.
func Default() string {
	if v := os.Getenv("OLLUPI_HOME"); v != "" {
		return v
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return ".ollupi"
	}
	return filepath.Join(dir, ".ollupi")
}
