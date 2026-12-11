package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

type repositoryCloner interface {
	CloneRepository(ctx context.Context, repository, root, destination string) error
}

func (a *App) checkout(ctx context.Context, box sandbox.Box, w account.Workspace, user, environment string) (string, error) {
	slug := account.GitHubRepositoryKey(w.GitHubURL)
	roots := box.Roots()
	if len(roots) == 0 {
		return "", fmt.Errorf("%w: the environment checkout folder is missing", ErrInvalidPath)
	}
	result := a.checkouts.DoChan(environment+"/"+slug, func() (any, error) {
		if w.Root != "" && environment == w.Environment {
			var current account.Workspace
			err := a.st.Read(ctx, func(r store.Reader) (err error) {
				current, err = r.Workspace(user, w.ID)
				return err
			})
			if err != nil {
				return "", err
			}
			if current.Root != "" && current.Environment == environment {
				dir, err := migrateRepository(ctx, box, current, roots[0], slug)
				if err != nil {
					return "", err
				}
				_, err = a.changeWorkspace(ctx, user, current.ID, func(_ store.Tx, latest *account.Workspace) error {
					if latest.Root != current.Root || latest.Environment != environment {
						return fmt.Errorf("workspace %s: %w", latest.Name, ErrCheckoutChanged)
					}
					latest.Root = ""
					return nil
				})
				return dir, err
			}
		}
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

// locateRepository resolves the active path without preparing a checkout.
func locateRepository(ctx context.Context, box sandbox.Box, w account.Workspace, environment string) (string, error) {
	if w.Root != "" && environment == w.Environment {
		dir, err := box.Directory(ctx, w.Root)
		if !errors.Is(err, fs.ErrNotExist) {
			return dir, err
		}
	}
	roots := box.Roots()
	if len(roots) == 0 {
		return "", fmt.Errorf("%w: the environment has no checkout folder", ErrInvalidPath)
	}
	_, dir, err := repositoryDestination(ctx, box, roots[0], account.GitHubRepositoryKey(w.GitHubURL))
	return dir, err
}

func repositoryPath(root, slug string) (string, error) {
	if slug == "" {
		return "", fmt.Errorf("%w: the repository checkout key is missing", ErrInvalidPath)
	}
	return filepath.Join(root, "repositories", filepath.FromSlash(slug)), nil
}

func repositoryDestination(ctx context.Context, box sandbox.Box, root, slug string) (string, string, error) {
	base, err := box.Directory(ctx, root)
	if err != nil {
		return "", "", err
	}
	dir, err := repositoryPath(base, slug)
	if err != nil {
		return "", "", err
	}
	canonical, err := box.Canonical(ctx, dir)
	if err != nil || canonical != dir {
		return "", "", fmt.Errorf("%w: the checkout path is not a directory under the environment root", ErrInvalidPath)
	}
	return base, dir, nil
}

const (
	repositoryCloneTimeout = 30 * time.Minute
	cloneIdleTimeout       = 5 * time.Minute
	cloneSampleInterval    = 15 * time.Second
)

var (
	errCloneStalled = fmt.Errorf("clone made no download progress for %s", cloneIdleTimeout)
	errCloneTimeout = fmt.Errorf("clone exceeded its %s time limit", repositoryCloneTimeout)
)

func checkoutRepository(ctx context.Context, box sandbox.Box, url, root, slug string) (string, error) {
	// Leave time after the transfer for the runner's checkout and origin verification.
	ctx, cancel := context.WithTimeout(ctx, repositoryCloneTimeout+time.Minute)
	defer cancel()
	base, dir, err := repositoryDestination(ctx, box, root, slug)
	if err != nil {
		return "", err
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
	if err := cloneRepository(ctx, box, url, base, stage); err != nil {
		return "", fmt.Errorf("%w: could not clone %s in this environment: %w", ErrInvalidPath, slug, err)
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

func cloneRepository(ctx context.Context, box sandbox.Box, url, base, stage string) error {
	deadline, stop := context.WithTimeoutCause(ctx, repositoryCloneTimeout, errCloneTimeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	done := make(chan struct{})
	lastGrowth := time.Now()
	go func() {
		defer close(done)
		ticker := time.NewTicker(cloneSampleInterval)
		defer ticker.Stop()
		var previous cloneSize
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				current, ok := sampleCloneSize(ctx, box, base, stage)
				if !ok {
					continue
				}
				if current.bytes > 0 && (current.pack != previous.pack || current.bytes > previous.bytes) {
					lastGrowth = time.Now()
				}
				previous = current
				if time.Since(lastGrowth) >= cloneIdleTimeout {
					cancel(errCloneStalled)
					return
				}
			}
		}
	}()
	var err error
	if clone, ok := box.(repositoryCloner); ok {
		err = clone.CloneRepository(ctx, url, base, stage)
	} else {
		err = timedRepositoryCommand(ctx, box, repositoryCloneTimeout, base, "git", "clone", "--", url, stage)
	}
	cause := context.Cause(ctx)
	cancel(nil)
	<-done // Finish any outstanding probe before the stage is published or removed.
	if cause != nil {
		return cause
	}
	return err
}

type cloneSize struct {
	pack  bool
	bytes int64
}

func sampleCloneSize(ctx context.Context, box sandbox.Box, base, stage string) (cloneSize, bool) {
	ctx, cancel := context.WithTimeout(ctx, cloneSampleInterval)
	defer cancel()
	packDir := filepath.Join(stage, ".git", "objects", "pack")
	entries, err := box.ReadDir(ctx, packDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Some remote runners preserve ENOENT only on stat.
		if _, err := box.Stat(ctx, packDir); !errors.Is(err, fs.ErrNotExist) {
			return cloneSize{}, false
		}
	}
	var size cloneSize
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "tmp_pack_") {
			info, err := entry.Info()
			if err != nil {
				return cloneSize{}, false
			}
			size.pack = true
			size.bytes += info.Size()
		}
	}
	if size.pack {
		return size, true
	}
	// Loose objects and working-tree checkout may grow without a temporary pack.
	out, err := box.Run(ctx, sandbox.Command{Program: "du", Args: []string{"-sk", stage}, Cwd: base, Timeout: cloneSampleInterval})
	if err != nil || out.ExitCode != 0 {
		_, statErr := box.Stat(ctx, stage)
		return cloneSize{}, errors.Is(statErr, fs.ErrNotExist)
	}
	fields := strings.Fields(out.Stdout)
	if len(fields) == 0 {
		return cloneSize{}, false
	}
	kib, err := strconv.ParseInt(fields[0], 10, 64)
	return cloneSize{bytes: kib * 1024}, err == nil && kib >= 0
}

// migrateRepository copies a standalone import before its old directory binding
// is cleared. The original stays available even if publication or saving fails.
func migrateRepository(parentCtx context.Context, box sandbox.Box, w account.Workspace, root, slug string) (string, error) {
	ctx, cancel := context.WithTimeout(parentCtx, 3*time.Minute)
	defer cancel()
	source, sourceErr := box.Directory(ctx, w.Root)
	if errors.Is(sourceErr, fs.ErrNotExist) {
		return checkoutRepository(parentCtx, box, w.GitHubURL, root, slug)
	}
	base, dir, err := repositoryDestination(ctx, box, root, slug)
	if err != nil {
		return "", err
	}
	const marker = "ollupi-imported-workspace"
	if sourceErr == nil && box.Same(ctx, source, dir) {
		return checkRepository(ctx, box, w.GitHubURL, dir)
	}
	if _, err := box.Stat(ctx, dir); err == nil {
		if b, err := sandbox.ReadFile(ctx, box, filepath.Join(dir, ".git", marker), 256); err == nil && string(b) == w.ID {
			return checkRepository(ctx, box, w.GitHubURL, dir)
		}
		return "", fmt.Errorf("%w: cannot migrate workspace %s: checkout already exists at %s", ErrInvalidPath, w.Name, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if sourceErr != nil {
		return "", fmt.Errorf("migrate workspace %s from %s: %w", w.Name, w.Root, sourceErr)
	}
	if sandbox.Within(source, dir) {
		return "", fmt.Errorf("%w: the managed checkout would be inside the imported workspace %s", ErrInvalidPath, source)
	}
	gitDir := filepath.Join(source, ".git")
	info, err := box.Stat(ctx, gitDir)
	canonicalGitDir, canonicalErr := box.Canonical(ctx, gitDir)
	if err != nil || !info.IsDir() || canonicalErr != nil || canonicalGitDir != gitDir {
		return "", fmt.Errorf("%w: workspace %s needs a standalone Git checkout at %s", ErrInvalidPath, w.Name, source)
	}
	if _, err := box.Stat(ctx, filepath.Join(gitDir, "objects", "info", "alternates")); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: workspace %s has shared Git objects; make its checkout self-contained first", ErrInvalidPath, w.Name)
	}
	if _, err := checkRepository(ctx, box, w.GitHubURL, source); err != nil {
		return "", fmt.Errorf("migrate workspace %s: %w", w.Name, err)
	}
	parent := filepath.Dir(dir)
	if err := repositoryCommand(ctx, box, base, "mkdir", "-p", "--", parent); err != nil {
		return "", err
	}
	stage := filepath.Join(parent, ".ollupi-import-"+uuid.NewString())
	defer func() {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer done()
		_ = repositoryCommand(cleanup, box, base, "rm", "-rf", "--", stage)
	}()
	if err := repositoryCommand(ctx, box, base, "cp", "-pPR", "--", source, stage); err != nil {
		return "", fmt.Errorf("copy imported workspace %s: %w", w.Name, err)
	}
	if _, err := checkRepository(ctx, box, w.GitHubURL, stage); err != nil {
		return "", err
	}
	top, err := box.Run(ctx, sandbox.Command{Program: "git", Args: []string{"rev-parse", "--show-toplevel"}, Cwd: stage, Timeout: 15 * time.Second})
	if err != nil || top.ExitCode != 0 || !box.Same(ctx, stage, strings.TrimSuffix(top.Stdout, "\n")) {
		return "", fmt.Errorf("%w: workspace %s does not have a self-contained working tree", ErrInvalidPath, w.Name)
	}
	// A retry may follow a successful publish that was interrupted before the
	// database update. Identify our copy without claiming an unrelated checkout.
	markerPath := filepath.Join(stage, ".git", marker)
	if _, err := box.Stat(ctx, markerPath); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: workspace %s already contains the migration marker", ErrInvalidPath, w.Name)
	}
	if canonical, err := box.Canonical(ctx, markerPath); err != nil || canonical != markerPath {
		return "", fmt.Errorf("%w: unsafe checkout migration marker path", ErrInvalidPath)
	}
	if err := box.WriteFile(ctx, markerPath, []byte(w.ID), 0600); err != nil {
		return "", err
	}
	if _, err := box.Stat(ctx, dir); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: managed checkout appeared at %s during migration", ErrInvalidPath, dir)
	}
	if err := box.Move(ctx, stage, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// Git and runner diagnostics can contain remote URLs with embedded credentials.
var checkoutDiagnosticURL = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://\S+`)

func checkoutDiagnostic(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return clipRunes(checkoutDiagnosticURL.ReplaceAllString(line, "[URL]"), 512)
}

func checkRepository(ctx context.Context, box sandbox.Box, url, dir string) (string, error) {
	if _, err := box.Directory(ctx, dir); err != nil {
		return "", err
	}
	if _, err := box.Stat(ctx, filepath.Join(dir, ".git")); err != nil {
		return "", fmt.Errorf("%w: the existing checkout is missing Git metadata", ErrInvalidPath)
	}
	out, err := box.Run(ctx, sandbox.Command{Program: "git", Args: []string{"config", "--local", "--get", "remote.origin.url"}, Cwd: dir, Timeout: 15 * time.Second})
	if err != nil {
		return "", fmt.Errorf("%w: could not read remote.origin.url with git config: %s", ErrInvalidPath, checkoutDiagnostic(err.Error()))
	}
	origin := strings.TrimSpace(out.Stdout)
	stderr := strings.TrimSpace(out.Stderr)
	// A missing key makes git config --get exit 1 without any output.
	if origin == "" && (out.ExitCode == 0 || (out.ExitCode == 1 && stderr == "")) {
		return "", fmt.Errorf("%w: the existing checkout has no remote.origin.url configured", ErrInvalidPath)
	}
	if out.ExitCode != 0 {
		msg := fmt.Sprintf("git config --local --get remote.origin.url exited with status %d", out.ExitCode)
		if detail := checkoutDiagnostic(cmp.Or(stderr, origin)); detail != "" {
			msg += ": " + detail
		}
		return "", fmt.Errorf("%w: %s", ErrInvalidPath, msg)
	}
	if !account.SameGitHubRepository(url, origin) {
		return "", fmt.Errorf("%w: the existing checkout does not match this GitHub repository", ErrInvalidPath)
	}
	return dir, nil
}

func repositoryCommand(ctx context.Context, box sandbox.Box, cwd, program string, args ...string) error {
	return timedRepositoryCommand(ctx, box, 2*time.Minute, cwd, program, args...)
}

func timedRepositoryCommand(ctx context.Context, box sandbox.Box, timeout time.Duration, cwd, program string, args ...string) error {
	out, err := box.Run(ctx, sandbox.Command{Program: program, Args: args, Cwd: cwd, Timeout: timeout,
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
