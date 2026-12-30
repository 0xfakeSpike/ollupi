package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ollupi/ollupi/internal/harnessbox"
	"github.com/ollupi/ollupi/pkg/sandbox"
	"github.com/ollupi/ollupi/policy"
	"github.com/ollupi/ollupi/tool"
	"github.com/ollupi/ollupi/tool/kit"
)

func readFixture(t *testing.T) (root string, call func(name string, args map[string]any) (any, error), content func(name string, args map[string]any) (policy.Content, error)) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, secrets := filepath.Join(base, "p"), filepath.Join(base, "secrets")
	files := map[string]string{
		"p/.git/HEAD":           "ref: main\n",
		"p/.gitignore":          "build/\n*.log\n!keep.log\n",
		"p/src/a.go":            "package a\n\nfunc A() {}\n",
		"p/src/b.go":            "package a\n\n// TODO one\nfunc B() {}\n// todo two\n",
		"p/src/view.tsx":        "export const V = 1\n",
		"p/src/.gitignore":      "gen.go\n",
		"p/src/gen.go":          "package a // TODO generated\n",
		"p/build/out.go":        "package out // TODO built\n",
		"p/debug.log":           "TODO log\n",
		"p/keep.log":            "TODO kept\n",
		"p/lines.txt":           "one\ntwo\nthree\nfour\nfive\n",
		"secrets/key.txt":       "TODO secret\n",
		"p/docs/notes.md":       "# Notes\n",
		"p/docs/deep/readme.md": "deep\n",
	}
	for name, body := range files {
		path := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "image.png"), []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), 0o644)
	if err := os.Symlink(filepath.Join(secrets, "key.txt"), filepath.Join(root, "src", "key.txt")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(root, "src", "a.go"), old, old)

	box, err := harnessbox.New(root, secrets)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{Boxes: sandbox.Fixed(box)})
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := r.Tools(context.Background())
	spec := map[string]kit.Spec{}
	for _, s := range specs {
		spec[s.Name] = s
	}
	ctx, caller := context.Background(), tool.Caller{Root: root}
	call = func(name string, args map[string]any) (any, error) {
		res, err := r.Invoke(ctx, tool.Call{Caller: caller, Tool: name, Arguments: args})
		return res.Output, err
	}
	content = func(name string, args map[string]any) (policy.Content, error) {
		return spec[name].Content(ctx, tool.Call{Caller: caller, Arguments: args})
	}
	for _, name := range []string{ToolReadFile, ToolGlob, ToolGrep} {
		if a := spec[name].Annotations; !a.ReadOnlyHint || a.OpenWorld() || spec[name].Prepare != nil {
			t.Fatalf("%s is not a plain read-only tool: %+v", name, a)
		}
	}
	return root, call, content
}

func TestReadFile(t *testing.T) {
	root, call, content := readFixture(t)
	out, err := call(ToolReadFile, map[string]any{"path": "lines.txt", "offset": 2, "limit": 2})
	if got := out.(ReadFileOutput); err != nil || got.Text != "2\ttwo\n3\tthree\n" || got.StartLine != 2 || got.EndLine != 3 || got.TotalLines != 5 {
		t.Fatalf("window: %v %+v", err, out)
	}
	out, err = call(ToolReadFile, map[string]any{"path": filepath.Join(root, "src/a.go")})
	if got := out.(ReadFileOutput); err != nil || got.Path != "src/a.go" || !strings.HasPrefix(got.Text, "1\tpackage a\n") || got.TotalLines != 3 {
		t.Fatalf("absolute path: %v %+v", err, out)
	}
	out, err = call(ToolReadFile, map[string]any{"path": "image.png"})
	if got := out.(ReadFileOutput); err != nil || !got.Binary || got.FinalNewline != "" || got.MimeType != "image/png" || got.Text != "" {
		t.Fatalf("binary: %v %+v", err, out)
	}
	for _, bad := range []map[string]any{
		{"path": "src/key.txt"},
		{"path": "../secrets/key.txt"},
		{"path": "lines.txt", "offset": 9},
		{"path": "src"},
		{"path": "missing.txt"},
	} {
		if out, err := call(ToolReadFile, bad); err == nil {
			t.Errorf("%v read: %+v", bad, out)
		}
	}
	if c, err := content(ToolReadFile, map[string]any{"path": "SRC/../src/A.go"}); err != nil || c.Match != "src/a.go" {
		t.Errorf("permission content: %+v %v", c, err)
	}
	if _, err := content(ToolReadFile, map[string]any{"path": "src/key.txt"}); err == nil {
		t.Error("permission content of a closed file")
	}
}

func TestGlob(t *testing.T) {
	_, call, content := readFixture(t)
	out, err := call(ToolGlob, map[string]any{"pattern": "**/*.go"})
	if got := out.(GlobOutput); err != nil || strings.Join(got.Files, " ") != "src/b.go src/a.go" || got.Skipped != 1 {
		t.Fatalf("**/*.go, newest first, ignored files left out, the closed link counted: %v %+v", err, out)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "*.{log,txt}"})
	if got := out.(GlobOutput); strings.Join(got.Files, " ") != "keep.log lines.txt" && strings.Join(got.Files, " ") != "lines.txt keep.log" {
		t.Errorf("braces and a re-included file: %+v", got)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "**/*.md", "path": "docs"})
	if got := out.(GlobOutput); len(got.Files) != 2 || got.Path != "docs" {
		t.Errorf("a folder: %+v", got)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "*"})
	if got := out.(GlobOutput); strings.Contains(strings.Join(got.Files, " "), "/") || got.Skipped != 0 {
		t.Errorf("* reads only the top folder, so the closed link in src is never reached: %+v", got)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "docs/*.md"})
	if got := out.(GlobOutput); strings.Join(got.Files, " ") != "docs/notes.md" {
		t.Errorf("docs/*.md stays in docs: %+v", got)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "{docs/deep,src}/*.{md,tsx}"})
	if got := out.(GlobOutput); strings.Join(got.Files, " ") != "src/view.tsx docs/deep/readme.md" && strings.Join(got.Files, " ") != "docs/deep/readme.md src/view.tsx" {
		t.Errorf("a folder path inside braces: %+v", got)
	}
	out, _ = call(ToolGlob, map[string]any{"pattern": "*", "path": "src"})
	if got := out.(GlobOutput); strings.Contains(strings.Join(got.Files, " "), "key.txt") || got.Skipped != 1 {
		t.Errorf("a link into a closed folder is skipped and counted: %+v", got)
	}
	if c, err := content(ToolGlob, map[string]any{"pattern": "*.go", "path": "src"}); err != nil || c.Match != "src" || c.Text != "*.go in src" {
		t.Errorf("permission content: %+v %v", c, err)
	}
}

func TestGrep(t *testing.T) {
	root, call, _ := readFixture(t)
	out, err := call(ToolGrep, map[string]any{"pattern": "todo", "ignore_case": true, "files_only": true})
	got := out.(GrepOutput)
	var names []string
	for _, f := range got.Files {
		names = append(names, f.Path)
	}
	if err != nil || strings.Join(names, " ") != "keep.log src/b.go" || got.Matches != 3 {
		t.Fatalf("files only, in path order, ignored and closed files left out: %v %+v", err, got)
	}
	out, _ = call(ToolGrep, map[string]any{"pattern": "TODO", "path": "src", "include": "*.go", "context": 1})
	got = out.(GrepOutput)
	if len(got.Files) != 1 || got.Matches != 1 {
		t.Fatalf("include: %+v", got)
	}
	want := []GrepLine{{Line: 2, Text: ""}, {Line: 3, Text: "// TODO one", Match: true}, {Line: 4, Text: "func B() {}"}}
	if lines := got.Files[0].Lines; len(lines) != len(want) || lines[0] != want[0] || lines[1] != want[1] || lines[2] != want[2] {
		t.Errorf("context lines: %+v", lines)
	}
	out, err = call(ToolGrep, map[string]any{"pattern": "two", "path": filepath.Join(root, "lines.txt")})
	if got := out.(GrepOutput); err != nil || len(got.Files) != 1 || got.Files[0].Lines[0].Line != 2 {
		t.Errorf("one file: %v %+v", err, out)
	}
	if _, err := call(ToolGrep, map[string]any{"pattern": "("}); err == nil {
		t.Error("an invalid expression searched")
	}
}

func TestIgnoreRules(t *testing.T) {
	f := parseIgnore("", "# comment\n/top.txt\nnode_modules/\n*.tmp\n!keep.tmp\ndocs/**/draft.md\n")
	g := &ignores{top: "/r", patterns: append(f, parseIgnore("sub", "local.txt\n")...)}
	for path, want := range map[string]bool{
		"/r/top.txt": true, "/r/a/top.txt": false, "/r/node_modules": true, "/r/a/x.tmp": true, "/r/keep.tmp": false,
		"/r/docs/a/b/draft.md": true, "/r/docs/draft.md": true, "/r/sub/local.txt": true, "/r/local.txt": false,
	} {
		if got := g.ignored(path, path == "/r/node_modules"); got != want {
			t.Errorf("%s ignored = %v", path, got)
		}
	}
	if g.ignored("/r/node_modules", false) {
		t.Error("a folder-only rule matched a file")
	}
}

func TestReadLineKeepsAtMostItsLimit(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 100_000)+"\nnext\n"), 16)
	line, ending, n, err := readLine(br, 10)
	if err != nil || line != strings.Repeat("x", 10) || n != 100_001 || ending != "\n" {
		t.Fatalf("a long line: %q %d %v", line, n, err)
	}
	if line, ending, _, err := readLine(br, 10); err != nil || line != "next" || ending != "\n" {
		t.Errorf("the next line: %q %v", line, err)
	}
}

func TestReadFileShortensALineWithoutBreaks(t *testing.T) {
	root, call, _ := readFixture(t)
	if err := os.WriteFile(filepath.Join(root, "one-line.txt"), []byte(strings.Repeat("y", 1<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := call(ToolReadFile, map[string]any{"path": "one-line.txt"})
	got := out.(ReadFileOutput)
	if err != nil || got.TotalLines != 1 || utf8.RuneCountInString(got.Text) > maxLineRunes+8 || got.FinalNewline != "none" || got.ShortenedLines != 1 || !strings.HasSuffix(got.Text, "…") {
		t.Errorf("%v: %d lines, %d characters shown", err, got.TotalLines, utf8.RuneCountInString(got.Text))
	}
}

func TestReadFileEndings(t *testing.T) {
	root, call, _ := readFixture(t)
	for _, tc := range []struct{ data, text, end string }{
		{"", "", "none"}, {"4.7.1", "1\t4.7.1", "none"},
		{"4.7.1\n", "1\t4.7.1\n", "LF"},
		{"\r\n", "1\t\r\n", "CRLF"},
		{"x\n\n", "1\tx\n2\t\n", "LF"},
		{"x\r\r\ny\r", "1\tx\r\r\n2\ty\r", "none"},
		{"中文\nend\r\n", "1\t中文\n2\tend\r\n", "CRLF"},
	} {
		if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(tc.data), 0644); err != nil {
			t.Fatal(err)
		}
		raw, err := call(ToolReadFile, map[string]any{"path": "VERSION"})
		if err != nil {
			t.Fatal(err)
		}
		got := raw.(ReadFileOutput)
		if got.Text != tc.text || got.FinalNewline != tc.end || got.Size != int64(len(tc.data)) || got.NextOffset != 0 || got.ShortenedLines != 0 {
			t.Errorf("%q: %+v", tc.data, got)
		}
	}
	var got ReadFileOutput
	if err := page(t.Context(), bufio.NewReaderSize(strings.NewReader("a\nb\r\n"), 16), 1, 1, &got); err != nil || got.FinalNewline != "CRLF" || got.NextOffset != 2 || got.Text != "1\ta\n" {
		t.Errorf("first window: %+v %v", got, err)
	}
	for _, size := range []int{15, 8191, 8192} {
		line := strings.Repeat("x", size) + "\r\n"
		got = ReadFileOutput{}
		if err := page(t.Context(), bufio.NewReaderSize(strings.NewReader(line), 16), 1, 1, &got); err != nil || got.FinalNewline != "CRLF" || !strings.HasSuffix(got.Text, "\r\n") {
			t.Errorf("boundary %d: %+v %v", size, got, err)
		}
	}
}

func TestReadFileEscapedPageResumesAtFirstOmittedLine(t *testing.T) {
	data := strings.Repeat(strings.Repeat("<", maxLineRunes)+"\n", 150)
	first := 1
	for first <= 150 {
		var got ReadFileOutput
		if err := page(t.Context(), bufio.NewReader(strings.NewReader(data)), first, maxReadLines, &got); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil || len(raw) > 1<<20 || got.StartLine != first || got.EndLine < first || got.TotalLines != 150 || got.FinalNewline != "LF" {
			t.Fatalf("invalid page at %d, %d bytes: %v", first, len(raw), err)
		}
		if got.EndLine == 150 {
			if got.NextOffset != 0 {
				t.Fatal("unexpected next page")
			}
			break
		}
		if got.NextOffset != got.EndLine+1 {
			t.Fatal("lost row")
		}
		first = got.NextOffset
	}
}

func TestReadFilePartialScanDoesNotInferFinalNewline(t *testing.T) {
	chunk := strings.Repeat("x", 1<<20)
	var parts []io.Reader
	for range maxReadScan / len(chunk) {
		parts = append(parts, strings.NewReader(chunk))
	}
	parts = append(parts, strings.NewReader("\nlast"))
	var got ReadFileOutput
	if err := page(t.Context(), bufio.NewReader(io.MultiReader(parts...)), 1, 1, &got); err != nil || !got.TotalLinesAtLeast || got.FinalNewline != "" || got.NextOffset != 2 || got.ShortenedLines != 1 {
		t.Errorf("partial: %v %+v", err, got)
	}
}

func TestGrepFeedback(t *testing.T) {
	root, call, _ := readFixture(t)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	search := func(path, include string) GrepOutput {
		t.Helper()
		res, err := call(ToolGrep, map[string]any{"path": path, "pattern": "target", "include": include})
		if err != nil {
			t.Fatal(err)
		}
		return res.(GrepOutput)
	}
	write("hit.txt", strings.Repeat("中", 600)+"target"+strings.Repeat("文", 600))
	got := search("hit.txt", "*.txt")
	if got.Matches != 1 || len(got.Files) != 1 || len(got.Files[0].Lines) != 1 {
		t.Fatal(got)
	}
	line := got.Files[0].Lines[0]
	if line.MatchColumn != 601 || !line.Shortened || !strings.Contains(line.Text, "target") || !utf8.ValidString(line.Text) {
		t.Fatal(line)
	}
	if g := search("hit.txt", "*.go"); !g.ExcludedByInclude || g.Skipped != 1 || g.Matches != 0 {
		t.Fatal(g)
	}
	write("binary.txt", strings.Repeat("x", 4500)+"\x00target")
	if g := search("binary.txt", ""); g.SkippedBinary != 1 || g.Skipped != 1 || g.Matches != 0 {
		t.Fatal(g)
	}
	write("big.txt", "target"+strings.Repeat("x", maxGrepBytes))
	if g := search("big.txt", ""); g.SkippedTooLarge != 1 || g.Skipped != 1 || g.Matches != 0 {
		t.Fatal(g)
	}
	if g := search(".", "*.txt"); g.SkippedTooLarge != 1 || g.SkippedBinary != 1 || g.Skipped < 2 || g.Matches != 1 {
		t.Fatal(g)
	}
	for _, n := range []int{maxGrepLines, maxGrepLines + 1} {
		write("many.txt", strings.Repeat("target\n", n))
		g := search("many.txt", "")
		if g.Truncated != (n > maxGrepLines) || len(g.Files) != 1 || len(g.Files[0].Lines) != maxGrepLines {
			t.Fatalf("%d hits: %d, truncated %t", n, g.Matches, g.Truncated)
		}
	}
	write("escaped.txt", strings.Repeat("target\n"+strings.Repeat(strings.Repeat("<", 500)+"\n", 10), 200))
	out, err := call(ToolGrep, map[string]any{"path": "escaped.txt", "pattern": "target", "context": 10})
	data, _ := json.Marshal(out)
	if err != nil || !out.(GrepOutput).Truncated || len(data) > 1<<20 {
		t.Fatalf("large reply: %v %d", err, len(data))
	}
}
