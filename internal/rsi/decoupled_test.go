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
		"github.com/0xfakeSpike/ollupi/agent",
		"github.com/0xfakeSpike/ollupi/app",
		"github.com/0xfakeSpike/ollupi/ask",
		"github.com/0xfakeSpike/ollupi/auth",
		"github.com/0xfakeSpike/ollupi/blob",
		"github.com/0xfakeSpike/ollupi/catalog",
		"github.com/0xfakeSpike/ollupi/cron",
		"github.com/0xfakeSpike/ollupi/device",
		"github.com/0xfakeSpike/ollupi/environment",
		"github.com/0xfakeSpike/ollupi/extract",
		"github.com/0xfakeSpike/ollupi/gateway",
		"github.com/0xfakeSpike/ollupi/host",
		"github.com/0xfakeSpike/ollupi/internal/harnessbox",
		"github.com/0xfakeSpike/ollupi/prompt",
		"github.com/0xfakeSpike/ollupi/router",
		"github.com/0xfakeSpike/ollupi/run",
		"github.com/0xfakeSpike/ollupi/sandbox",
		"github.com/0xfakeSpike/ollupi/schedule",
		"github.com/0xfakeSpike/ollupi/server",
		"github.com/0xfakeSpike/ollupi/shard",
		"github.com/0xfakeSpike/ollupi/tool",
		"github.com/0xfakeSpike/ollupi/usage",
		"github.com/0xfakeSpike/ollupi/workspace",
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
