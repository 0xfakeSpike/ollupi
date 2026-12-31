package rsi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Check is one way a task's result is judged. A command runs in the worktree
// and passes on exit 0; a file check reads a path and passes when every
// condition set on it holds: equals, contains, and absent (the text must not
// appear).
type Check struct {
	Kind     string   `json:"kind"` // command | file
	Name     string   `json:"name,omitempty"`
	Argv     []string `json:"argv,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	Timeout  int      `json:"timeout,omitempty"` // seconds
	Path     string   `json:"path,omitempty"`
	Contains string   `json:"contains,omitempty"`
	Absent   string   `json:"absent,omitempty"`
	Equals   string   `json:"equals,omitempty"`
}

// CheckResult is what one check observed.
type CheckResult struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Passed bool   `json:"passed"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// RunChecks parses and runs a task's checks in work. It returns the results,
// whether any check existed, whether all of them passed, and the score
// (passed / total). A malformed check list is an error; a check that fails is
// a result.
func RunChecks(ctx context.Context, work string, raw json.RawMessage) ([]CheckResult, bool, bool, float64, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" {
		return nil, false, false, 0, nil
	}
	var checks []Check
	if err := json.Unmarshal(raw, &checks); err != nil {
		return nil, false, false, 0, fmt.Errorf("rsi: checks: %w", err)
	}
	results := make([]CheckResult, 0, len(checks))
	for i, c := range checks {
		name := c.Name
		if name == "" {
			name = fmt.Sprintf("%s-%d", c.Kind, i+1)
		}
		results = append(results, runCheck(ctx, work, name, c))
	}
	if len(results) == 0 {
		return nil, false, false, 0, nil
	}
	passed := 0
	for _, r := range results {
		if r.Passed {
			passed++
		}
	}
	return results, len(results) > 0, passed == len(results), float64(passed) / float64(len(results)), nil
}

func runCheck(ctx context.Context, work, name string, c Check) CheckResult {
	result := CheckResult{Name: name, Kind: c.Kind}
	switch c.Kind {
	case "command":
		if len(c.Argv) == 0 {
			result.Error = "command check has no argv"
			return result
		}
		dir, err := within(work, cmpOr(c.Cwd, "."))
		if err != nil {
			result.Error = err.Error()
			return result
		}
		timeout := time.Duration(c.Timeout) * time.Second
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		cmdCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, c.Argv[0], c.Argv[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		result.Output = clip(string(out), maxCheckOutput)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		result.Passed = true
		return result
	case "file":
		path, err := within(work, c.Path)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		body, err := os.ReadFile(path)
		if err != nil {
			result.Error = err.Error()
			return result
		}
		result.Output = clip(string(body), maxCheckOutput)
		text := string(body)
		pass := true
		if c.Equals != "" {
			pass = pass && text == c.Equals
		}
		if c.Contains != "" {
			pass = pass && strings.Contains(text, c.Contains)
		}
		if c.Absent != "" {
			pass = pass && !strings.Contains(text, c.Absent)
		}
		result.Passed = pass
		return result
	default:
		result.Error = "unknown check kind " + c.Kind
		return result
	}
}

func within(root, rel string) (string, error) {
	if rel == "" {
		rel = "."
	}
	rel = filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("rsi: %q is outside the worktree", rel)
	}
	return filepath.Join(root, rel), nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// maxCheckOutput and maxOutput keep one result readable and one database row
// small. The full output of a long run is not kept anywhere else.
const (
	maxCheckOutput = 8 * 1024
	maxOutput      = 32 * 1024
)

// clip keeps the head and the tail and counts the runes it cut, so a failure
// at the end of a long log is still visible.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	head, tail := n/4, n-n/4
	return string(r[:head]) + fmt.Sprintf("\n… [%d runes cut] …\n", len(r)-n) + string(r[len(r)-tail:])
}
