// Package starters holds the offline skill catalog for new Ollupi CLI profiles.
package starters

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/skill"
)

// Include underscore-prefixed Python package files such as __init__.py.
//
//go:embed all:packages
var packages embed.FS

//go:embed catalog.json
var catalog []byte

// Packages reads fresh copies so profiles never share mutable package data.
func Packages() ([]skill.Package, error) {
	var config struct {
		Subagents   map[string][]string
		Executables map[string][]string
	}
	if err := json.Unmarshal(catalog, &config); err != nil {
		return nil, err
	}
	dirs, err := packages.ReadDir("packages")
	if err != nil {
		return nil, err
	}
	out := make([]skill.Package, 0, len(dirs))
	for _, dir := range dirs {
		name := dir.Name()
		folder, err := fs.Sub(packages, "packages/"+name)
		if err != nil {
			return nil, err
		}
		p, skipped, err := skill.Read(folder, name)
		if err != nil {
			return nil, fmt.Errorf("bundled skill %s: %w", name, err)
		}
		if len(skipped) != 0 {
			return nil, fmt.Errorf("bundled skill %s: invalid resources %v", name, skipped)
		}
		p.Roles = []string{string(agent.FullMain), string(agent.CompactMain)}
		for _, role := range []agent.Name{agent.ExploreSub, agent.GeneralSub, agent.VerifySub} {
			if slices.Contains(config.Subagents[string(role)], name) {
				p.Roles = append(p.Roles, string(role))
			}
		}
		// embed.FS reports every file as read-only, regardless of its source mode.
		for i, f := range p.Files {
			p.Files[i].Executable = slices.Contains(config.Executables[name], f.Path)
		}
		out = append(out, p)
	}
	return out, nil
}
