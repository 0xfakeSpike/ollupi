package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/skill"
)

// Harbor may configure a destination even if no skills were injected.
// Load packages only inside the task container, using the task user's access.
func taskSkills(dir string) ([]skill.Package, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var packages []skill.Package
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		folder := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(filepath.Join(folder, skill.Instructions))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		p, _, err := skill.Read(os.DirFS(folder), entry.Name())
		if err != nil {
			return nil, err
		}
		p.Roles = []string{string(agent.FullMain), string(agent.CompactMain)}
		packages = append(packages, p)
	}
	return packages, nil
}
