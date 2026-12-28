package builder

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/container"
)

// Defaults for ContainerExecutor: the Lambda runtime's own image, so glibc
// and native module prebuilds match production.
const (
	DefaultBuildImage    = "public.ecr.aws/lambda/nodejs:" + DefaultNode
	DefaultBuildPlatform = "linux/arm64"
)

// ContainerExecutor runs each build step in a fresh Linux container with the
// source directory bind-mounted at /workspace. It isolates builds from the
// host and produces Linux arm64 output, matching Lambda Web Functions.
type ContainerExecutor struct {
	Runtime  string // container CLI, from container.Detect()
	Image    string // replaces DefaultBuildImage; Python and other Node versions keep AWS's image
	Platform string // default DefaultBuildPlatform
	CPUs     string // e.g. "2"; empty for the runtime default
	Memory   string // e.g. "4G"; empty for the runtime default
	CacheDir string // host directory mounted as the npm cache; optional
}

// Run executes each step in its own container, streaming output to log.
// Cancelling ctx kills the running container.
func (e *ContainerExecutor) Run(ctx context.Context, spec BuildSpec, log io.Writer) error {
	if e.Runtime == "" {
		return errors.New("no container runtime configured")
	}
	if e.CacheDir != "" {
		// Container runtimes refuse to bind-mount a missing directory.
		if err := os.MkdirAll(e.CacheDir, 0o755); err != nil {
			return fmt.Errorf("create build cache dir: %w", err)
		}
	}
	for _, step := range spec.Steps {
		fmt.Fprintf(log, "\n$ %s\n", step)
		start := time.Now()
		if err := e.runStep(ctx, spec, step, log); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("%s: %w", step.Name, ctx.Err())
			}
			return fmt.Errorf("%s step failed (%s): %w", step.Name, step, err)
		}
		fmt.Fprintf(log, "# %s finished in %s\n", step.Name, time.Since(start).Round(100*time.Millisecond))
	}
	return nil
}

func (e *ContainerExecutor) runStep(ctx context.Context, spec BuildSpec, step Step, log io.Writer) error {
	name := "app2it-build-" + randomHex(6)
	args := []string{"run", "--rm", "--name", name,
		"--platform", firstNonEmpty(e.Platform, DefaultBuildPlatform),
		"-v", spec.Dir + ":/workspace", "-w", "/workspace",
		"--entrypoint", step.Cmd[0],
	}
	if e.CPUs != "" {
		args = append(args, "--cpus", e.CPUs)
	}
	if e.Memory != "" {
		args = append(args, "--memory", e.Memory)
	}
	if !container.IsApple(e.Runtime) {
		// Docker-style runtimes write bind-mounted files as the container
		// user; run as the host user so the build dir stays deletable.
		args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
			"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "512")
	}
	// Project variables first so the build's own settings win.
	env := append([]string{}, spec.Env...)
	env = append(env, "HOME=/tmp", "CI=true", "npm_config_update_notifier=false", "COREPACK_ENABLE_DOWNLOAD_PROMPT=0")
	if e.CacheDir != "" {
		args = append(args, "-v", e.CacheDir+":/cache")
		env = append(env, "npm_config_cache=/cache/npm", "COREPACK_HOME=/cache/corepack")
	}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	args = append(args, e.image(spec.Runtime))
	args = append(args, step.Cmd[1:]...)

	cmd := exec.CommandContext(ctx, e.Runtime, args...)
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.WaitDelay = 10 * time.Second
	cmd.Cancel = func() error {
		// Killing the CLI alone can leave the container running.
		container.Kill(e.Runtime, name)
		return cmd.Process.Kill()
	}
	return cmd.Run()
}

// image is the build image for a runtime, so the toolchain and native modules
// match what the app will run on.
func (e *ContainerExecutor) image(runtime string) string {
	if IsPython(runtime) {
		return "public.ecr.aws/lambda/python:" + strings.TrimPrefix(runtime, "python")
	}
	if v := AlternateNode(runtime); v != "" {
		return "public.ecr.aws/lambda/nodejs:" + v
	}
	return firstNonEmpty(e.Image, DefaultBuildImage)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
