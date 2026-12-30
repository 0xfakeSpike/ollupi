package workspace

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

const (
	ToolReadFile = "read_file"
	ToolGlob     = "glob"
	ToolGrep     = "grep"

	maxReadLines    = 2000
	maxReadBytes    = 256 << 10
	maxReadScan     = 64 << 20
	maxLineRunes    = 2000
	maxGlobFiles    = 500
	maxGrepLines    = 300
	maxGrepFiles    = 500
	maxGrepContext  = 10
	maxGrepRunes    = 500
	maxGrepBytes    = 8 << 20
	maxWalkEntries  = 200_000
	binarySniffSize = 8000
)

type ReadFile struct {
	Pages  []int  `json:"pages,omitempty" jsonschema:"PDF pages, 1-based, up to 3. Default [1]."`
	Path   string `json:"path" jsonschema:"File to read, relative to the project root or absolute."`
	Offset int    `json:"offset,omitempty" jsonschema:"First line to read, counting from 1; default 1."`
	Limit  int    `json:"limit,omitempty" jsonschema:"How many lines to read; default and at most 2000."`
}

func (ReadFile) Constrain(s *jsonschema.Schema) {
	s.Properties["pages"].Items.Minimum = jsonschema.Ptr(1.)
	s.Properties["pages"].MaxItems = jsonschema.Ptr(3)
	s.Properties["pages"].UniqueItems = true
	s.Properties["path"].MinLength = jsonschema.Ptr(1)
	s.Properties["offset"].Minimum = jsonschema.Ptr(1.0)
	s.Properties["limit"].Minimum = jsonschema.Ptr(1.0)
	s.Properties["limit"].Maximum = jsonschema.Ptr(float64(maxReadLines))
}

type ReadFileOutput struct {
	Version           string `json:"version,omitempty"`
	Preview           string `json:"preview,omitempty"`
	Pages             []int  `json:"pages,omitempty"`
	PageCount         int    `json:"pageCount,omitempty"`
	previewData       []byte
	Path              string `json:"path"`
	FinalNewline      string `json:"finalNewline,omitempty"`
	ShortenedLines    int    `json:"shortenedLines,omitempty"`
	NextOffset        int    `json:"nextOffset,omitempty"`
	Text              string `json:"text,omitempty"`
	StartLine         int    `json:"startLine,omitempty"`
	EndLine           int    `json:"endLine,omitempty"`
	TotalLines        int    `json:"totalLines"`
	TotalLinesAtLeast bool   `json:"totalLinesAtLeast,omitempty"`
	Binary            bool   `json:"binary,omitempty"`
	MimeType          string `json:"mimeType,omitempty"`
	Size              int64  `json:"size"`
}

type Glob struct {
	Pattern string `json:"pattern" jsonschema:"Path pattern relative to path: * matches within a name, ** any number of folders, {a,b} either; e.g. **/*.go or src/**/*_test.{ts,tsx}."`
	Path    string `json:"path,omitempty" jsonschema:"Folder to search, relative to the project root or absolute; default the project root."`
}

func (Glob) Constrain(s *jsonschema.Schema) {
	s.Properties["pattern"].MinLength = jsonschema.Ptr(1)
}

type GlobOutput struct {
	Path      string   `json:"path"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated,omitempty"`
	Skipped   int      `json:"skipped,omitempty"`
}

type Grep struct {
	Literal    bool   `json:"literal,omitempty" jsonschema:"Match pattern as plain text."`
	Pattern    string `json:"pattern" jsonschema:"Regular expression to search for (Go RE2 syntax), matched against each line."`
	Path       string `json:"path,omitempty" jsonschema:"File or folder to search, relative to the project root or absolute; default the project root."`
	Include    string `json:"include,omitempty" jsonschema:"Match relative paths (the basename for a single file), e.g. **/*.go or *.{ts,tsx}."`
	IgnoreCase bool   `json:"ignore_case,omitempty" jsonschema:"Match letters in either case."`
	FilesOnly  bool   `json:"files_only,omitempty" jsonschema:"Return only the files that match, not their lines."`
	Context    int    `json:"context,omitempty" jsonschema:"Lines to show before and after each matching line, at most 10."`
}

func (Grep) Constrain(s *jsonschema.Schema) {
	s.Properties["pattern"].MinLength = jsonschema.Ptr(1)
	s.Properties["context"].Minimum = jsonschema.Ptr(0.0)
	s.Properties["context"].Maximum = jsonschema.Ptr(float64(maxGrepContext))
}

type GrepOutput struct {
	SkippedTooLarge   int        `json:"skippedTooLarge,omitempty"`
	SkippedBinary     int        `json:"skippedBinary,omitempty"`
	ExcludedByInclude bool       `json:"excludedByInclude,omitempty"`
	Path              string     `json:"path"`
	Files             []GrepFile `json:"files"`
	Matches           int        `json:"matches"`
	Truncated         bool       `json:"truncated,omitempty"`
	Skipped           int        `json:"skipped,omitempty"`
}

type GrepFile struct {
	Path    string     `json:"path"`
	Matches int        `json:"matches"`
	Lines   []GrepLine `json:"lines,omitempty"`
}

type GrepLine struct {
	MatchColumn int    `json:"matchColumn,omitempty"`
	Shortened   bool   `json:"shortened,omitempty"`
	Line        int    `json:"line"`
	Text        string `json:"text"`
	Match       bool   `json:"match,omitempty"`
}

func (r *Provider) readTools() []kit.Spec {
	annotations := func(title string) tool.Annotations {
		return tool.Annotations{Title: title, ReadOnlyHint: true, DestructiveHint: new(false), OpenWorldHint: new(false)}
	}
	closed := " Credential files and the agent's own data are never read, even with the sandbox off."
	return []kit.Spec{{
		Name:        ToolReadFile,
		Description: "Read up to 2000 numbered lines. The line number and first tab are display only. Use nextOffset for more. Long lines may be shortened. Check finalNewline. Vision models can preview images and PDFs." + closed,
		InputSchema: kit.InputSchema[ReadFile](),
		Annotations: annotations("Read file"),
		Content:     r.readContent,
	}, {
		Name: ToolGlob,
		Description: "Find files by path pattern, newest first, skipping .git and what .gitignore ignores. " +
			"Use this, not find or ls in run_command, to find files." + closed,
		InputSchema: kit.InputSchema[Glob](),
		Annotations: annotations("Find files"),
		Content:     r.readContent,
	}, {
		Name:        ToolGrep,
		Description: "Search text by regex or literal. Skips .git, ignored paths, binaries and files over 8 MiB. Matches count lines. Check skipped and truncated. Use files_only for paths." + closed,
		InputSchema: kit.InputSchema[Grep](),
		Annotations: annotations("Search files"),
		Content:     r.readContent,
	}}
}

func (r *Provider) readContent(ctx context.Context, c tool.Call) (policy.Content, error) {
	caller, args := c.Caller, c.Arguments
	d, err := r.dirs(ctx, caller)
	if err != nil {
		return policy.Content{}, err
	}
	raw, _ := args["path"].(string)
	abs, err := readable(ctx, d, raw)
	if err != nil {
		return policy.Content{}, err
	}
	shown := d.display(abs)
	text := shown
	if pattern, _ := args["pattern"].(string); pattern != "" {
		text = pattern + " in " + shown
	}
	return policy.Content{Text: text, Match: strings.ToLower(shown), Folded: true}, nil
}

// Keep a bounded prefix but inspect the actual terminator, even when CRLF
// straddles two buffers or the last line is too long to display.
func readLine(br *bufio.Reader, limit int) (body, ending string, read int, err error) {
	var kept []byte
	var prevCR bool
	for {
		chunk, e := br.ReadSlice('\n')
		read += len(chunk)
		if room := limit - len(kept); room > 0 {
			kept = append(kept, chunk[:min(len(chunk), room)]...)
		}
		if e == bufio.ErrBufferFull {
			prevCR = chunk[len(chunk)-1] == '\r'
			continue
		}
		if e == nil {
			ending = "\n"
			if bytes.HasSuffix(chunk, []byte("\r\n")) || (len(chunk) == 1 && prevCR) {
				ending = "\r\n"
			}
		}
		kept = kept[:min(len(kept), read-len(ending))]
		return strings.ToValidUTF8(string(kept), ""), ending, read, e
	}
}

func readable(ctx context.Context, d dirs, raw string) (string, error) {
	abs, err := d.box.Canonical(ctx, d.abs(strings.TrimSpace(raw)))
	if err != nil {
		return "", err
	}
	if err := d.box.CheckRead(abs); err != nil {
		return "", fmt.Errorf("workspace: %s is closed to the read tools; if the task needs it, run a command so the user decides: %w", raw, err)
	}
	return abs, nil
}

// display is a path as tools show it: relative to the workspace when it is
// in it, whole otherwise.
func (d dirs) display(abs string) string {
	if !d.inWorkspace {
		return abs
	}
	for _, root := range d.roots {
		if sandbox.Within(root, abs) {
			rel, _ := filepath.Rel(root, abs)
			return filepath.ToSlash(rel)
		}
	}
	return abs
}

func (r *Provider) invokeRead(ctx context.Context, caller tool.Caller, tool string, args map[string]any) (kit.Result, error) {
	d, err := r.dirs(ctx, caller)
	if err != nil {
		return kit.Result{}, err
	}
	var out any
	switch tool {
	case ToolReadFile:
		visual := caller.Images && r.savePreview != nil
		result, err := readWithPreview(ctx, d, args, visual)
		if err != nil {
			return kit.Result{}, err
		}
		if len(result.previewData) > 0 {
			return r.preview(ctx, caller.Thread, result)
		}
		return kit.Result{Output: result}, nil
	case ToolGlob:
		out, err = glob(ctx, d, args)
	case ToolGrep:
		out, err = grep(ctx, d, args)
	default:
		err = fmt.Errorf("workspace: unknown tool %q", tool)
	}
	if err != nil {
		return kit.Result{}, err
	}
	return kit.Result{Output: out}, nil
}

func readFile(ctx context.Context, d dirs, args map[string]any) (ReadFileOutput, error) {
	return readWithPreview(ctx, d, args, false)
}
func readWithPreview(ctx context.Context, d dirs, args map[string]any, visual bool) (ReadFileOutput, error) {
	in, err := kit.DecodeArguments[ReadFile](args)
	if err != nil {
		return ReadFileOutput{}, err
	}
	abs, err := readable(ctx, d, in.Path)
	if err != nil {
		return ReadFileOutput{}, err
	}
	st, err := d.box.Stat(ctx, abs)
	if err != nil {
		return ReadFileOutput{}, fmt.Errorf("workspace: %w", err)
	}
	out := ReadFileOutput{Path: d.display(abs), Size: st.Size()}
	if st.IsDir() {
		return ReadFileOutput{}, fmt.Errorf("workspace: %s is a folder; list it with %s", out.Path, ToolGlob)
	}
	if !st.Mode().IsRegular() {
		return ReadFileOutput{}, fmt.Errorf("workspace: %s is not a regular file", out.Path)
	}
	f, err := d.box.Open(ctx, abs)
	if err != nil {
		return ReadFileOutput{}, fmt.Errorf("workspace: %w", err)
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, binarySniffSize)
	head, err := br.Peek(binarySniffSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return ReadFileOutput{}, err
	}
	mime, _, _ := strings.Cut(http.DetectContentType(head), ";")
	if len(in.Pages) > 0 && mime != "application/pdf" {
		return out, fmt.Errorf("pages applies only to PDF files")
	}
	if !isText(head) || mime == "application/pdf" {
		out.Binary = true
		out.MimeType = mime
		switch mime {
		case "application/pdf", "image/png", "image/gif", "image/jpeg", "image/webp":
			if !visual {
				out.Preview = "Image input unavailable; use a vision model or extract text in the sandbox."
				break
			}
			const capBytes = 20 << 20
			if st.Size() > capBytes {
				return out, fmt.Errorf("preview exceeds 20 MiB; extract a smaller file first")
			}
			out.previewData, err = io.ReadAll(io.LimitReader(br, capBytes+1))
			if err != nil || len(out.previewData) > capBytes {
				return out, fmt.Errorf("cannot read bounded preview")
			}
			out.Pages = in.Pages
		}
		return out, nil
	}
	if st.Size() <= maxFileBytes {
		data, err := io.ReadAll(io.LimitReader(br, maxFileBytes+1))
		if err != nil || len(data) > maxFileBytes {
			return out, fmt.Errorf("file changed during read; retry")
		}
		out.Version = sha(string(data))
		br = bufio.NewReader(bytes.NewReader(data))
	}
	if err := page(ctx, br, max(in.Offset, 1), cmp.Or(max(in.Limit, 0), maxReadLines), &out); err != nil {
		return ReadFileOutput{}, err
	}
	return out, nil
}

func finalNewline(text string) string {
	switch {
	case strings.HasSuffix(text, "\r\n"):
		return "CRLF"
	case strings.HasSuffix(text, "\n"):
		return "LF"
	default:
		return "none"
	}
}

func numberedLine(num int, line, ending string, n int) (string, bool) {
	runes := utf8.RuneCountInString(line)
	short := len(line)+len(ending) < n || runes > maxLineRunes
	if short {
		line = string([]rune(line)[:min(maxLineRunes, runes)]) + "…"
	}
	return fmt.Sprintf("%d\t%s%s", num, line, ending), short
}

func page(ctx context.Context, br *bufio.Reader, start, limit int, out *ReadFileOutput) error {
	var text strings.Builder
	var lastEnding string
	scanned, encoded := 0, 0
	full := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, ending, n, err := readLine(br, maxLineRunes*utf8.UTFMax)
		scanned += n
		if n > 0 {
			lastEnding = ending
			out.TotalLines++
			if num := out.TotalLines; num >= start && !full {
				row, short := numberedLine(num, line, ending, n)
				// Escaping alone can push a 256 KiB page over the JSON cap.
				// Stop before the first omitted row so nextOffset can resume it.
				if keep, size := prefix(row, maxStreamsBytes-encoded); keep < len(row) || text.Len()+len(row) > maxReadBytes {
					full = true
				} else {
					encoded += size
					text.WriteString(row)
					if short {
						out.ShortenedLines++
					}
					out.StartLine, out.EndLine = start, num
					full = num-start+1 >= limit
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if scanned > maxReadScan && full {
			if _, err := br.Peek(1); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return err
			}
			out.TotalLinesAtLeast = true
			break
		}
	}
	if out.TotalLines > 0 && start > out.TotalLines {
		return fmt.Errorf("workspace: %s has %d lines; offset %d is past its end", out.Path, out.TotalLines, start)
	}
	if !out.TotalLinesAtLeast {
		out.Size = int64(scanned)
		out.FinalNewline = finalNewline(lastEnding)
	}
	if out.EndLine < out.TotalLines || out.TotalLinesAtLeast {
		out.NextOffset = out.EndLine + 1
	}
	out.Text = text.String()
	return nil
}

func glob(ctx context.Context, d dirs, args map[string]any) (GlobOutput, error) {
	in, _ := kit.DecodeArguments[Glob](args)
	pattern, err := checkPattern(in.Pattern)
	if err != nil {
		return GlobOutput{}, fmt.Errorf("workspace: %w", err)
	}
	dir, err := readable(ctx, d, in.Path)
	if err != nil {
		return GlobOutput{}, err
	}
	type found struct {
		path string
		mod  time.Time
	}
	var all []found
	w := newWalker(ctx, d.box, dir)
	w.reaches = reaches(dir, pattern)
	err = w.walk(ctx, func(abs string, info fs.FileInfo) error {
		rel, _ := filepath.Rel(dir, abs)
		if matched, _ := doublestar.Match(pattern, filepath.ToSlash(rel)); matched {
			all = append(all, found{d.display(abs), info.ModTime()})
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return GlobOutput{}, err
	}
	slices.SortStableFunc(all, func(a, b found) int { return b.mod.Compare(a.mod) })
	out := GlobOutput{Path: d.display(dir), Files: []string{}, Skipped: w.skipped, Truncated: w.truncated || len(all) > maxGlobFiles}
	for _, f := range all[:min(len(all), maxGlobFiles)] {
		out.Files = append(out.Files, f.path)
	}
	return out, nil
}

func grep(ctx context.Context, d dirs, args map[string]any) (GrepOutput, error) {
	in, _ := kit.DecodeArguments[Grep](args)
	expr := in.Pattern
	if in.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if in.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return GrepOutput{}, fmt.Errorf("workspace: pattern: %w", err)
	}
	include := ""
	if in.Include != "" {
		if include, err = checkPattern(in.Include); err != nil {
			return GrepOutput{}, fmt.Errorf("workspace: include: %w", err)
		}
	}
	path, err := readable(ctx, d, in.Path)
	if err != nil {
		return GrepOutput{}, err
	}
	out := GrepOutput{Path: d.display(path), Files: []GrepFile{}}
	around := in.Context
	shown, remaining := 0, maxStreamsBytes
	var readErr error
	search := func(abs string, info fs.FileInfo) error {
		if out.Truncated {
			return errStopWalk
		}
		if include != "" {
			rel, _ := filepath.Rel(path, abs)
			if abs == path {
				rel = filepath.Base(abs)
			}
			if matched, _ := doublestar.Match(include, filepath.ToSlash(rel)); !matched {
				if abs == path {
					out.ExcludedByInclude = true
					out.Skipped++
				}
				return nil
			}
		}
		if info.Size() > maxGrepBytes {
			out.Skipped++
			out.SkippedTooLarge++
			return nil
		}
		f, kept, err := grepFile(ctx, d.box, abs, re, around, in.FilesOnly, maxGrepLines-shown)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			out.Skipped++
			if errors.Is(err, errBinaryFile) {
				out.SkippedBinary++
			} else {
				readErr = err
			}
			return nil
		}
		if f.Matches == 0 {
			return nil
		}
		// Reaching the limit exactly does not mean a result was omitted.
		if (in.FilesOnly && len(out.Files) >= maxGrepFiles) || (!in.FilesOnly && shown >= maxGrepLines) {
			out.Truncated = true
			return errStopWalk
		}
		f.Path = d.display(abs)
		// Count encoded bytes, including context and JSON escapes, so the
		// registry never has to replace a structured answer with a fragment.
		lines := f.Lines
		f.Lines = nil
		header, _ := json.Marshal(f)
		remaining -= len(header) + 16
		if remaining < 0 {
			out.Truncated = true
			return errStopWalk
		}
		for i, line := range lines {
			data, _ := json.Marshal(line)
			remaining -= len(data) + 1
			if remaining < 0 {
				lines = lines[:i]
				out.Truncated = true
				break
			}
		}
		f.Lines = lines
		out.Files = append(out.Files, f)
		out.Matches += f.Matches
		shown += kept
		if !in.FilesOnly && f.Matches > kept {
			out.Truncated = true
		}
		return nil
	}
	st, err := d.box.Stat(ctx, path)
	if err != nil {
		return GrepOutput{}, fmt.Errorf("workspace: %w", err)
	}
	if !st.IsDir() {
		if !st.Mode().IsRegular() {
			return GrepOutput{}, fmt.Errorf("workspace: %s is not a regular file", d.display(path))
		}
		if err := search(path, st); err != nil {
			return GrepOutput{}, err
		}
		if readErr != nil {
			return GrepOutput{}, fmt.Errorf("workspace: %s: %w", out.Path, readErr)
		}
		return out, nil
	}
	w := newWalker(ctx, d.box, path)
	if err := w.walk(ctx, search); err != nil && !errors.Is(err, errStopWalk) {
		return GrepOutput{}, err
	}
	out.Skipped += w.skipped
	out.Truncated = out.Truncated || w.truncated
	return out, nil
}

var errBinaryFile = errors.New("not a text file")

func grepFile(ctx context.Context, box sandbox.Box, path string, re *regexp.Regexp, around int, filesOnly bool, room int) (GrepFile, int, error) {
	f, err := box.Open(ctx, path)
	if err != nil {
		return GrepFile{}, 0, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, binarySniffSize)
	head, err := br.Peek(binarySniffSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return GrepFile{}, 0, err
	}
	if !isText(head) {
		return GrepFile{}, 0, errBinaryFile
	}
	var (
		out     GrepFile
		before  []GrepLine
		after   int
		printed int
		kept    int
	)
	for n := 1; ; n++ {
		line, err := br.ReadString('\n')
		if line == "" && err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return GrepFile{}, 0, err
		}
		text := line
		if strings.HasSuffix(line, "\n") {
			text = strings.TrimSuffix(line[:len(line)-1], "\r")
		}
		loc := re.FindStringIndex(text)
		match := loc != nil
		if match {
			out.Matches++
		}
		if !filesOnly {
			if match && kept >= room {
				break
			}
			g := grepLine(n, text, loc)
			switch {
			case match:
				for _, b := range before {
					if b.Line > printed {
						out.Lines = append(out.Lines, b)
					}
				}
				out.Lines = append(out.Lines, g)
				printed, after, kept, before = n, around, kept+1, nil
			case after > 0:
				out.Lines = append(out.Lines, g)
				printed, after = n, after-1
			case around > 0:
				before = append(before, g)
				if len(before) > around {
					before = before[1:]
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return GrepFile{}, 0, err
			}
			break
		}
	}
	return out, kept, nil
}

func isText(head []byte) bool {
	if bytes.IndexByte(head, 0) >= 0 {
		return false
	}
	for i := 0; i < utf8.UTFMax && len(head) > 0 && !utf8.Valid(head); i++ {
		head = head[:len(head)-1]
	}
	return utf8.Valid(head)
}

// Center a bounded excerpt on the first match. Keep complete UTF-8 runes
// without allocating a rune slice for a potentially multi-megabyte line.
func grepLine(number int, text string, loc []int) GrepLine {
	g := GrepLine{Line: number, Text: text, Match: loc != nil}
	if len(text) <= maxGrepRunes || utf8.RuneCountInString(text) <= maxGrepRunes {
		return g
	}
	g.Shortened = true
	start := 0
	if loc != nil {
		g.MatchColumn = 1 + utf8.RuneCountInString(text[:loc[0]])
		width := utf8.RuneCountInString(text[loc[0]:loc[1]])
		start = loc[0]
		for i := 0; i < (maxGrepRunes-width)/2 && start > 0; i++ {
			_, n := utf8.DecodeLastRuneInString(text[:start])
			start -= n
		}
	}
	end := start
	for i := 0; i < maxGrepRunes && end < len(text); i++ {
		_, n := utf8.DecodeRuneInString(text[end:])
		end += n
	}
	g.Text = text[start:end]
	if start > 0 {
		g.Text = "…" + g.Text
	}
	if end < len(text) {
		g.Text += "…"
	}
	return g
}
