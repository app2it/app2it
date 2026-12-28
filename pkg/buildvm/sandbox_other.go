//go:build !linux

package buildvm

import (
	"context"
	"errors"
)

var errNotLinux = errors.New("hosted builds run on Linux")

// RunSandboxed and HostedAgent need Linux network namespaces.
func RunSandboxed(context.Context, []string) int { return 1 }
func HostedAgent(context.Context) error          { return errNotLinux }
