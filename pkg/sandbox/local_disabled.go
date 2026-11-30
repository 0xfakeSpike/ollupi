//go:build !local_sandbox

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
)

const (
	LocalAvailable     = false
	LocalName          = "This computer"
	ModeWorkspaceWrite = "workspace-write"
	ModeFullAccess     = "full-access"
)

var errLocalUnavailable = errors.New("in-process sandbox unavailable: configure an external sandbox provider")

// Local remains available as a compatibility type for library callers. It
// fails closed in a protocol-only build.
type Local struct {
	Dir    string
	Folder func(context.Context, Env) (string, error)
	Config Config
}

type Config struct {
	Mode                           string
	Roots, ExtraWritable, DenyRead []string
	EnvMarker                      string
	HideEnv                        []string
}

func (Local) Name() string                           { return LocalName }
func (Local) Check(json.RawMessage) error            { return errLocalUnavailable }
func (Local) Open(context.Context, Env) (Box, error) { return nil, errLocalUnavailable }
func (Local) Remove(context.Context, Env) error      { return errLocalUnavailable }
func New(Config) (Box, error)                        { return nil, errLocalUnavailable }
func Here() (Box, error)                             { return nil, errLocalUnavailable }
