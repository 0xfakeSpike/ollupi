package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/google/uuid"
)

type repositoryCloner interface {
	CloneRepository(ctx context.Context, repository, root, destination string) error
}

func (a *App) checkout(ctx context.Context, box sandbox.Box, w account.Workspace, environment string) (string, error) {
	if w.Root != "" && environment == w.Environment {
		dir, err := box.Directory(ctx, w.Root)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	slug := account.GitHubRepositoryKey(w.GitHubURL)
	roots := box.Roots()
	if slug == "" || len(roots) == 0 {
		return "", fmt.Errorf("%w: the repository or environment checkout folder is missing", ErrInvalidPath)
	}
	result := a.checkouts.DoChan(environment+"/"+slug, func() (any, error) {
		return checkoutRepository(ctx, box, w.GitHubURL, roots[0], slug)
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

func checkoutRepository(ctx context.Context, box sandbox.Box, url, root, slug string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	base, err := box.Directory(ctx, root)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "repositories", filepath.FromSlash(slug))
	canonical, err := box.Canonical(ctx, dir)
	if err != nil || canonical != dir {
		return "", fmt.Errorf("%w: the checkout path is not a directory under the environment root", ErrInvalidPath)
	}
	if _, err := box.Stat(ctx, dir); err == nil {
		return checkRepository(ctx, box, url, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	parent := filepath.Dir(dir)
	if err := repositoryCommand(ctx, box, base, "mkdir", "-p", "--", parent); err != nil {
		return "", err
	}
	stage := filepath.Join(parent, ".ollupi-clone-"+uuid.NewString())
	published := false
	defer func() {
		if published {
			return
		}
		cleanup, finish := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer finish()
		_ = repositoryCommand(cleanup, box, base, "rm", "-rf", "--", stage)
	}()
	if clone, ok := box.(repositoryCloner); ok {
		err = clone.CloneRepository(ctx, url, base, stage)
	} else {
		err = repositoryCommand(ctx, box, base, "git", "clone", "--", url, stage)
	}
	if err != nil {
		return "", fmt.Errorf("%w: could not clone %s in this environment: %v", ErrInvalidPath, slug, err)
	}
	if _, err := checkRepository(ctx, box, url, stage); err != nil {
		return "", err
	}
	if err := box.Move(ctx, stage, dir); err != nil {
		if kept, verify := checkRepository(ctx, box, url, dir); verify == nil {
			return kept, nil
		}
		return "", err
	}
	published = true
	return dir, nil
}

func checkRepository(ctx context.Context, box sandbox.Box, url, dir string) (string, error) {
	if _, err := box.Directory(ctx, dir); err != nil {
		return "", err
	}
	if _, err := box.Stat(ctx, filepath.Join(dir, ".git")); err != nil {
		return "", fmt.Errorf("%w: the existing checkout is missing Git metadata", ErrInvalidPath)
	}
	out, err := box.Run(ctx, sandbox.Command{Program: "git", Args: []string{"config", "--local", "--get", "remote.origin.url"}, Cwd: dir, Timeout: 15 * time.Second})
	if err != nil || out.ExitCode != 0 || !account.SameGitHubRepository(url, strings.TrimSpace(out.Stdout)) {
		return "", fmt.Errorf("%w: the existing checkout does not match this GitHub repository", ErrInvalidPath)
	}
	return dir, nil
}

func repositoryCommand(ctx context.Context, box sandbox.Box, cwd, program string, args ...string) error {
	out, err := box.Run(ctx, sandbox.Command{Program: program, Args: args, Cwd: cwd, Timeout: 2 * time.Minute,
		Env: map[string]string{"GIT_TERMINAL_PROMPT": "0"}})
	if err != nil {
		return err
	}
	if out.ExitCode != 0 {
		if program == "git" {
			return fmt.Errorf("git exited with status %d; check this environment's GitHub access and credentials", out.ExitCode)
		}
		return fmt.Errorf("%s exited with status %d", program, out.ExitCode)
	}
	return nil
}
