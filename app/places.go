package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/products"
	"github.com/0xfakeSpike/ollupi/store"
)

// place is a workspace as a person reaches its files: the box of its
// environment and the folder that is its root there. A scratch workspace's
// folder is the environment's own, as its box names it.
type place struct {
	workspace account.Workspace
	box       sandbox.Box
	root      string
}

type workspaceEnvironmentKey struct{}

// InWorkspaceEnvironment selects a checkout for workspace file and terminal
// methods. Legacy callers may omit the environment and use the default.
func InWorkspaceEnvironment(ctx context.Context, environment string) context.Context {
	if environment == "" {
		return ctx
	}
	return context.WithValue(ctx, workspaceEnvironmentKey{}, environment)
}

type checkoutUse int

const (
	locateCheckout checkoutUse = iota
	prepareCheckout
)

func (a *App) workspaceAndEnvironment(ctx context.Context, user, workspace string) (w account.Workspace, env account.Environment, err error) {
	requested, _ := ctx.Value(workspaceEnvironmentKey{}).(string)
	err = a.st.Read(ctx, func(r store.Reader) error {
		var err error
		w, err = r.Workspace(user, workspace)
		if err != nil {
			return err
		}
		env, err = workspaceEnvironment(r, user, w, requested)
		return err
	})
	return w, env, err
}

func workspaceEnvironment(r store.Reader, user string, w account.Workspace, requested string) (account.Environment, error) {
	if requested == "" {
		requested = w.Environment
	}
	if !w.RepositoryProject() && requested != w.Environment {
		return account.Environment{}, fmt.Errorf("%w: workspace %s is a folder of another environment", ErrInvalidEnvironment, w.Name)
	}
	return environmentOf(r, user, requested)
}

func (a *App) place(ctx context.Context, user, workspace string, use checkoutUse) (place, error) {
	w, env, err := a.workspaceAndEnvironment(ctx, user, workspace)
	if err != nil {
		return place{}, err
	}
	box, err := a.envs.In(ctx, user, env.ID)
	if err != nil {
		return place{}, err
	}
	root := w.Root
	product := products.ForWorkspace(w.Kind)
	switch {
	case product.Managed() && product.Folder == "":
		return place{}, fmt.Errorf("%s has no project folder", product.Name)
	case product.Folder != "" && root == "":
		root, err = a.prepareFolder(ctx, user, w, box, product.Folder)
	case w.RepositoryProject() && use == prepareCheckout:
		root, err = a.checkout(ctx, box, w, user, env.ID)
		if err == nil {
			root, err = box.Directory(ctx, root)
		}
	case w.RepositoryProject():
		root, err = locateRepository(ctx, box, w, env.ID)
	default:
		if w.Scratch() {
			roots := box.Roots()
			if len(roots) == 0 {
				return place{}, fmt.Errorf("the environment of workspace %s names no folder of its own", w.Name)
			}
			root = roots[0]
		}
		root, err = box.Directory(ctx, root)
	}
	if err != nil {
		return place{}, err
	}
	w.Root, w.Environment = root, env.ID
	return place{workspace: w, box: box, root: root}, nil
}

// Keep a managed folder inside its environment so a confined runner can serve it.
func (a *App) prepareFolder(ctx context.Context, user string, w account.Workspace, box sandbox.Box, folder string) (string, error) {
	roots := box.Roots()
	if len(roots) == 0 {
		return "", fmt.Errorf("%w: no environment folder for %s", ErrInvalidPath, w.Name)
	}
	dir := filepath.Join(roots[0], folder)
	canonical, err := box.Canonical(ctx, dir)
	if err != nil {
		return "", err
	}
	if canonical != dir {
		return "", fmt.Errorf("%w: the managed folder resolves outside its expected location", ErrInvalidPath)
	}
	if err := box.CheckWrite(roots, dir); err != nil {
		return "", err
	}
	// MakeDir can race another first access, and some providers report an
	// untyped error for an existing directory. Verify the resulting directory.
	createErr := box.MakeDir(ctx, dir)
	root, err := box.Directory(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("prepare the managed folder: %w", errors.Join(createErr, err))
	}
	if root != dir {
		return "", fmt.Errorf("%w: the managed folder changed location", ErrInvalidPath)
	}
	_, err = a.changeWorkspace(ctx, user, w.ID, func(_ store.Tx, latest *account.Workspace) error {
		latest.Root = root
		return nil
	})
	return root, err
}

// ResolveWorkspace returns a display path from metadata alone. An environment
// whose root is unknown can still be used through the file and execution APIs.
func (a *App) ResolveWorkspace(ctx context.Context, user, workspace string) (account.Workspace, error) {
	w, env, err := a.workspaceAndEnvironment(ctx, user, workspace)
	if err != nil {
		return account.Workspace{}, err
	}
	if !products.ForWorkspace(w.Kind).Managed() && (w.Root == "" || w.Environment != env.ID) {
		w.Root = a.envs.Root(user, env)
		if w.RepositoryProject() && w.Root != "" {
			w.Root, err = repositoryPath(w.Root, account.GitHubRepositoryKey(w.GitHubURL))
		}
	}
	w.Environment = env.ID
	return w, err
}

// PrepareWorkspace locates a repository checkout or binds a managed directory for file tools.
func (a *App) PrepareWorkspace(ctx context.Context, th store.Thread, w account.Workspace) (account.Workspace, error) {
	if !w.RepositoryProject() && !(products.ForWorkspace(w.Kind).Folder != "" && w.Root == "") {
		return w, nil
	}
	p, err := a.place(InWorkspaceEnvironment(ctx, th.Environment), th.User, w.ID, prepareCheckout)
	return p.workspace, err
}

// path is rel, a slash-separated path relative to the root, in the box;
// one that leaves the workspace, through a symlink too, is refused. An
// empty rel is the root.
func (p place) path(ctx context.Context, rel string) (string, error) {
	local := filepath.FromSlash(rel)
	if local != "" && !filepath.IsLocal(local) {
		return "", fmt.Errorf("%w: %q is not a path inside the workspace", ErrInvalidPath, rel)
	}
	abs, err := p.box.Canonical(ctx, filepath.Join(p.root, local))
	if err != nil {
		return "", err
	}
	if !sandbox.Within(p.root, abs) {
		return "", fmt.Errorf("%w: %q leads out of the workspace", ErrInvalidPath, rel)
	}
	return abs, nil
}

// relative is abs, a path in the workspace, as a slash-separated path
// relative to its root.
func (p place) relative(abs string) string {
	rel, err := filepath.Rel(p.root, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(strings.TrimPrefix(rel, "./"))
}

// WorkspaceReadme reads only an existing project's root README, without cloning.
func (a *App) WorkspaceReadme(ctx context.Context, user, id string) (string, error) {
	w, _, err := a.workspaceAndEnvironment(ctx, user, id)
	if err != nil {
		return "", err
	}
	if w.Kind != account.ProjectWorkspace || w.Archived != nil {
		return "", fmt.Errorf("expected an active project workspace")
	}
	p, err := a.place(ctx, user, id, locateCheckout)
	if err != nil {
		return "", err
	}
	for _, name := range []string{"README.md", "readme.md", "Readme.md"} {
		path, err := p.path(ctx, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if path != filepath.Join(p.root, name) {
			return "", ErrInvalidPath
		}
		info, err := p.box.Stat(ctx, path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := sandbox.ReadFile(ctx, p.box, path, 1<<20)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return string(data), err
	}
	return "", nil
}
