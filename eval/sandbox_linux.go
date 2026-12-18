package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/sandbox/workspacerunner"
)

// Both runners speak the managed workspace protocol. The Linux runner
// serves exactly one task directory, which the Harbor verifier reads in place.
type taskProvider struct{ *workspacerunner.Workspace }

func (taskProvider) LocalFolders() bool { return true }

func taskSandbox(ctx context.Context, _, dir string) (sandbox.Provider, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	path := os.Getenv("OLLUPI_LINUX_SANDBOX_BIN")
	if path == "" {
		path = filepath.Join(filepath.Dir(exe), "ollupi-sandbox-linux")
	}
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("sandbox binary must be an absolute path")
	}
	var secret [32]byte
	rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	args := []string{"-root", dir, "-supervised"}
	env := []string{"OLLUPI_SANDBOX_TOKEN=" + token}
	switch os.Getenv("OLLUPI_EVAL_PROFILE") {
	case "", "strict":
	case "container":
		args = append(args, "-harbor-container")
		for _, key := range []string{"HOME", "http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "no_proxy"} {
			if val := os.Getenv(key); val != "" {
				env = append(env, key+"="+val)
			}
		}
	default:
		return nil, nil, fmt.Errorf("unknown OLLUPI_EVAL_PROFILE")
	}
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stderr = os.Stderr
	// EOF also shuts down the runner when the agent dies without running defers.
	control, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	ready, err := cmd.StdoutPipe()
	if err != nil {
		control.Close()
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, nil, err
	}
	closeRunner := func() {
		control.Close()
		t := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
		defer t.Stop()
		_ = cmd.Wait()
	}
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(setup, func() { _ = ready.Close() })
	addr, err := bufio.NewReader(ready).ReadString('\n')
	stop()
	if err != nil {
		closeRunner()
		return nil, nil, fmt.Errorf("runner did not start: %w", err)
	}
	client, err := workspacerunner.New(addr[:len(addr)-1], token, "Linux task sandbox")
	if err != nil {
		closeRunner()
		return nil, nil, err
	}
	return taskProvider{client}, closeRunner, nil
}
