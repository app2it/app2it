package testutil

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"
)

// TestFlociEnv points AWS-emulation tests at a running Floci instead of
// starting a container, e.g. http://localhost:4566.
const TestFlociEnv = "APP2IT_TEST_FLOCI_URL"

// FlociImage is the Floci image used for container-backed tests.
const FlociImage = "docker.io/floci/floci:latest"

var (
	flociOnce      sync.Once
	flociURL       string
	flociContainer *Container
	flociErr       error
)

// FlociURL returns the endpoint of a Floci instance shared by the test
// binary, starting one with ContainerRuntime when TestFlociEnv is unset. It
// returns skip=true when neither is available.
func FlociURL() (url string, skip bool, err error) {
	flociOnce.Do(func() {
		if u := os.Getenv(TestFlociEnv); u != "" {
			flociURL = u
			return
		}
		rt := ContainerRuntime()
		if rt == "" {
			flociErr = errNoRuntime
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		flociContainer, flociErr = RunContainer(ctx, rt, FlociImage, 4566, nil)
		if flociErr != nil {
			return
		}
		flociURL = "http://" + flociContainer.Addr
		flociErr = waitForHTTP(ctx, flociURL)
	})
	if flociErr == errNoRuntime {
		return "", true, fmt.Errorf("no container runtime available and %s not set", TestFlociEnv)
	}
	return flociURL, false, flociErr
}

// StopFloci stops the shared container, if one was started.
func StopFloci() {
	if flociContainer != nil {
		if err := flociContainer.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "testutil:", err)
		}
	}
}

func waitForHTTP(ctx context.Context, url string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			err = fmt.Errorf("status %s", resp.Status)
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not become ready: %w", url, lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
