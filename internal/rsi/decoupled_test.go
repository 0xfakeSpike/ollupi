package rsi

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The RSI reads the runtime through its data contract (store, account,
// conversation, memory), the snapshot format and pkg utilities. It must not
// grow a dependency on the runtime's implementation: that is the boundary
// between a consumer and the product, and this test keeps it honest without
// needing a directory layer.
func TestTheRsiDoesNotImportTheRuntime(t *testing.T) {
	forbidden := []string{
		"github.com/ollupi/ollupi/agent",
		"github.com/ollupi/ollupi/app",
		"github.com/ollupi/ollupi/ask",
		"github.com/ollupi/ollupi/auth",
		"github.com/ollupi/ollupi/blob",
		"github.com/ollupi/ollupi/catalog",
		"github.com/ollupi/ollupi/cron",
		"github.com/ollupi/ollupi/device",
		"github.com/ollupi/ollupi/environment",
		"github.com/ollupi/ollupi/extract",
		"github.com/ollupi/ollupi/gateway",
		"github.com/ollupi/ollupi/host",
		"github.com/ollupi/ollupi/internal/harnessbox",
		"github.com/ollupi/ollupi/prompt",
		"github.com/ollupi/ollupi/router",
		"github.com/ollupi/ollupi/run",
		"github.com/ollupi/ollupi/sandbox",
		"github.com/ollupi/ollupi/schedule",
		"github.com/ollupi/ollupi/server",
		"github.com/ollupi/ollupi/shard",
		"github.com/ollupi/ollupi/tool",
		"github.com/ollupi/ollupi/usage",
		"github.com/ollupi/ollupi/workspace",
	}
	// The package and the binary built from it are one side of the boundary.
	for _, root := range []string{".", "../../cmd/ollupi-rsi"} {
		checkImports(t, root, forbidden)
	}
}

func checkImports(t *testing.T, root string, forbidden []string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			used, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			for _, bad := range forbidden {
				if used == bad || strings.HasPrefix(used, bad+"/") {
					t.Errorf("%s imports %s: the RSI must depend on the data contract, not the runtime", path, used)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
