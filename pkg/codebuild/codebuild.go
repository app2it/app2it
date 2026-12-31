// Package codebuild runs each build in its own AWS CodeBuild VM (Lambda
// MicroVM compute). Source and results move through signed S3 addresses.
// See docs/design/codebuild-builds.md.
package codebuild

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	logtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
)

// MaxTimeout keeps a build within the one-hour life of the credentials that
// sign its addresses.
const MaxTimeout = 50 * time.Minute

const (
	imageRepository = "aws/codebuild/amazonlinux-aarch64-lambda-microvm-standard"
	maxLog          = 1 << 20
	maxResult       = 4 << 30 // S3 accepts at most 5 GiB in one upload
	agentRefresh    = 12 * time.Hour
	minTimeout      = 5 // minutes; CodeBuild's minimum
)

// buildspec downloads and verifies the agent. The addresses are variables, so
// CodeBuild doesn't print them.
const buildspec = `{"version":"0.2","phases":{"build":{"commands":[` +
	`"curl -sSf --retry 3 -o /usr/local/bin/app2it-build-agent \"$APP2IT_AGENT_URL\" && ` +
	`echo \"$APP2IT_AGENT_SHA256  /usr/local/bin/app2it-build-agent\" | sha256sum -c --quiet && ` +
	`chmod 755 /usr/local/bin/app2it-build-agent && /usr/local/bin/app2it-build-agent hosted"]}}}`

// API is the part of CodeBuild the executor uses.
type API interface {
	StartBuild(context.Context, *codebuild.StartBuildInput, ...func(*codebuild.Options)) (*codebuild.StartBuildOutput, error)
	StopBuild(context.Context, *codebuild.StopBuildInput, ...func(*codebuild.Options)) (*codebuild.StopBuildOutput, error)
	BatchGetBuilds(context.Context, *codebuild.BatchGetBuildsInput, ...func(*codebuild.Options)) (*codebuild.BatchGetBuildsOutput, error)
	BatchGetProjects(context.Context, *codebuild.BatchGetProjectsInput, ...func(*codebuild.Options)) (*codebuild.BatchGetProjectsOutput, error)
}

// LogsAPI reads a build's log.
type LogsAPI interface {
	GetLogEvents(context.Context, *cloudwatchlogs.GetLogEventsInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetLogEventsOutput, error)
}

// Transfer opens access to a few keys of the transfer bucket.
type Transfer interface {
	Open(ctx context.Context, name string, keys ...string) (Session, error)
}

// Session reaches only the keys it was opened for, for an hour.
type Session interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	SignGet(ctx context.Context, key string, valid time.Duration) (string, error)
	// SignPost allows one form upload of at most max bytes.
	SignPost(ctx context.Context, key string, max int64, valid time.Duration) (url string, fields map[string]string, err error)
}

// Config is an installation's CodeBuild settings.
type Config struct {
	Project         string // CodeBuild project name
	Bucket          string // transfer bucket
	TransferRoleARN string // assumed for each build, limited to its objects
	AgentPath       string // the linux/arm64 build agent
	WorkspaceLimit  int64
}

var (
	projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{1,149}$`)
	bucketName  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	roleARN     = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$`)
	identifier  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	runtimeName = regexp.MustCompile(`^(nodejs[0-9]{2}\.x|python3\.[0-9]{2})$`)
)

func (c Config) Validate() error {
	if !projectName.MatchString(c.Project) || !bucketName.MatchString(c.Bucket) || !roleARN.MatchString(c.TransferRoleARN) || c.AgentPath == "" {
		return errors.New("CodeBuild builds require a project, transfer bucket, transfer role and build agent")
	}
	if c.WorkspaceLimit <= 0 || c.WorkspaceLimit > buildvm.DefaultWorkspaceLimit {
		return errors.New("CodeBuild builds require a workspace limit of at most 10 GiB")
	}
	return nil
}

// Executor is a builder.Executor on CodeBuild.
type Executor struct {
	API          API
	Logs         LogsAPI
	Transfer     Transfer
	Config       Config
	PollInterval time.Duration // default 1s
	RetryWait    time.Duration // at the concurrency limit; default 10s

	mu       sync.Mutex
	agentKey string // set once the agent is uploaded
	agentSHA string
	agentAt  time.Time
}

// Run builds spec in a new VM and replaces spec.Dir with the result.
func (e *Executor) Run(ctx context.Context, spec builder.BuildSpec, logs io.Writer) error {
	if err := e.Config.Validate(); err != nil {
		return err
	}
	if !identifier.MatchString(spec.DeploymentID) {
		return errors.New("CodeBuild build requires a deployment ID")
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > MaxTimeout+time.Minute {
		return fmt.Errorf("CodeBuild builds require a deadline of at most %s", MaxTimeout)
	}
	image, err := buildImage(spec.Runtime)
	if err != nil {
		return err
	}
	agentKey, agentSHA, err := e.ensureAgent(ctx)
	if err != nil {
		return fmt.Errorf("prepare build agent: %w", err)
	}
	attempt, marker := token(), "app2it-"+token()
	prefix := "jobs/" + spec.DeploymentID + "/" + attempt
	jobKey, resultKey := prefix+"/in", prefix+"/out"
	session, err := e.Transfer.Open(ctx, "build-"+attempt, agentKey, jobKey, resultKey)
	if err != nil {
		return fmt.Errorf("open build transfer: %w", err)
	}
	defer cleanup("delete build files of "+spec.DeploymentID, func(ctx context.Context) error {
		return errors.Join(session.Delete(ctx, jobKey), session.Delete(ctx, resultKey))
	})
	valid := time.Until(deadline) + time.Minute
	resultURL, fields, err := session.SignPost(ctx, resultKey, min(e.Config.WorkspaceLimit, maxResult), valid)
	if err != nil {
		return fmt.Errorf("sign result address: %w", err)
	}
	control := buildvm.Control{Marker: marker, ResultURL: resultURL, ResultFields: fields}
	if err := e.upload(ctx, session, jobKey, control, spec, deadline); err != nil {
		return fmt.Errorf("upload build: %w", err)
	}
	agentURL, err := session.SignGet(ctx, agentKey, valid)
	if err != nil {
		return fmt.Errorf("sign agent address: %w", err)
	}
	jobURL, err := session.SignGet(ctx, jobKey, valid)
	if err != nil {
		return fmt.Errorf("sign job address: %w", err)
	}

	fmt.Fprintln(logs, "# starting an isolated build VM")
	id, err := e.start(ctx, image, attempt, deadline, map[string]string{
		"APP2IT_AGENT_URL": agentURL, "APP2IT_AGENT_SHA256": agentSHA, "APP2IT_JOB_URL": jobURL}, logs)
	if err != nil {
		return err
	}
	// The job holds the project's settings, and its address is in the build's
	// record, so it goes once the agent has it.
	fetched := func() {
		cleanup("delete fetched job of "+spec.DeploymentID, func(ctx context.Context) error { return session.Delete(ctx, jobKey) })
	}
	if err := e.follow(ctx, id, marker, logs, fetched); err != nil {
		cleanup("stop build "+id, func(ctx context.Context) error {
			_, err := e.API.StopBuild(ctx, &codebuild.StopBuildInput{Id: &id})
			return err
		})
		return err
	}
	return e.receive(ctx, session, resultKey, spec.Dir)
}

// buildImage is AWS's image for a runtime such as "nodejs26.x" or "python3.15".
func buildImage(runtime string) (string, error) {
	if runtime == "" {
		runtime = "nodejs" + builder.DefaultNode + ".x"
	}
	if !runtimeName.MatchString(runtime) {
		return "", fmt.Errorf("no build image for runtime %q", runtime)
	}
	return imageRepository + ":" + strings.TrimSuffix(runtime, ".x"), nil
}

// ensureAgent uploads the agent under its checksum. The bucket deletes objects
// after a day or two, so it is uploaded again well before that.
func (e *Executor) ensureAgent(ctx context.Context) (key, sha string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.agentKey != "" && time.Since(e.agentAt) < agentRefresh {
		return e.agentKey, e.agentSHA, nil
	}
	f, err := os.Open(e.Config.AgentPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	sha = hex.EncodeToString(h.Sum(nil))
	key = "agent/" + sha
	session, err := e.Transfer.Open(ctx, "agent", key)
	if err != nil {
		return "", "", err
	}
	if err := session.Put(ctx, key, f); err != nil {
		return "", "", err
	}
	e.agentKey, e.agentSHA, e.agentAt = key, sha, time.Now()
	return key, sha, nil
}

// upload sends the control line, the job header and the source as one object.
func (e *Executor) upload(ctx context.Context, session Session, key string, control buildvm.Control, spec builder.BuildSpec, deadline time.Time) error {
	steps := spec.Steps
	if node := builder.AlternateNode(spec.Runtime); node != "" {
		steps = append([]builder.Step{builder.CheckNodeStep(node)}, steps...)
	}
	job := buildvm.Job{Steps: steps, Env: spec.Env, Secrets: spec.Secrets, Timeout: time.Until(deadline), Limit: e.Config.WorkspaceLimit}
	pr, pw := io.Pipe()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		enc := json.NewEncoder(pw)
		err := enc.Encode(control)
		if err == nil {
			err = enc.Encode(job)
		}
		if err == nil {
			err = buildvm.WriteArchive(spec.Dir, pw, e.Config.WorkspaceLimit)
		}
		pw.CloseWithError(err)
	}()
	err := session.Put(ctx, key, pr)
	pr.CloseWithError(errors.New("upload stopped")) // unblock the writer
	<-sent                                          // it reads spec.Dir
	return err
}

// start launches the VM. At the account's concurrency limit it waits for
// another build to finish, until the deployment's deadline.
func (e *Executor) start(ctx context.Context, image, attempt string, deadline time.Time, env map[string]string, logs io.Writer) (string, error) {
	waiting := false
	for {
		minutes := int32(max(minTimeout, math.Ceil(time.Until(deadline).Minutes())+1))
		in := &codebuild.StartBuildInput{ProjectName: &e.Config.Project, IdempotencyToken: &attempt, ImageOverride: &image,
			BuildspecOverride: aws.String(buildspec), TimeoutInMinutesOverride: &minutes, QueuedTimeoutInMinutesOverride: &minutes}
		for _, k := range []string{"APP2IT_AGENT_URL", "APP2IT_AGENT_SHA256", "APP2IT_JOB_URL"} {
			in.EnvironmentVariablesOverride = append(in.EnvironmentVariablesOverride,
				types.EnvironmentVariable{Name: aws.String(k), Value: aws.String(env[k]), Type: types.EnvironmentVariableTypePlaintext})
		}
		// Not cancelled with the build: a request cut off midway could leave a
		// VM running whose ID is unknown.
		startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		out, err := e.API.StartBuild(startCtx, in)
		cancel()
		if err == nil {
			if out.Build == nil || aws.ToString(out.Build.Id) == "" {
				return "", errors.New("CodeBuild did not return a build")
			}
			return *out.Build.Id, nil
		}
		var limit *types.AccountLimitExceededException
		if !errors.As(err, &limit) {
			return "", fmt.Errorf("start build VM: %w", err)
		}
		if !waiting {
			fmt.Fprintln(logs, "# waiting: AWS's limit on simultaneous builds is reached")
			waiting = true
		}
		if err := sleep(ctx, orDefault(e.RetryWait, 10*time.Second)); err != nil {
			return "", fmt.Errorf("wait for a build VM: %w", err)
		}
	}
}

// follow copies the build's output to logs until it ends, and returns why it
// failed, if it did. It calls fetched once, when the agent has the whole job.
func (e *Executor) follow(ctx context.Context, id, marker string, logs io.Writer, fetched func()) error {
	tail := &logTail{marker: marker, out: logs, remaining: maxLog}
	var next *string
	var failures int
	var ended time.Time // when CodeBuild reported the end
	for {
		if err := sleep(ctx, orDefault(e.PollInterval, time.Second)); err != nil {
			return fmt.Errorf("remote build: %w", err)
		}
		build, err := e.describe(ctx, id)
		if err == nil && build.Logs != nil && aws.ToString(build.Logs.StreamName) != "" {
			next, err = e.readLog(ctx, build.Logs, next, tail)
		}
		if err != nil {
			if failures++; failures >= 10 && ctx.Err() == nil {
				return fmt.Errorf("follow build: %w", err)
			}
			continue
		}
		failures = 0
		if tail.started && fetched != nil {
			fetched()
			fetched = nil
		}
		// The agent's own report is complete once it is in the log, a few
		// seconds before CodeBuild finishes the build.
		if tail.outcome != nil {
			if tail.outcome.Error != "" {
				return errors.New(tail.outcome.Error)
			}
			return nil
		}
		if !build.BuildComplete {
			continue
		}
		// The last lines can arrive after the build ends.
		if ended.IsZero() {
			ended = time.Now()
		}
		if time.Since(ended) < 10*orDefault(e.PollInterval, time.Second) {
			continue
		}
		switch build.BuildStatus {
		case types.StatusTypeSucceeded:
			return nil // the result is validated next
		case types.StatusTypeTimedOut:
			return errors.New("the build VM reached its time limit")
		case types.StatusTypeStopped:
			return errors.New("the build VM was stopped")
		}
		if !tail.started {
			return fmt.Errorf("the build VM failed before the build started (%s)", build.BuildStatus)
		}
		return fmt.Errorf("the build VM ended without a result (%s)", build.BuildStatus)
	}
}

func (e *Executor) describe(ctx context.Context, id string) (types.Build, error) {
	out, err := e.API.BatchGetBuilds(ctx, &codebuild.BatchGetBuildsInput{Ids: []string{id}})
	if err != nil {
		return types.Build{}, err
	}
	if len(out.Builds) != 1 {
		return types.Build{}, errors.New("CodeBuild did not return the build")
	}
	return out.Builds[0], nil
}

// readLog passes new events to tail and returns where to continue.
func (e *Executor) readLog(ctx context.Context, at *types.LogsLocation, next *string, tail *logTail) (*string, error) {
	for {
		out, err := e.Logs.GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{LogGroupName: at.GroupName, LogStreamName: at.StreamName,
			StartFromHead: aws.Bool(true), NextToken: next})
		if err != nil {
			var missing *logtypes.ResourceNotFoundException
			if errors.As(err, &missing) { // no output yet
				return next, nil
			}
			return next, err
		}
		for _, event := range out.Events {
			if err := tail.write(aws.ToString(event.Message)); err != nil {
				return next, err
			}
		}
		// The end of the stream returns the token it was given.
		done := len(out.Events) == 0 || aws.ToString(out.NextForwardToken) == aws.ToString(next)
		next = out.NextForwardToken
		if done {
			return next, nil
		}
	}
}

// receive validates the untrusted result before it replaces the workspace.
func (e *Executor) receive(ctx context.Context, session Session, key, dir string) error {
	body, err := session.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("fetch build result: %w", err)
	}
	defer body.Close()
	zr, err := gzip.NewReader(bufio.NewReader(body))
	if err != nil {
		return fmt.Errorf("read build result: %w", err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), "vm-output-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := buildvm.ReadArchive(zr, stage, e.Config.WorkspaceLimit); err != nil {
		return fmt.Errorf("read build result: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return buildvm.ReplaceWorkspace(dir, stage)
}

// Ready proves CodeBuild is reachable and the project exists (platform
// health). It does not prove that builds will succeed.
func (e *Executor) Ready(ctx context.Context) error {
	out, err := e.API.BatchGetProjects(ctx, &codebuild.BatchGetProjectsInput{Names: []string{e.Config.Project}})
	if err != nil {
		return fmt.Errorf("describe build project: %w", err)
	}
	if len(out.Projects) != 1 {
		return errors.New("the CodeBuild project does not exist")
	}
	return nil
}

// cleanup runs even after the build's context has ended. A failure doesn't
// fail the build: CodeBuild's time limit and the bucket's expiry rule finish
// the work.
func cleanup(what string, fn func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := fn(ctx); err != nil {
		log.Printf("[codebuild] %s: %v", what, err)
	}
}

func token() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
