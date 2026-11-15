// Package container detects and drives a local OCI container CLI: Apple's
// `container` on macOS, or docker, podman, or nerdctl elsewhere. All of them
// accept the Docker-style `run` flags app2it uses.
package container

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// RuntimeEnv overrides detection, e.g. "docker" or "podman".
const RuntimeEnv = "APP2IT_CONTAINER_RUNTIME"

// Detect returns the container CLI to use, or "" when none is available. On
// macOS Apple's `container` is preferred; elsewhere the first of docker,
// podman, or nerdctl whose daemon or service is reachable.
func Detect() string {
	if rt := os.Getenv(RuntimeEnv); rt != "" {
		if _, err := exec.LookPath(rt); err == nil {
			return rt
		}
		return ""
	}
	candidates := []string{"docker", "podman", "nerdctl"}
	if runtime.GOOS == "darwin" {
		candidates = append([]string{"container"}, candidates...)
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c); err == nil && ready(c) {
			return c
		}
	}
	return ""
}

// IsApple reports whether rt is Apple's container CLI, which maps file
// ownership in bind mounts to the host user and so needs no --user flag.
func IsApple(rt string) bool {
	return filepath.Base(rt) == "container"
}

// runCommand runs a command and returns its combined output; tests replace it.
var runCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	return cmd.CombinedOutput()
}

// readyArgs picks a probe each runtime supports: docker reports a server
// version, Apple's container lists containers only when its API server
// answers (its `system status` misreports a running server in 1.7), and podman and nerdctl
// (which lack a uniform Server.Version) answer `info` only when reachable.
func readyArgs(rt string) []string {
	switch {
	case IsApple(rt):
		return []string{"ls", "--quiet"}
	case filepath.Base(rt) == "docker":
		return []string{"version", "--format", "{{.Server.Version}}"}
	default:
		return []string{"info"}
	}
}

// Ready reports whether the runtime's daemon or system service answers.
func Ready(ctx context.Context, rt string) error {
	args := readyArgs(rt)
	desc := filepath.Base(rt) + " " + strings.Join(args, " ")
	out, err := runCommand(ctx, rt, args...)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", desc, ctx.Err())
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 200 {
				line = line[:200]
			}
			return fmt.Errorf("%s: %w: %s", desc, err, line)
		}
	}
	return fmt.Errorf("%s: %w", desc, err)
}

// ready reports whether the runtime's daemon or system service is up.
func ready(rt string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return Ready(ctx, rt) == nil
}

// Kill stops a running container by name, ignoring "not found" errors.
func Kill(rt, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, rt, "kill", name).Run()
}
