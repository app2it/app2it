// Package testutil holds helpers shared by tests across packages.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// RuntimeEnv overrides container runtime detection, e.g. "docker" or "podman".
const RuntimeEnv = "APPIT_CONTAINER_RUNTIME"

// ContainerRuntime returns the CLI used to run test containers, or "" when
// none is available. On macOS Apple's `container` is preferred; elsewhere the
// first of docker, podman, or nerdctl on PATH is used. All of them accept the
// same `run -d --rm --name -e -p` flags this package relies on.
func ContainerRuntime() string {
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
		if _, err := exec.LookPath(c); err == nil && runtimeReady(c) {
			return c
		}
	}
	return ""
}

// runtimeReady reports whether the runtime's daemon or system service is up.
func runtimeReady(rt string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"info"}
	if rt == "container" {
		args = []string{"system", "status"}
	}
	return exec.CommandContext(ctx, rt, args...).Run() == nil
}

// Container is a running test container with one published TCP port.
type Container struct {
	Runtime string
	Name    string
	// Addr is the host address of the published port, e.g. 127.0.0.1:54321.
	Addr string
}

// RunContainer starts image detached with the given env, publishing
// containerPort on a free localhost port. The container is removed on Stop.
func RunContainer(ctx context.Context, rt, image string, containerPort int, env map[string]string) (*Container, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "appit-test-" + hex.EncodeToString(b)

	args := []string{"run", "-d", "--rm", "--name", name,
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", port, containerPort)}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, image)

	out, err := exec.CommandContext(ctx, rt, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s run %s: %w: %s", rt, image, err, strings.TrimSpace(string(out)))
	}
	return &Container{Runtime: rt, Name: name, Addr: fmt.Sprintf("127.0.0.1:%d", port)}, nil
}

// Stop kills the container; --rm removes it.
func (c *Container) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, c.Runtime, "kill", c.Name).CombinedOutput(); err != nil {
		return fmt.Errorf("%s kill %s: %w: %s", c.Runtime, c.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find free port: %w", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
