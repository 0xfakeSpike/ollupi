package products

import (
	"go/build"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Include each runtime package's own tests and all their production dependencies.
// Tests that exercise a particular product profile belong with that product.
func TestRuntimeDoesNotImportProducts(t *testing.T) {
	const module = "github.com/0xfakeSpike/ollupi/"
	roots := []string{"run", "agent", "prompt", "schedule", "conversation", "extract", "tool/builtin/conversations"}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(dir string) {
		if seen[dir] {
			return
		}
		seen[dir] = true
		pkg, err := build.ImportDir(filepath.Join("..", dir), build.ImportComment)
		if err != nil {
			t.Fatal(err)
		}
		imports := pkg.Imports
		if slices.Contains(roots, dir) {
			imports = slices.Concat(imports, pkg.TestImports, pkg.XTestImports)
		}
		for _, path := range imports {
			dep, ok := strings.CutPrefix(path, module)
			if !ok {
				continue
			}
			switch {
			case slices.Contains([]string{"products", "app", "host", "gateway"}, strings.Split(dep, "/")[0]),
				dep == "tool/builtin/hub", dep == "tool/builtin/radar":
				t.Errorf("runtime package %s depends on %s", dir, dep)
			default:
				visit(dep)
			}
		}
	}
	for _, dir := range roots {
		visit(dir)
	}
}
