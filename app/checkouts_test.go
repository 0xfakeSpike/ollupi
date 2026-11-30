package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

type checkoutTestBox struct {
	sandbox.Box
	fail   bool
	clones int
}

func (b *checkoutTestBox) CloneRepository(ctx context.Context, url, root, destination string) error {
	b.clones++
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	if b.fail {
		return errors.New("test: clone interrupted")
	}
	if err := repositoryCommand(ctx, b, root, "git", "init", "--quiet", destination); err != nil {
		return err
	}
	return repositoryCommand(ctx, b, destination, "git", "remote", "add", "origin", url)
}

func TestCheckoutReusesAnExistingRepositoryAndCleansUpFailure(t *testing.T) {
	ctx := context.Background()
	local := must[sandbox.Box](t)(harnessbox.New(t.TempDir()))
	t.Cleanup(func() { local.Close() })
	b := &checkoutTestBox{Box: local, fail: true}
	const url = "https://github.com/owner/project"
	const slug = "owner/project"
	root := b.Roots()[0]
	want := filepath.Join(root, "repositories", filepath.FromSlash(slug))
	if _, err := checkoutRepository(ctx, b, url, root, slug); err == nil {
		t.Fatal("an interrupted clone succeeded")
	}
	entries, err := os.ReadDir(filepath.Dir(want))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the interrupted clone left files: %v, %v", entries, err)
	}
	b.fail = false
	if got := must[string](t)(checkoutRepository(ctx, b, url, root, slug)); got != want {
		t.Fatalf("checkout = %q, want %q", got, want)
	}
	marker := filepath.Join(want, "uncommitted.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := must[string](t)(checkoutRepository(ctx, b, url, root, slug)); got != want || b.clones != 2 {
		t.Fatalf("did not reuse checkout: %q after %d clone attempts", got, b.clones)
	}
	if _, err := os.Stat(marker); errors.Is(err, fs.ErrNotExist) {
		t.Fatal("reusing the checkout lost an uncommitted file")
	}
	if _, err := checkoutRepository(ctx, b, "https://github.com/owner/another", root, slug); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("reused a different repository: %v", err)
	}
}
