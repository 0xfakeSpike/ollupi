package starters

import (
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/prompt"
)

func TestOfflineCatalog(t *testing.T) {
	pkgs, err := Packages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 60 {
		t.Fatalf("got %d packages", len(pkgs))
	}
	roles := []string{}
	for _, r := range agent.Names {
		roles = append(roles, string(r))
	}
	var cfg struct{ Subagents, Executables map[string][]string }
	if err := json.Unmarshal(catalog, &cfg); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	shared, files := 0, 0
	window := prompt.NewWindow("test", llm.Limits{Context: 32768 + 1024, Output: 1024})
	for _, p := range pkgs {
		if p.Name == "x-article" || p.Name == "job-fit" {
			t.Fatal(p.Name)
		}
		if err := p.Check(roles); err != nil {
			t.Fatal(err)
		}
		if p.ShortDescription == "" {
			t.Errorf("%s has no short_description", p.Name)
		}
		if len(p.Roles) > 2 {
			shared++
		}
		for _, r := range p.Roles {
			counts[r]++
		}
		if err := window.CheckArtifacts([]conversation.Artifact{{Kind: prompt.SkillArtifact, Name: p.Name, Content: p.Instructions}}); err != nil {
			t.Errorf("%s: %v", p.Name, err)
		}
		for _, f := range p.Files {
			files++
			path := filepath.Join("packages", p.Name, f.Path)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if f.Executable != (info.Mode()&0111 != 0) {
				t.Errorf("mode mismatch: %s", path)
			}
		}
	}
	for role, want := range map[string]int{"full-main-agent": 60, "compact-main-agent": 60, "explore-sub-agent": 13, "general-sub-agent": 26, "verify-sub-agent": 9} {
		if counts[role] != want {
			t.Errorf("%s has %d skills, want %d", role, counts[role], want)
		}
	}
	if shared != 28 || files != 261 {
		t.Errorf("%d shared, %d resources", shared, files)
	}
	for r, names := range cfg.Subagents {
		if !agent.Reporting(r) || counts[r] != len(names) {
			t.Errorf("invalid subagent assignment %s", r)
		}
	}
	for name, paths := range cfg.Executables {
		for _, path := range paths {
			if _, err := packages.ReadFile("packages/" + name + "/" + path); err != nil {
				t.Error(err)
			}
		}
	}
	for _, n := range []string{"diff-review", "metric-audit", "csv-check", "accessibility-review"} {
		for r, names := range cfg.Subagents {
			if !slices.Contains(names, n) {
				t.Errorf("%s missing %s", r, n)
			}
		}
	}
}

// Each installed skill must resolve its local links using its own files.
func TestInstructionLinks(t *testing.T) {
	pkgs, err := Packages()
	if err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`\[[^\]\n]*\]\(([^\s)]+)\)`)
	for _, pkg := range pkgs {
		files := map[string]bool{"SKILL.md": true}
		for _, f := range pkg.Files {
			files[f.Path] = true
		}
		for _, m := range link.FindAllStringSubmatch(pkg.Instructions, -1) {
			ref, err := url.Parse(m[1])
			if err != nil {
				t.Errorf("%s: %v", pkg.Name, err)
				continue
			}
			if ref.IsAbs() || ref.Host != "" || ref.Path == "" {
				continue
			}
			if !files[path.Clean(ref.Path)] {
				t.Errorf("%s: file link %q is outside the package or missing", pkg.Name, m[1])
			}
		}
	}
}
