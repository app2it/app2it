// Package container detects and drives a local OCI container CLI: Apple's
// `container` on macOS, or docker, podman, or nerdctl elsewhere. All of them
// accept the Docker-style `run` flags appit uses.
package container

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// RuntimeEnv overrides detection, e.g. "docker" or "podman".
const RuntimeEnv = "APPIT_CONTAINER_RUNTIME"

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

// ready reports whether the runtime's daemon or system service is up.
func ready(rt string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"info"}
	if IsApple(rt) {
		args = []string{"system", "status"}
	}
	return exec.CommandContext(ctx, rt, args...).Run() == nil
}

// Kill stops a running container by name, ignoring "not found" errors.
func Kill(rt, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, rt, "kill", name).Run()
}
