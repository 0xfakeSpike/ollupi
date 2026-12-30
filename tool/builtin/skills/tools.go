package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/skill"
	"github.com/ollupi/ollupi/store"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const (
	providerName      = "skills"
	toolListSkills    = agent.ListSkillsTool
	toolActivateSkill = "activate_skill"
	toolReadResource  = agent.ReadSkillResourceTool
)

type Provider struct {
	st    store.Store
	boxes sandbox.Boxes
}

// New puts a skill's files in the environment of the conversation that
// loads it, where its commands run.
func New(st store.Store, boxes sandbox.Boxes) *Provider {
	return &Provider{st: st, boxes: boxes}
}

func (*Provider) Name() (string, string) {
	return providerName, "Agent Skills with explicit activation and on-demand resources."
}

func (p *Provider) Invoke(ctx context.Context, c tool.Call) (kit.Result, error) {
	c.Role = string(agent.CurrentName(agent.Name(c.Role)))
	switch c.Tool {
	case toolListSkills:
		return p.list(ctx, c)
	case toolActivateSkill:
		return p.activate(ctx, c)
	}
	return p.readResource(ctx, c.Caller, c.Arguments)
}

const (
	defaultPageSize = 20
	maxPageSize     = 50
	// Leave space for pagination metadata and JSON indentation. Always
	// return at least one complete match, even for long descriptions.
	pageTokens = 1500
)

type listArgs struct {
	Query  string `json:"query,omitempty" jsonschema:"Case-insensitive substring of the name or description."`
	Offset int    `json:"offset,omitempty" jsonschema:"Use next_offset to continue the same search."`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum matches per page (default 20)."`
}

func (listArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["offset"].Minimum = jsonschema.Ptr(0.0)
	s.Properties["limit"].Minimum = jsonschema.Ptr(1.0)
	s.Properties["limit"].Maximum = jsonschema.Ptr(float64(maxPageSize))
}

func (p *Provider) list(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, err := kit.DecodeArguments[listArgs](c.Arguments)
	if err != nil {
		return kit.Result{}, err
	}
	if args.Offset < 0 || args.Limit < 0 || args.Limit > maxPageSize {
		return kit.Result{}, errors.New("skills: invalid offset or limit")
	}
	if args.Limit == 0 {
		args.Limit = defaultPageSize
	}
	var catalog []skill.Summary
	err = p.st.Read(ctx, func(rd store.Reader) (err error) {
		catalog, err = rd.SkillCatalog(c.User, c.Role)
		return err
	})
	if err != nil {
		return kit.Result{}, err
	}

	query := strings.ToLower(strings.TrimSpace(args.Query))
	page := make([]skill.Summary, 0, args.Limit)
	total, remaining := 0, pageTokens
	for _, s := range catalog {
		if query != "" && !strings.Contains(s.Name, query) &&
			!strings.Contains(strings.ToLower(s.ShortDescription), query) &&
			!strings.Contains(strings.ToLower(s.Description), query) {
			continue
		}
		total++
		if total <= args.Offset || len(page) == args.Limit || remaining <= 0 {
			continue
		}
		raw, _ := json.MarshalIndent(s, "    ", "  ")
		remaining -= llm.EstimateTokens(string(raw)) + 2
		if remaining >= 0 || len(page) == 0 {
			page = append(page, s)
		}
	}
	out := map[string]any{"skills": page, "total": total}
	if next := args.Offset + len(page); next < total {
		out["next_offset"] = next
	}
	return kit.Result{Output: out}, nil
}

func ownSkill(rd store.Reader, c tool.Caller, name string) (skill.Skill, error) {
	s, err := rd.Skill(c.User, name)
	missing := errors.Is(err, store.ErrNotFound) || err == nil && !slices.Contains(s.Roles, c.Role)
	if missing {
		return skill.Skill{}, fmt.Errorf("skills: you have no skill named %q; use an exact skill name", name)
	}
	return s, err
}

type activateArgs struct {
	Name string `json:"name" jsonschema:"Exact skill name from AVAILABLE SKILLS or list_skills."`
}

type resourceArgs struct {
	Skill       string `json:"skill" jsonschema:"Exact name used in activate_skill."`
	Path        string `json:"path" jsonschema:"Resource path relative to the skill, as activate_skill listed it."`
	OffsetRunes int    `json:"offset_runes,omitempty" jsonschema:"Zero-based character offset. Continue at next_offset_runes."`
	LimitRunes  int    `json:"limit_runes,omitempty" jsonschema:"Characters to read, default 12000."`
}

func (resourceArgs) Constrain(s *jsonschema.Schema) {
	s.Properties["offset_runes"].Minimum = jsonschema.Ptr(0.0)
	s.Properties["limit_runes"].Minimum = jsonschema.Ptr(1.0)
	s.Properties["limit_runes"].Maximum = jsonschema.Ptr(float64(skill.MaxResourceRunes))
}

func (*Provider) Tools(context.Context) ([]kit.Spec, error) {
	read := tool.Annotations{ReadOnlyHint: true, OpenWorldHint: new(false)}
	return []kit.Spec{
		{
			Name:        toolListSkills,
			Annotations: read,
			Description: "Search available skills by name or description. Returns full descriptions in pages. Use activate_skill for instructions and file paths.",
			InputSchema: kit.InputSchema[listArgs](),
		},
		{
			Name:        toolActivateSkill,
			Serial:      true, // Commit the activation before a subsequent resource read.
			Annotations: read,
			Description: "Load a skill by exact name. Returns instructions and a file list, placing files in the sandbox directory it reports. Reload if instructions were omitted.",
			InputSchema: kit.InputSchema[activateArgs](),
		},
		{
			Name:        toolReadResource,
			Annotations: read,
			Description: "Read a UTF-8 text file from an active skill. Use binary files directly in the sandbox directory returned by activate_skill.",
			InputSchema: kit.InputSchema[resourceArgs](),
		},
	}, nil
}

func (p *Provider) activate(ctx context.Context, c tool.Call) (kit.Result, error) {
	args, _ := kit.DecodeArguments[activateArgs](c.Arguments)
	name := strings.TrimSpace(args.Name)
	var found skill.Skill
	var files []skill.File
	err := p.st.Read(ctx, func(rd store.Reader) error {
		var err error
		if found, err = ownSkill(rd, c.Caller, name); err != nil {
			return err
		}
		files, err = rd.SkillFiles(c.User, name)
		return err
	})
	if err != nil {
		return kit.Result{}, err
	}
	out := map[string]any{
		"activated":   found.Name,
		"description": found.Description,
		"version":     found.Version,
		"digest":      found.Digest,
		"resources":   found.Resources,
	}
	if len(files) > 0 {
		dir, err := p.place(ctx, c.Caller, found, files)
		if err != nil {
			return kit.Result{}, err
		}
		out["directory"] = dir
	}
	return kit.Result{
		Output: out,
		Artifacts: []conversation.Artifact{{
			Kind:    prompt.SkillArtifact,
			Name:    found.Name,
			Content: found.Instructions,
		}},
	}, nil
}

func (p *Provider) place(ctx context.Context, c tool.Caller, s skill.Skill, files []skill.File) (string, error) {
	box, err := p.boxes(ctx, c.User, c.Environment)
	if err != nil {
		return "", fmt.Errorf("skills: the environment of the conversation: %w", err)
	}
	roots := box.Roots()
	if len(roots) == 0 {
		return "", fmt.Errorf("skills: the sandbox has no folder to put the files of %s in", s.Name)
	}
	dir := filepath.Join(roots[0], ".ollupi", "skills", s.Name)
	marker := filepath.Join(dir, skill.DigestFile)
	if have, err := sandbox.ReadFile(ctx, box, marker, int64(len(s.Digest))); err == nil && string(have) == s.Digest {
		return dir, nil
	}
	for _, f := range files {
		perm := fs.FileMode(0o644)
		if f.Executable {
			perm = 0o755
		}
		if err := box.WriteFile(ctx, filepath.Join(dir, filepath.FromSlash(f.Path)), f.Body, perm); err != nil {
			return "", fmt.Errorf("skills: put %s of %s in the sandbox: %w", f.Path, s.Name, err)
		}
	}
	if err := box.WriteFile(ctx, marker, []byte(s.Digest), 0o644); err != nil {
		return "", fmt.Errorf("skills: put %s in the sandbox: %w", s.Name, err)
	}
	return dir, nil
}

func (p *Provider) readResource(ctx context.Context, c tool.Caller, arguments map[string]any) (kit.Result, error) {
	args, err := kit.DecodeArguments[resourceArgs](arguments)
	if err != nil {
		return kit.Result{}, err
	}
	name := strings.TrimSpace(args.Skill)
	if !slices.Contains(c.ActiveSkills, name) {
		return kit.Result{}, fmt.Errorf("skills: call activate_skill for %q before reading its files", name)
	}
	resourcePath := args.Path
	var body []byte
	err = p.st.Read(ctx, func(rd store.Reader) error {
		if _, err := ownSkill(rd, c, name); err != nil {
			return err
		}
		var err error
		if body, err = rd.SkillFile(c.User, name, resourcePath); errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("skills: resource %q is not exposed by skill %q", resourcePath, name)
		}
		return err
	})
	if err != nil {
		return kit.Result{}, err
	}
	if !skill.IsText(body) {
		return kit.Result{}, fmt.Errorf("skills: %q is binary (%d bytes). Use the file in the sandbox directory returned by activate_skill", resourcePath, len(body))
	}
	return kit.Result{Output: skill.Page(name, resourcePath, body, args.OffsetRunes, args.LimitRunes)}, nil
}
