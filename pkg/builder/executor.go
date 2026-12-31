package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// BuildSpec is one build to run.
type BuildSpec struct {
	ProjectID    string // resource tags for isolated remote builds
	DeploymentID string
	Runtime      string   // Plan.LambdaRuntime: what to build with ("" = the default)
	Dir          string   // source directory, also the working directory
	Steps        []Step   // run in order; the first failure stops the build
	Env          []string // project environment variables, "KEY=value"
	Secrets      []string // names in Env whose values stay out of the log
}

// Executor runs build steps. Implementations decide where and how isolated.
type Executor interface {
	Run(ctx context.Context, spec BuildSpec, log io.Writer) error
}

// LocalExecutor runs builds as child processes on this machine.
//
// It is NOT a sandbox: build scripts run with this process's privileges and
// network access. It must be replaced by an isolated executor before app2it
// builds code from untrusted users.
type LocalExecutor struct {
	// CacheDir holds the npm cache shared between builds. Optional.
	CacheDir string
}

// Run executes each step, streaming combined output to log. Cancelling ctx
// kills the step's whole process tree.
func (e *LocalExecutor) Run(ctx context.Context, spec BuildSpec, log io.Writer) error {
	home := filepath.Join(spec.Dir, ".app2it-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(home)

	// Here, not only in the control plane: a hosted build's output is also
	// kept in the AWS account's own logs.
	if mask := newSecretMask(log, spec.Env, spec.Secrets); len(mask.patterns) > 0 {
		defer mask.Flush()
		log = mask
	}

	// Project variables come first so the build's own settings win.
	env := append([]string{}, spec.Env...)
	env = append(env, "PATH="+os.Getenv("PATH"), "HOME="+home, "CI=true", "npm_config_update_notifier=false")
	if e.CacheDir != "" {
		env = append(env, "npm_config_cache="+e.CacheDir)
	}

	for _, step := range spec.Steps {
		fmt.Fprintf(log, "\n$ %s\n", step)
		start := time.Now()
		cmd := exec.CommandContext(ctx, step.Cmd[0], step.Cmd[1:]...)
		cmd.Dir = spec.Dir
		cmd.Env = env
		cmd.Stdout = log
		cmd.Stderr = log
		cmd.WaitDelay = 5 * time.Second
		killProcessGroupOnCancel(cmd)
		// ErrWaitDelay: the step succeeded, and something it left running still
		// holds the log.
		if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
			if ctx.Err() != nil {
				return fmt.Errorf("%s: %w", step.Name, ctx.Err())
			}
			return fmt.Errorf("%s step failed (%s): %w", step.Name, step, err)
		}
		fmt.Fprintf(log, "# %s finished in %s\n", step.Name, time.Since(start).Round(100*time.Millisecond))
	}
	return nil
}
