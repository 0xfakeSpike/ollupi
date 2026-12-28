package skill

// A skill folder in the Agent Skills format: a SKILL.md of YAML frontmatter
// (name, description, optional short_description, metadata.version) and instructions, with the skill's
// files beside it. ollupi keeps each user's skills as fields, not folders;
// a folder is how one is brought in: the skills a deployment starts every
// user with (StarterSkills), and a folder a client sends to skill/parse.

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// Instructions is the file of a folder that holds the instructions; every
// other file is one of the skill's own.
const Instructions = "SKILL.md"

// Read reads the skill in fsys, a folder called name, which must be the
// skill's own name. The package has no roles: which agents have the skill
// is the reader's to say. Non-regular entries such as symlinks are
// reported in skipped. Hidden paths are ignored.
func Read(fsys fs.FS, name string) (p Package, skipped []string, err error) {
	var files []File
	var resourceBytes int64
	err = fs.WalkDir(fsys, ".", func(at string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case at == ".":
			return nil
		case strings.HasPrefix(e.Name(), ".") && e.IsDir():
			// Hidden folders are a tool's, not the skill's.
			return fs.SkipDir
		case e.IsDir() || strings.HasPrefix(e.Name(), "."):
			return nil
		case !e.Type().IsRegular():
			skipped = append(skipped, at)
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		// This folder can contain arbitrarily large binary files. Enforce
		// the package budget before reading them into memory.
		if at != Instructions {
			if info.Size() > MaxBytes-resourceBytes {
				return fmt.Errorf("%w: resources exceed %d bytes at %q", ErrInvalid, MaxBytes, at)
			}
			resourceBytes += info.Size()
		}
		body, err := fs.ReadFile(fsys, at)
		if err != nil {
			return err
		}
		files = append(files, File{Path: at, Body: body, Executable: info.Mode()&0o111 != 0})
		return nil
	})
	if err != nil {
		return Package{}, nil, err
	}
	p, more, err := FromFiles(name, files)
	return p, append(skipped, more...), err
}

// FromFiles reads the skill in a folder called name holding files, by their
// paths in it, as Read does a folder: the SKILL.md is the instructions, and
// hidden paths are ignored. File contents are kept byte for byte.
func FromFiles(name string, files []File) (p Package, skipped []string, err error) {
	var raw []byte
	found := false
	for _, f := range files {
		if f.Path == Instructions {
			raw, found = f.Body, true
		}
	}
	if !found {
		return Package{}, nil, fmt.Errorf("%w: the folder has no %s", ErrInvalid, Instructions)
	}
	if !utf8.Valid(raw) {
		return Package{}, nil, fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalid, Instructions)
	}
	fm, instructions, err := parse(strings.TrimPrefix(string(raw), "\uFEFF"))
	if err != nil {
		return Package{}, nil, fmt.Errorf("%w: %s: %w", ErrInvalid, Instructions, err)
	}
	p = Package{
		Name:             strings.TrimSpace(fm.Name),
		Description:      strings.TrimSpace(fm.Description),
		ShortDescription: strings.TrimSpace(fm.ShortDescription),
		Version:          version(fm.Metadata),
		Instructions:     strings.TrimSpace(instructions),
	}
	if p.Name != name {
		return Package{}, nil, fmt.Errorf("%w: the folder %q must have the skill's name, %q", ErrInvalid, name, p.Name)
	}
	for _, f := range files {
		hidden := slices.ContainsFunc(strings.Split(f.Path, "/"), func(part string) bool { return strings.HasPrefix(part, ".") })
		switch {
		case f.Path == Instructions || hidden:
		case checkFile(f) != nil:
			skipped = append(skipped, f.Path)
		default:
			p.Files = append(p.Files, f)
		}
	}
	return p, skipped, nil
}

type frontmatter struct {
	Name             string         `yaml:"name"`
	Description      string         `yaml:"description"`
	ShortDescription string         `yaml:"short_description"`
	Metadata         map[string]any `yaml:"metadata"`
}

func parse(text string) (frontmatter, string, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) < 2 || lines[0] != "---" {
		return frontmatter{}, "", errors.New("YAML frontmatter is required")
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] != "---" {
			continue
		}
		var fm frontmatter
		if err := yaml.Unmarshal([]byte(strings.Join(lines[1:i], "\n")), &fm); err != nil {
			return frontmatter{}, "", err
		}
		return fm, strings.Join(lines[i+1:], "\n"), nil
	}
	return frontmatter{}, "", errors.New("unterminated YAML frontmatter")
}

func version(metadata map[string]any) string {
	v, ok := metadata["version"]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// Starter reads each folder of dir as a skill, given to roles: the skills a
// deployment starts every new user with.
func Starter(dir string, roles []string) func() ([]Package, error) {
	return func() ([]Package, error) {
		fsys := os.DirFS(dir)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil {
			return nil, err
		}
		var out []Package
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub, err := fs.Sub(fsys, e.Name())
			if err != nil {
				return nil, err
			}
			p, skipped, err := Read(sub, e.Name())
			if err != nil {
				return nil, fmt.Errorf("starter skill %s: %w", e.Name(), err)
			}
			if len(skipped) > 0 {
				slog.Warn("starter skill skipped resources", "skill", e.Name(), "paths", skipped)
			}
			p.Roles = roles
			out = append(out, p)
		}
		return out, nil
	}
}
