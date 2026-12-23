package run

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
)

// Look for a concrete discrepancy, not just the word "async". A plain
// function can return an awaitable, so ask for a caller check, never reject
// the write. Only fixed guidance is sent, never matched source or user text.
var (
	asyncSignature = regexp.MustCompile(`\basync[ \t]+(?:(?:def|function)[ \t]+)?([a-zA-Z_][a-zA-Z0-9_]*)[ \t]*\(`)
	plainFunction  = regexp.MustCompile(`^[ \t]*(?:def|(?:export[ \t]+(?:default[ \t]+)?)?function)[ \t]+([a-zA-Z_][a-zA-Z0-9_]*)[ \t]*\(`)
)

func callerMismatch(names map[string]bool, it conversation.Item) bool {
	if it.Call == nil || it.Status != conversation.Done ||
		(it.Call.Tool != agent.WriteFileTool && it.Call.Tool != agent.EditFileTool) ||
		it.Call.Server != agent.WorkspaceProvider || it.Result == nil {
		return false
	}
	var file struct{ Path, Diff string }
	if json.Unmarshal(it.Result.Output, &file) != nil {
		return false
	}
	switch filepath.Ext(file.Path) {
	case ".py", ".js", ".ts", ".mjs", ".cjs", ".tsx", ".jsx":
	default:
		return false
	}
	code := file.Diff
	if it.Call.Tool == agent.WriteFileTool {
		var args struct{ Content string }
		if json.Unmarshal([]byte(it.Call.Arguments), &args) != nil {
			return false
		}
		code = args.Content
	}
	for line := range strings.Lines(code) {
		if it.Call.Tool == agent.EditFileTool {
			var added bool
			if line, added = strings.CutPrefix(line, "+"); !added {
				continue
			}
		}
		if m := plainFunction.FindStringSubmatch(line); m != nil && names[m[1]] {
			return true
		}
	}
	return false
}

func checkLatestWrite(request string, items []conversation.Item) bool {
	if !strings.Contains(request, "async") {
		return false
	}
	names := map[string]bool{}
	for _, m := range asyncSignature.FindAllStringSubmatch(request, -1) {
		names[m[1]] = true
	}
	if len(names) == 0 {
		return false
	}
	var batch string
	for _, it := range slices.Backward(items) {
		switch it.Kind {
		case conversation.ItemCompaction, conversation.ItemMemory:
			continue
		case conversation.ItemToolCall:
			if batch != "" && it.Response != batch {
				return false
			}
			batch = it.Response
			if callerMismatch(names, it) {
				return true
			}
		default:
			return false
		}
	}
	return false
}
