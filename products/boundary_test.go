package products

import (
	"go/build"
	"path/filepath"
	"strings"
	"testing"
)

// Walk production imports, including indirect dependencies. Integration tests
// may install the application profile without coupling the runtime to it.
func TestRuntimeDoesNotImportProducts(t *testing.T) {
	const module = "github.com/0xfakeSpike/ollupi/"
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
		for _, path := range pkg.Imports {
			dep, ok := strings.CutPrefix(path, module)
			if !ok {
				continue
			}
			switch strings.Split(dep, "/")[0] {
			case "products", "app", "host", "gateway":
				t.Errorf("runtime package %s depends on %s", dir, dep)
			default:
				visit(dep)
			}
		}
	}
	for _, dir := range []string{"run", "agent", "prompt", "schedule", "conversation", "extract"} {
		visit(dir)
	}
}
