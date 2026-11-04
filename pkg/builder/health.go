package builder

import (
	"context"

	"github.com/appit-platform/appit/internal/container"
)

// Ready reports whether the container runtime answers (platform health, D90).
func (e *ContainerExecutor) Ready(ctx context.Context) error {
	return container.Ready(ctx, e.Runtime)
}

// Ready always succeeds: local builds need nothing beyond this process.
func (e *LocalExecutor) Ready(context.Context) error { return nil }
