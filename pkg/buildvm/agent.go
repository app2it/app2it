// Package buildvm runs each build in a disposable EC2 VM without AWS credentials.
package buildvm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/appit-platform/appit/pkg/builder"
)

const MaxHeader = 1 << 20
const DefaultWorkspaceLimit int64 = 10 << 30

type Job struct {
	Steps   []builder.Step `json:"steps"`
	Env     []string       `json:"env"`
	Timeout time.Duration  `json:"timeout"`
	Limit   int64          `json:"limit"`
}

// RunAgent is the fixed SSH command in the build AMI. stdout carries only the
// output tar; stderr carries live build logs. Secrets never enter shell argv.
func RunAgent(ctx context.Context, in io.Reader, out, logs io.Writer, workDir string) error {
	br := bufio.NewReaderSize(in, MaxHeader+1)
	header, err := br.ReadSlice('\n')
	if err != nil {
		return errors.New("invalid build header")
	}
	if len(header) > MaxHeader {
		return errors.New("build header too large")
	}
	var job Job
	if err := json.Unmarshal(header, &job); err != nil {
		return errors.New("invalid build job")
	}
	if job.Timeout <= 0 || job.Timeout > time.Hour || job.Limit <= 0 || job.Limit > DefaultWorkspaceLimit {
		return errors.New("invalid build limits")
	}
	if len(job.Steps) == 0 {
		return errors.New("empty build plan")
	}
	for _, step := range job.Steps {
		if len(step.Cmd) == 0 || step.Cmd[0] == "" {
			return errors.New("empty build command")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, job.Timeout)
	defer cancel()
	dir, err := os.MkdirTemp(workDir, "job-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := ReadArchive(inContext(ctx, br), dir, job.Limit); err != nil {
		return fmt.Errorf("receive source: %w", err)
	}
	executor := &builder.LocalExecutor{}
	if err := executor.Run(ctx, builder.BuildSpec{Dir: dir, Steps: job.Steps, Env: job.Env}, logs); err != nil {
		return err
	}
	return WriteArchive(dir, out, job.Limit)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func inContext(ctx context.Context, r io.Reader) io.Reader { return contextReader{ctx, r} }
