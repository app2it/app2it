// Package testutil holds helpers shared by tests across packages.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/internal/container"
)

// RuntimeEnv overrides container runtime detection, e.g. "docker" or "podman".
const RuntimeEnv = container.RuntimeEnv

var (
	runtimeMu  sync.Mutex
	runtimeWhy error // why the last ContainerRuntime call found none
)

// ContainerRuntime returns the CLI used to run test containers, or "" when
// none is available. See container.Detect.
func ContainerRuntime() string {
	rt, why := container.DetectWithReason()
	runtimeMu.Lock()
	runtimeWhy = why
	runtimeMu.Unlock()
	return rt
}

// noRuntime is the skip reason when no container runtime is usable and the
// test's environment variable (envVar) is unset; it says why, so a runtime
// that is installed but not answering doesn't skip tests silently.
func noRuntime(envVar string) error {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	return fmt.Errorf("no container runtime available (%v) and %s not set", runtimeWhy, envVar)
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
// Any args follow the image, as the container's command.
func RunContainer(ctx context.Context, rt, image string, containerPort int, env map[string]string, args ...string) (*Container, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "app2it-test-" + hex.EncodeToString(b)

	run := []string{"run", "-d", "--rm", "--name", name,
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", port, containerPort)}
	for k, v := range env {
		run = append(run, "-e", k+"="+v)
	}
	run = append(append(run, image), args...)

	out, err := exec.CommandContext(ctx, rt, run...).CombinedOutput()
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
