package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/tool"
)

type dirs struct {
	box   sandbox.Box
	roots []string
	// inWorkspace is whether roots is the conversation's workspace. A path
	// in it is shown relative to it, so a client finds the file under the
	// current checkout. Without a workspace
	// a path is shown whole: the client has no root to join it to.
	inWorkspace bool
}

func (r *Provider) dirs(ctx context.Context, caller tool.Caller) (dirs, error) {
	box, err := r.boxes(ctx, caller.User, caller.Environment)
	if err != nil {
		return dirs{}, fmt.Errorf("workspace: the environment of the conversation: %w", err)
	}
	if caller.Root == "" {
		return dirs{box: box, roots: box.Roots()}, nil
	}
	root, err := box.Directory(ctx, caller.Root)
	if err != nil {
		return dirs{}, err
	}
	if root != caller.Root {
		return dirs{}, fmt.Errorf("workspace: the project directory %q now resolves to %q; add its new location as a workspace", caller.Root, root)
	}
	if err := box.Check(root); err != nil {
		return dirs{}, err
	}
	return dirs{box: box, roots: []string{root}, inWorkspace: true}, nil
}

func (d dirs) abs(path string) string {
	switch {
	case path == "":
		return d.roots[0]
	case filepath.IsAbs(path):
		return path
	}
	return filepath.Join(d.roots[0], path)
}

func (d dirs) resolve(ctx context.Context, requested string) (string, error) {
	resolved, err := d.box.Directory(ctx, d.abs(requested))
	if err != nil {
		return "", err
	}
	if d.contains(resolved) {
		return resolved, nil
	}
	return "", fmt.Errorf("workspace: directory %q is outside the command directories: work_dir must be in %s", requested, d.allowed())
}

func (d dirs) contains(path string) bool {
	return slices.ContainsFunc(d.roots, func(root string) bool { return sandbox.Within(root, path) })
}

func (d dirs) allowed() string { return strings.Join(d.roots, " or ") }

// checkWrite asks the box, and tells a path that is merely in the wrong place
// where files can go. The box may refuse others, such as a protected file.
func (d dirs) checkWrite(path string) error {
	err := d.box.CheckWrite(d.roots, path)
	if err != nil && !d.contains(path) {
		return fmt.Errorf("%w; files can be written in %s, and temporary ones belong there too: remove them when done", err, d.allowed())
	}
	return err
}
