//go:build !linux

package main

import (
	"context"
	"path/filepath"

	"github.com/0xfakeSpike/ollupi/internal/harnessbox"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
)

// The local macOS probe applies its Seatbelt profile to the entire process.
type taskProvider struct{ harnessbox.Provider }

func (taskProvider) LocalFolders() bool { return true }
func taskSandbox(_ context.Context, home, _ string) (sandbox.Provider, func(), error) {
	return taskProvider{harnessbox.Provider{Dir: filepath.Join(home, "users")}}, func() {}, nil
}
