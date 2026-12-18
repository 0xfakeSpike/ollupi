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
	"github.com/0xfakeSpike/ollupi/sandbox/macrunner"
)

// Both runners speak the managed workspace protocol. The Linux runner
// serves exactly one task directory, which the Harbor verifier reads in place.
type taskProvider struct{ *macrunner.Workspace }

func (taskProvider) LocalFolders() bool { return true }
func (taskProvider) Name() string       { return "Linux task sandbox" }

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
	cmd := exec.Command(path, "-root", dir, "-supervised")
	cmd.Env = []string{"OLLUPI_SANDBOX_TOKEN=" + token}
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
	client, err := macrunner.NewWorkspace(addr[:len(addr)-1], token)
	if err != nil {
		closeRunner()
		return nil, nil, err
	}
	return taskProvider{client}, closeRunner, nil
}
