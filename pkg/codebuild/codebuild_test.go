package codebuild

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	logtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
)

// fakeAWS is CodeBuild, its log and the transfer bucket. vm plays the build VM
// when a build starts.
type fakeAWS struct {
	mu       sync.Mutex
	objects  map[string][]byte
	puts     []string
	opened   [][]string
	starts   []*codebuild.StartBuildInput
	startErr []error // returned first
	stopped  int
	events   []string
	status   types.StatusType
	complete bool
	logErr   error
	vm       func(f *fakeAWS, job buildvm.Job, c buildvm.Control)
}

func (f *fakeAWS) StartBuild(ctx context.Context, in *codebuild.StartBuildInput, _ ...func(*codebuild.Options)) (*codebuild.StartBuildOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, in)
	if len(f.startErr) > 0 {
		err := f.startErr[0]
		f.startErr = f.startErr[1:]
		return nil, err
	}
	key := strings.TrimPrefix(aws.ToString(in.EnvironmentVariablesOverride[2].Value), "signed:")
	r := bufio.NewReader(bytes.NewReader(f.objects[key]))
	var c buildvm.Control
	var job buildvm.Job
	l1, _ := r.ReadBytes('\n')
	l2, _ := r.ReadBytes('\n')
	if json.Unmarshal(l1, &c) != nil || json.Unmarshal(l2, &job) != nil {
		return nil, errors.New("bad job")
	}
	f.vm(f, job, c)
	return &codebuild.StartBuildOutput{Build: &types.Build{Id: aws.String("p:1")}}, nil
}

func (f *fakeAWS) StopBuild(context.Context, *codebuild.StopBuildInput, ...func(*codebuild.Options)) (*codebuild.StopBuildOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	return &codebuild.StopBuildOutput{}, nil
}

func (f *fakeAWS) BatchGetBuilds(context.Context, *codebuild.BatchGetBuildsInput, ...func(*codebuild.Options)) (*codebuild.BatchGetBuildsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &codebuild.BatchGetBuildsOutput{Builds: []types.Build{{BuildStatus: f.status, BuildComplete: f.complete,
		Logs: &types.LogsLocation{GroupName: aws.String("g"), StreamName: aws.String("s")}}}}, nil
}

func (f *fakeAWS) BatchGetProjects(_ context.Context, in *codebuild.BatchGetProjectsInput, _ ...func(*codebuild.Options)) (*codebuild.BatchGetProjectsOutput, error) {
	if in.Names[0] == "missing" {
		return &codebuild.BatchGetProjectsOutput{}, nil
	}
	return &codebuild.BatchGetProjectsOutput{Projects: []types.Project{{}}}, nil
}

// GetLogEvents returns one event a page, as AWS may.
func (f *fakeAWS) GetLogEvents(_ context.Context, in *cloudwatchlogs.GetLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetLogEventsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logErr != nil {
		return nil, f.logErr
	}
	n := 0
	fmt.Sscanf(aws.ToString(in.NextToken), "t%d", &n)
	out := &cloudwatchlogs.GetLogEventsOutput{NextForwardToken: aws.String(fmt.Sprintf("t%d", n))}
	if n < len(f.events) {
		out.Events = []logtypes.OutputLogEvent{{Message: aws.String(f.events[n])}}
		out.NextForwardToken = aws.String(fmt.Sprintf("t%d", n+1))
	}
	return out, nil
}

func (f *fakeAWS) Open(_ context.Context, _ string, keys ...string) (Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, keys)
	return &fakeSession{f, keys}, nil
}

type fakeSession struct {
	f    *fakeAWS
	keys []string
}

func (s *fakeSession) allowed(key string) error {
	for _, k := range s.keys {
		if k == key {
			return nil
		}
	}
	return errors.New("access denied: " + key)
}
func (s *fakeSession) Put(_ context.Context, key string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err := errors.Join(err, s.allowed(key)); err != nil {
		return err
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.objects[key] = b
	s.f.puts = append(s.f.puts, key)
	return nil
}
func (s *fakeSession) Get(_ context.Context, key string) (io.ReadCloser, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	b, ok := s.f.objects[key]
	if err := s.allowed(key); err != nil || !ok {
		return nil, errors.New("no such object")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (s *fakeSession) Delete(ctx context.Context, key string) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	delete(s.f.objects, key)
	return errors.Join(ctx.Err(), s.allowed(key))
}
func (s *fakeSession) SignGet(_ context.Context, key string, _ time.Duration) (string, error) {
	return "signed:" + key, s.allowed(key)
}
func (s *fakeSession) SignPost(_ context.Context, key string, max int64, _ time.Duration) (string, map[string]string, error) {
	return "post:" + key, map[string]string{"max": fmt.Sprint(max)}, s.allowed(key)
}

func result(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(tw, content)
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// succeed answers like the agent, with CodeBuild's own lines around it.
func succeed(res []byte) func(*fakeAWS, buildvm.Job, buildvm.Control) {
	return func(f *fakeAWS, _ buildvm.Job, c buildvm.Control) {
		f.objects[strings.TrimPrefix(c.ResultURL, "post:")] = res
		f.events = []string{"[Container] Running command curl\n", buildvm.StartLine(c.Marker) + "\nadded 3 pack", "ages\n# install finished\n",
			"app2it-0000 end {}\n", buildvm.EndPrefix(c.Marker) + "{}\n", "[Container] Phase complete\n"}
	}
}

func setup(t *testing.T, f *fakeAWS) (*Executor, builder.BuildSpec) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	agent := filepath.Join(dir, "build-agent")
	for path, content := range map[string]string{filepath.Join(src, "old.txt"): "old", agent: "agent"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.objects = map[string][]byte{}
	if f.status == "" {
		f.status = types.StatusTypeInProgress
	}
	return &Executor{API: f, Logs: f, Transfer: f, PollInterval: time.Millisecond, RetryWait: time.Millisecond,
			Config: Config{Project: "app2it-builds", Bucket: "app2it-build-transfer", TransferRoleARN: "arn:aws:iam::111122223333:role/transfer", AgentPath: agent, WorkspaceLimit: 1 << 20}},
		builder.BuildSpec{ProjectID: "prj_1", DeploymentID: "dep_1", Runtime: "nodejs26.x", Dir: src, Steps: []builder.Step{{Name: "install", Cmd: []string{"npm", "ci"}}}, Env: []string{"TOKEN=project-secret"}}
}

func run(t *testing.T, e *Executor, spec builder.BuildSpec) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var logs strings.Builder
	err := e.Run(ctx, spec, &logs)
	return logs.String(), err
}

// leftovers are a build's objects still in the bucket.
func leftovers(f *fakeAWS) (keys []string) {
	for k := range f.objects {
		if strings.HasPrefix(k, "jobs/") {
			keys = append(keys, k)
		}
	}
	return keys
}

func TestRun(t *testing.T) {
	f := &fakeAWS{}
	e, spec := setup(t, f)
	var got buildvm.Job
	play := succeed(result(t, "new.txt", "new"))
	f.vm = func(f *fakeAWS, job buildvm.Job, c buildvm.Control) { got = job; play(f, job, c) }
	logs, err := run(t, e, spec)
	if err != nil {
		t.Fatal(err)
	}
	// The forged marker is ordinary output; CodeBuild's own lines are dropped.
	if want := "# starting an isolated build VM\nadded 3 packages\n# install finished\napp2it-0000 end {}\n"; logs != want {
		t.Errorf("logs = %q, want %q", logs, want)
	}
	if b, err := os.ReadFile(filepath.Join(spec.Dir, "new.txt")); err != nil || string(b) != "new" {
		t.Errorf("result: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(spec.Dir, "old.txt")); err == nil {
		t.Error("the old workspace is still there")
	}
	if len(got.Steps) != 2 || got.Steps[0].Name != "check Node 26" || got.Env[0] != "TOKEN=project-secret" || got.Timeout <= 0 || got.Limit != 1<<20 {
		t.Errorf("job = %+v", got)
	}
	in := f.starts[0]
	if aws.ToString(in.ImageOverride) != imageRepository+":nodejs26" || aws.ToInt32(in.TimeoutInMinutesOverride) != 11 || aws.ToString(in.IdempotencyToken) == "" {
		t.Errorf("start = %+v", in)
	}
	raw, _ := json.Marshal(in)
	if strings.Contains(string(raw), "project-secret") {
		t.Error("project settings are in the CodeBuild request")
	}
	var spec2 any
	if err := json.Unmarshal([]byte(aws.ToString(in.BuildspecOverride)), &spec2); err != nil || strings.Contains(aws.ToString(in.BuildspecOverride), "signed:") {
		t.Errorf("buildspec: %v", err)
	}
	if left := leftovers(f); len(left) != 0 || f.stopped != 0 {
		t.Errorf("left %v, stopped %d", left, f.stopped)
	}
	// The agent is uploaded once, by a session that reaches nothing else.
	f.events = nil
	if _, err := run(t, e, spec); err != nil {
		t.Fatal(err)
	}
	agents := 0
	for _, k := range f.puts {
		if strings.HasPrefix(k, "agent/") {
			agents++
		}
	}
	if agents != 1 || len(f.opened[0]) != 1 {
		t.Errorf("agent uploads = %d, first session = %v", agents, f.opened[0])
	}
}

func TestRunFailures(t *testing.T) {
	evil := result(t, "../escape", "x")
	for name, tc := range map[string]struct {
		status   types.StatusType
		complete bool
		vm       func(*fakeAWS, buildvm.Job, buildvm.Control)
		want     string
	}{
		"step": {vm: func(f *fakeAWS, _ buildvm.Job, c buildvm.Control) {
			f.events = []string{buildvm.StartLine(c.Marker) + "\nnpm ERR!\n" + buildvm.EndPrefix(c.Marker) + `{"error":"install step failed"}` + "\n"}
		}, want: "install step failed"},
		"never started": {types.StatusTypeFailed, true, func(*fakeAWS, buildvm.Job, buildvm.Control) {}, "before the build started"},
		"vm timeout":    {types.StatusTypeTimedOut, true, func(*fakeAWS, buildvm.Job, buildvm.Control) {}, "time limit"},
		"lost vm": {types.StatusTypeFault, true, func(f *fakeAWS, _ buildvm.Job, c buildvm.Control) {
			f.events = []string{buildvm.StartLine(c.Marker) + "\n"}
		}, "ended without a result"},
		"no result": {vm: func(f *fakeAWS, j buildvm.Job, c buildvm.Control) {
			succeed(nil)(f, j, c)
			delete(f.objects, strings.TrimPrefix(c.ResultURL, "post:"))
		}, want: "fetch build result"},
		"not gzip":    {vm: succeed([]byte("junk")), want: "read build result"},
		"unsafe path": {vm: succeed(evil), want: "unsafe archive path"},
		"too large":   {vm: succeed(result(t, "big", strings.Repeat("x", 2<<20))), want: "exceeds expanded limit"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAWS{status: tc.status, complete: tc.complete, vm: tc.vm}
			e, spec := setup(t, f)
			_, err := run(t, e, spec)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if b, _ := os.ReadFile(filepath.Join(spec.Dir, "old.txt")); string(b) != "old" {
				t.Error("a failed build changed the workspace")
			}
			if left := leftovers(f); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}

func TestCancelStopsTheBuild(t *testing.T) {
	f := &fakeAWS{vm: func(*fakeAWS, buildvm.Job, buildvm.Control) {}, logErr: &logtypes.ResourceNotFoundException{}}
	e, spec := setup(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := e.Run(ctx, spec, io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v", err)
	}
	if f.stopped != 1 || len(leftovers(f)) != 0 {
		t.Errorf("stopped %d, left %v", f.stopped, leftovers(f))
	}
}

func TestWaitsAtTheConcurrencyLimit(t *testing.T) {
	limit := &types.AccountLimitExceededException{}
	f := &fakeAWS{startErr: []error{limit, limit}, vm: succeed(result(t, "a", "a"))}
	e, spec := setup(t, f)
	logs, err := run(t, e, spec)
	if err != nil || len(f.starts) != 3 || strings.Count(logs, "# waiting") != 1 {
		t.Errorf("err %v, %d starts, logs %q", err, len(f.starts), logs)
	}
	if *f.starts[0].IdempotencyToken != *f.starts[2].IdempotencyToken {
		t.Error("retries must share a token")
	}
	f = &fakeAWS{startErr: []error{errors.New("access denied")}}
	e, spec = setup(t, f)
	if _, err := run(t, e, spec); err == nil || len(f.starts) != 1 || len(leftovers(f)) != 0 {
		t.Errorf("err %v after %d starts", err, len(f.starts))
	}
}

func TestLogTailLimits(t *testing.T) {
	var out strings.Builder
	tail := &logTail{marker: "m", out: &out, remaining: 100 << 10}
	for _, s := range []string{"m start\n", strings.Repeat("x", 90<<10), strings.Repeat("y", 90<<10), "\nm end {bad\n", "after\n"} {
		if err := tail.write(s); err != nil {
			t.Fatal(err)
		}
	}
	if n := out.Len(); n < 100<<10 || n > 101<<10 || !strings.HasSuffix(out.String(), "# build output truncated\n") {
		t.Errorf("wrote %d bytes", n)
	}
	if tail.outcome == nil || !strings.Contains(tail.outcome.Error, "unreadable") {
		t.Errorf("outcome = %+v", tail.outcome)
	}
}

func TestValidation(t *testing.T) {
	f := &fakeAWS{vm: succeed(nil)}
	e, spec := setup(t, f)
	if err := e.Run(context.Background(), spec, io.Discard); err == nil {
		t.Error("ran without a deadline")
	}
	bad := spec
	bad.DeploymentID = "../x"
	if _, err := run(t, e, bad); err == nil {
		t.Error("accepted a bad deployment ID")
	}
	bad = spec
	bad.Runtime = "python3.15:x"
	if _, err := run(t, e, bad); err == nil {
		t.Error("accepted an unknown runtime")
	}
	if img, err := buildImage("python3.15"); err != nil || img != imageRepository+":python3.15" {
		t.Errorf("Python image = %q, %v", img, err)
	}
	if img, err := buildImage(""); err != nil || !strings.HasSuffix(img, ":nodejs24") {
		t.Errorf("default image = %q, %v", img, err)
	}
	if err := e.Ready(context.Background()); err != nil {
		t.Error(err)
	}
	e.Config.Project = "missing"
	if err := e.Ready(context.Background()); err == nil {
		t.Error("ready without a project")
	}
	for _, c := range []Config{{}, {Project: "p1", Bucket: "bucket", TransferRoleARN: "role", AgentPath: "a", WorkspaceLimit: 1}, {Project: "p1", Bucket: "bucket", TransferRoleARN: "arn:aws:iam::111122223333:role/r", AgentPath: "a"}} {
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

// The job file holds the project's settings, so it must not outlast its download.
func TestDeletesTheJobOnceFetched(t *testing.T) {
	f := &fakeAWS{}
	e, spec := setup(t, f)
	marker := make(chan string, 1)
	f.vm = func(f *fakeAWS, _ buildvm.Job, c buildvm.Control) {
		f.events = []string{"[Container] Running command curl\n"}
		marker <- c.Marker
	}
	jobs := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(leftovers(f)) }
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx, spec, io.Discard) }()
	m := <-marker
	time.Sleep(50 * time.Millisecond) // many polls
	if jobs() != 1 {
		t.Fatal("the job was deleted before the agent had it")
	}
	f.mu.Lock()
	f.events = append(f.events, buildvm.StartLine(m)+"\n")
	f.mu.Unlock()
	for start := time.Now(); jobs() != 0; time.Sleep(time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the job is still there while the build runs")
		}
	}
	select {
	case err := <-done:
		t.Fatalf("the build ended: %v", err)
	default:
	}
	cancel()
	<-done
}

func TestSessionPolicy(t *testing.T) {
	p, err := sessionPolicy("arn:aws-us-gov:iam::1:role/x", "b", "", []string{"jobs/a/in"})
	if err != nil || !strings.Contains(p, `"Resource":["arn:aws-us-gov:s3:::b/jobs/a/in"]`) || strings.Contains(p, "kms:") {
		t.Errorf("policy = %s, %v", p, err)
	}
	// A session gets only what both the role and this policy allow.
	p, err = sessionPolicy("arn:aws:iam::1:role/x", "b", "arn:key", []string{"jobs/a/in"})
	if err != nil || !strings.Contains(p, `{"Action":["kms:Decrypt","kms:GenerateDataKey"],"Effect":"Allow","Resource":"arn:key"}`) {
		t.Errorf("policy = %s, %v", p, err)
	}
	for _, keys := range [][]string{nil, {""}, {"jobs/*"}, {"jobs/${x}"}} {
		if _, err := sessionPolicy("arn:aws:iam::1:role/x", "b", "", keys); err == nil {
			t.Errorf("accepted %v", keys)
		}
	}
}
