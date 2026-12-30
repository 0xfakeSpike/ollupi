package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const (
	ToolEditFile  = "edit_file"
	ToolWriteFile = "write_file"

	maxFileBytes = 2 << 20
)

type Edit struct {
	Start      int    `json:"start_line,omitempty" jsonschema:"1-based whole-line replacement, instead of old_text. Requires version and a single edit."`
	End        int    `json:"end_line,omitempty" jsonschema:"Inclusive, defaults to start_line. Include desired line endings in new_text."`
	OldText    string `json:"old_text,omitempty" jsonschema:"Exact text to replace, including whitespace; it must appear exactly once unless replace_all is set."`
	NewText    string `json:"new_text" jsonschema:"Replacement text."`
	ReplaceAll bool   `json:"replace_all,omitempty" jsonschema:"Replace every occurrence of old_text."`
}

type EditFile struct {
	Version string `json:"version,omitempty" jsonschema:"Required for line ranges. Optional for exact old_text. If supplied, copy the entire read_file version verbatim."`
	Path    string `json:"path" jsonschema:"File to edit, relative to the project root or absolute inside it."`
	Edits   []Edit `json:"edits" jsonschema:"Apply in order to the same path. Each edit uses the previous result."`
}

func (Edit) Constrain(s *jsonschema.Schema) {
	s.If = &jsonschema.Schema{Required: []string{"old_text"}}
	s.Then = &jsonschema.Schema{Not: &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Required: []string{"start_line"}}, {Required: []string{"end_line"}}}}}
	s.Else = &jsonschema.Schema{Required: []string{"start_line"}, Properties: map[string]*jsonschema.Schema{"replace_all": {Enum: []any{false}}}}
	s.Properties["start_line"].Minimum = jsonschema.Ptr(1.)
	s.Properties["end_line"].Minimum = jsonschema.Ptr(1.)
	s.Properties["old_text"].MinLength = jsonschema.Ptr(1)
}

func (EditFile) Constrain(s *jsonschema.Schema) {
	s.Properties["path"].MinLength = jsonschema.Ptr(1)
	s.Properties["edits"].MinItems = jsonschema.Ptr(1)
	s.Properties["version"].MinLength = jsonschema.Ptr(1)
	s.If = &jsonschema.Schema{Properties: map[string]*jsonschema.Schema{"edits": {Contains: &jsonschema.Schema{Required: []string{"start_line"}}}}}
	s.Then = &jsonschema.Schema{Required: []string{"version"}, Properties: map[string]*jsonschema.Schema{"edits": {MaxItems: jsonschema.Ptr(1)}}}
}

type WriteFile struct {
	Path    string `json:"path" jsonschema:"File to create or overwrite, relative to the project root or absolute inside it; missing folders are created."`
	Content string `json:"content" jsonschema:"Whole file, including any required final newline."`
}

func (WriteFile) Constrain(s *jsonschema.Schema) {
	s.Properties["path"].MinLength = jsonschema.Ptr(1)
}

type FileOutput struct {
	Size         int    `json:"size"`
	FinalNewline string `json:"finalNewline"`
	Truncated    bool   `json:"truncated,omitempty"`
	Path         string `json:"path"`
	Created      bool   `json:"created,omitempty"`
	Added        int    `json:"added"`
	Removed      int    `json:"removed"`
	Diff         string `json:"diff,omitempty"`
}

func (r *Provider) fileTools() []kit.Spec {
	annotations := func(title string) tool.Annotations {
		return tool.Annotations{Title: title, DestructiveHint: new(true), OpenWorldHint: new(false)}
	}
	where := "Writes stay inside the project or environment folder. Protected settings are excluded."
	return []kit.Spec{{
		Name:         ToolEditFile,
		Description:  "Read first. Edit one existing text file using exact replacements or one versioned line range. Prefer this tool for local changes. " + where,
		ArgumentHint: `Use {"path":"file","edits":[{"old_text":"before","new_text":"after"}]}. For a line range supply version and one start_line edit instead of old_text.`,
		InputSchema:  kit.InputSchema[EditFile](),
		Annotations:  annotations("Edit file"),
		Content:      r.fileContent,
		Prepare:      r.locals()[ToolEditFile].plan,
	}, {
		Name:        ToolWriteFile,
		Description: "Create or overwrite a whole text file. For partial changes use " + ToolEditFile + ". " + where,
		InputSchema: kit.InputSchema[WriteFile](),
		Annotations: annotations("Write file"),
		Content:     r.fileContent,
		Prepare:     r.locals()[ToolWriteFile].plan,
	}}
}

type fileChange struct {
	abs, rel string
	exists   bool
	mode     fs.FileMode
	before   string
	after    string
}

func (r *Provider) change(ctx context.Context, call tool.Call) (dirs, fileChange, error) {
	d, err := r.dirs(ctx, call.Caller)
	if err != nil {
		return dirs{}, fileChange{}, err
	}
	raw, _ := call.Arguments["path"].(string)
	if strings.TrimSpace(raw) == "" {
		return dirs{}, fileChange{}, fmt.Errorf("workspace: argument path must be a non-empty string")
	}
	abs, err := d.box.Canonical(ctx, d.abs(raw))
	if err != nil {
		return dirs{}, fileChange{}, err
	}
	if err := d.checkWrite(abs); err != nil {
		return dirs{}, fileChange{}, err
	}
	c := fileChange{abs: abs, rel: d.display(abs), mode: 0o644}
	switch st, err := d.box.Stat(ctx, abs); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return dirs{}, fileChange{}, err
	case !st.Mode().IsRegular():
		return dirs{}, fileChange{}, fmt.Errorf("workspace: %s is not a regular file", c.rel)
	case st.Size() > maxFileBytes:
		return dirs{}, fileChange{}, fmt.Errorf("workspace: %s has %d bytes; files over %d bytes are not edited here", c.rel, st.Size(), maxFileBytes)
	default:
		body, err := sandbox.ReadFile(ctx, d.box, abs, maxFileBytes)
		if err != nil {
			return dirs{}, fileChange{}, err
		}
		if !utf8.Valid(body) {
			return dirs{}, fileChange{}, fmt.Errorf("workspace: %s is not UTF-8 text", c.rel)
		}
		c.exists, c.mode, c.before = true, st.Mode().Perm(), string(body)
	}
	if c.after, err = newContent(c, call); err != nil {
		return dirs{}, fileChange{}, err
	}
	if len(c.after) > maxFileBytes {
		return dirs{}, fileChange{}, fmt.Errorf("workspace: the new %s would have %d bytes; at most %d are written", c.rel, len(c.after), maxFileBytes)
	}
	return d, c, nil
}

func newContent(c fileChange, call tool.Call) (string, error) {
	if call.Tool == ToolWriteFile {
		w, _ := kit.DecodeArguments[WriteFile](call.Arguments)
		return w.Content, nil
	}
	e, _ := kit.DecodeArguments[EditFile](call.Arguments)
	if !c.exists {
		return "", fmt.Errorf("workspace: %s does not exist; create it with %s", c.rel, ToolWriteFile)
	}
	unapplied := ""
	if len(e.Edits) > 1 {
		unapplied = fmt.Sprintf("; none of the %d edits were applied", len(e.Edits))
	}
	text := c.before
	if e.Version != "" && e.Version != sha(text) {
		return "", fmt.Errorf("workspace: %s version mismatch. The file may have changed or the version was copied incorrectly. Nothing was written. Reread before editing.", c.rel)
	}
	for i, edit := range e.Edits {
		if edit.Start != 0 || edit.End != 0 {
			if edit.Start < 1 || edit.OldText != "" || edit.ReplaceAll || len(e.Edits) != 1 || e.Version == "" {
				return "", fmt.Errorf("workspace: range edit requires version, one start_line and no old_text or replace_all")
			}
			if edit.End == 0 {
				edit.End = edit.Start
			}
			if edit.End < edit.Start {
				return "", fmt.Errorf("workspace: inverted line range")
			}
			start, end, pos := -1, -1, 0
			line := 0
			for part := range strings.SplitAfterSeq(text, "\n") {
				if part == "" {
					break
				}
				line++
				if line == edit.Start {
					start = pos
				}
				pos += len(part)
				if line == edit.End {
					end = pos
					break
				}
			}
			if start < 0 || end < 0 {
				return "", fmt.Errorf("workspace: requested lines outside file, reread %s", c.rel)
			}
			text = text[:start] + edit.NewText + text[end:]
			continue
		}
		if edit.OldText == "" {
			return "", fmt.Errorf("workspace: edit %d requires old_text or a versioned line range", i+1)
		}
		n := strings.Count(text, edit.OldText)
		switch {
		case n == 0:
			return "", fmt.Errorf("workspace: edit %d: old_text was not found in %s%s; read the file again and copy the text exactly or use its version with start_line%s", i+1, c.rel, closest(text, edit.OldText), unapplied)
		case n > 1 && !edit.ReplaceAll:
			return "", fmt.Errorf("workspace: edit %d: old_text appears %d times in %s, at lines %s; add surrounding lines to make it unique, or set replace_all%s", i+1, n, c.rel, lineNumbers(text, edit.OldText), unapplied)
		}
		text = strings.ReplaceAll(text, edit.OldText, edit.NewText)
	}
	if text == c.before {
		return "", fmt.Errorf("workspace: the edits leave %s unchanged", c.rel)
	}
	return text, nil
}

const (
	minClosestRunes = 8
	maxShownLines   = 5
	maxShownRunes   = 200
)

func closest(text, old string) string {
	if at, want, got, ok := looseMatch(text, old); ok {
		return fmt.Sprintf("; it matches at line %d except for spaces, full-width forms or quotes: old_text has %s where the file has %s; that line in the file: %q",
			strings.Count(text[:at], "\n")+1, showUnit(want), showUnit(got), lineText(text, at))
	}
	ends := []int{}
	for i := range old {
		ends = append(ends, i)
	}
	k := sort.Search(len(ends), func(i int) bool { return !strings.Contains(text, old[:ends[i]]) }) - 1
	matched := old[:ends[k]]
	if utf8.RuneCountInString(matched) < minClosestRunes {
		return ""
	}
	at := strings.Index(text, matched) + len(matched)
	want, _ := utf8.DecodeRuneInString(old[len(matched):])
	if at == len(text) {
		return fmt.Sprintf("; its first %d characters match up to the end of the file, at line %d, where old_text goes on with %s",
			utf8.RuneCountInString(matched), strings.Count(text[:at], "\n")+1, showUnit(string(want)))
	}
	got, _ := utf8.DecodeRuneInString(text[at:])
	return fmt.Sprintf("; its first %d characters match, up to line %d, where old_text has %s but the file has %s; that line in the file: %q",
		utf8.RuneCountInString(matched), strings.Count(text[:at], "\n")+1, showUnit(string(want)), showUnit(string(got)), lineText(text, at))
}

type unit struct {
	at  int
	raw string
	key rune
}

func units(s string) []unit {
	var out []unit
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == '\n' || !unicode.IsSpace(r) {
			out = append(out, unit{i, s[i : i+n], fold(r)})
			i += n
			continue
		}
		j := i + n
		for j < len(s) {
			r, n := utf8.DecodeRuneInString(s[j:])
			if r == '\n' || !unicode.IsSpace(r) {
				break
			}
			j += n
		}
		out = append(out, unit{i, s[i:j], ' '})
		i = j
	}
	return out
}

func fold(r rune) rune {
	switch {
	case r >= 0xFF01 && r <= 0xFF5E:
		return r - 0xFEE0
	case strings.ContainsRune("“”„‟″", r):
		return '"'
	case strings.ContainsRune("‘’‚‛′", r):
		return '\''
	}
	return r
}

func keys(us []unit) string {
	k := make([]rune, len(us))
	for i, u := range us {
		k[i] = u.key
	}
	return string(k)
}

func looseMatch(text, old string) (at int, want, got string, ok bool) {
	t, o := units(text), units(old)
	tk := keys(t)
	i := strings.Index(tk, keys(o))
	if i < 0 {
		return 0, "", "", false
	}
	first := utf8.RuneCountInString(tk[:i])
	for j, u := range o {
		v := t[first+j]
		if u.raw != v.raw {
			return v.at, u.raw, v.raw, true
		}
	}
	return 0, "", "", false
}

func showUnit(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == len(s) {
		return fmt.Sprintf("%U %q", r, s)
	}
	return fmt.Sprintf("%q", s)
}

func lineText(text string, at int) string {
	start := strings.LastIndexByte(text[:at], '\n') + 1
	end := len(text)
	if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
		end = at + i
	}
	shown := []rune(text[start:end])
	if len(shown) > maxShownRunes {
		shown = append(shown[:maxShownRunes], '…')
	}
	return string(shown)
}

func lineNumbers(text, old string) string {
	var lines []string
	for from := 0; len(lines) < maxShownLines; {
		i := strings.Index(text[from:], old)
		if i < 0 {
			break
		}
		lines = append(lines, fmt.Sprint(strings.Count(text[:from+i], "\n")+1))
		from += i + len(old)
	}
	return strings.Join(lines, ", ")
}

func (c fileChange) frozen() (FileChange, error) {
	diff, added, removed, err := unifiedDiff(c.rel, c.before, c.after, !c.exists)
	if err != nil {
		return FileChange{}, err
	}
	f := FileChange{Path: c.rel, After: sha(c.after), Diff: diff, Added: added, Removed: removed}
	if c.exists {
		f.Before = sha(c.before)
	}
	return f, nil
}

func (r *Provider) fileContent(ctx context.Context, call tool.Call) (policy.Content, error) {
	_, c, err := r.change(ctx, call)
	if err != nil {
		return policy.Content{}, err
	}
	f, err := c.frozen()
	if err != nil {
		return policy.Content{}, err
	}
	return policy.Content{Text: f.Diff, Match: strings.ToLower(c.rel), Folded: true}, nil
}

func (r *Provider) prepareFile(ctx context.Context, call tool.Call) (*Prepared, error) {
	d, c, err := r.change(ctx, call)
	if err != nil {
		return nil, err
	}
	f, err := c.frozen()
	if err != nil {
		return nil, err
	}
	return &Prepared{
		Cwd: d.roots[0], SettingsDigest: r.settingsDigest(d), ArgumentsDigest: digest(call.Arguments),
		Sandboxed: d.box.Enforced(), Files: []FileChange{f},
	}, nil
}

func (r *Provider) runFile(ctx context.Context, call tool.Call, p *Prepared) (kit.Result, error) {
	d, err := r.dirs(ctx, call.Caller)
	if err != nil {
		return kit.Result{}, err
	}
	if err := r.validatePrepared(ctx, d, p, call.Arguments); err != nil {
		return kit.Result{}, err
	}
	_, c, err := r.change(ctx, call)
	if err != nil {
		return kit.Result{}, fmt.Errorf("%w; the file changed after this edit was prepared, so nothing was written", err)
	}
	want := p.Files[0]
	now, err := c.frozen()
	if err != nil {
		return kit.Result{}, err
	}
	if now.Path != want.Path || now.Before != want.Before || now.After != want.After {
		return kit.Result{}, fmt.Errorf("workspace: %s changed after this edit was prepared, so nothing was written; read it again and redo the edit", want.Path)
	}
	if err := d.box.WriteFile(ctx, c.abs, []byte(c.after), c.mode); err != nil {
		return kit.Result{}, err
	}
	out := FileOutput{Path: want.Path, Created: !c.exists, Added: want.Added, Removed: want.Removed,
		Size: len(c.after), FinalNewline: finalNewline(c.after)}
	if call.Tool == ToolEditFile {
		out.Diff, out.Truncated = keepEnds(want.Diff, "diff", maxStreamsBytes)
	}
	return kit.Result{Output: out}, nil
}
