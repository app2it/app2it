package buildvm

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
)

type fakeEC2 struct {
	request         *ec2.RunInstancesInput
	instances       []types.Instance
	terminated      []string
	disabled        bool
	metadataPending bool
	launchErr       error
	terminateErr    error
	page            bool
	notVisible      int   // DescribeInstances by ID reports NotFound this many times after launch
	describeErr     error // returned by DescribeInstances by ID
	filterErr       error // returned by DescribeInstances for filtered (non-by-ID) calls
	lastFiltered    *ec2.DescribeInstancesInput
}

func (f *fakeEC2) RunInstances(ctx context.Context, in *ec2.RunInstancesInput, _ ...func(*ec2.Options)) (*ec2.RunInstancesOutput, error) {
	f.request = in
	i := types.Instance{InstanceId: aws.String("i-build"), PrivateIpAddress: aws.String("10.0.4.5"), State: &types.InstanceState{Name: types.InstanceStateNameRunning}, Tags: in.TagSpecifications[0].Tags}
	f.instances = append(f.instances, i)
	return &ec2.RunInstancesOutput{Instances: []types.Instance{i}}, f.launchErr
}
func (f *fakeEC2) DescribeInstances(ctx context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(in.InstanceIds) == 0 {
		f.lastFiltered = in
		if f.filterErr != nil {
			return nil, f.filterErr
		}
	}
	if len(in.InstanceIds) > 0 && f.describeErr != nil {
		return nil, f.describeErr
	}
	if len(in.InstanceIds) > 0 && f.notVisible > 0 {
		f.notVisible--
		return nil, &smithy.GenericAPIError{Code: "InvalidInstanceID.NotFound", Message: "The instance ID does not exist"}
	}
	var instances []types.Instance
	for _, i := range f.instances {
		if len(in.InstanceIds) > 0 && aws.ToString(i.InstanceId) != in.InstanceIds[0] {
			continue
		}
		i.MetadataOptions = &types.InstanceMetadataOptionsResponse{State: types.InstanceMetadataOptionsStateApplied, HttpEndpoint: types.InstanceMetadataEndpointStateEnabled}
		if f.disabled {
			i.MetadataOptions.HttpEndpoint = types.InstanceMetadataEndpointStateDisabled
		}
		if f.metadataPending {
			i.MetadataOptions.State = types.InstanceMetadataOptionsStatePending
		}
		instances = append(instances, i)
	}
	out := &ec2.DescribeInstancesOutput{Reservations: []types.Reservation{{Instances: instances}}}
	if f.page && in.NextToken == nil {
		out.NextToken = aws.String("next")
		out.Reservations = nil
	}
	return out, nil
}
func (f *fakeEC2) ModifyInstanceMetadataOptions(ctx context.Context, in *ec2.ModifyInstanceMetadataOptionsInput, _ ...func(*ec2.Options)) (*ec2.ModifyInstanceMetadataOptionsOutput, error) {
	if in.HttpEndpoint != types.InstanceMetadataEndpointStateDisabled {
		return nil, errors.New("must disable metadata")
	}
	f.disabled = true
	return &ec2.ModifyInstanceMetadataOptionsOutput{}, nil
}
func (f *fakeEC2) TerminateInstances(ctx context.Context, in *ec2.TerminateInstancesInput, _ ...func(*ec2.Options)) (*ec2.TerminateInstancesOutput, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.terminateErr != nil {
		return nil, f.terminateErr
	}
	f.terminated = append(f.terminated, in.InstanceIds...)
	return &ec2.TerminateInstancesOutput{}, nil
}

type fakeRemote struct {
	api      *fakeEC2
	built    bool
	buildErr error
	readyErr error
	cancel   context.CancelFunc
}

func (r *fakeRemote) Ready(context.Context, string, Credentials) error { return r.readyErr }
func (r *fakeRemote) Build(ctx context.Context, _ string, _ Credentials, spec builder.BuildSpec, _ io.Writer, _ int64, _ string) error {
	if !r.api.disabled || r.api.metadataPending {
		return errors.New("secrets sent before metadata disabled")
	}
	r.built = true
	if r.cancel != nil {
		r.cancel()
		return ctx.Err()
	}
	return r.buildErr
}
func vmConfig() Config {
	return Config{Installation: "app2it-test", AMI: "ami-pinned", InstanceType: "m7g.large", SubnetID: "subnet-build", SecurityGroupID: "sg-build", DiskGiB: 24, WorkspaceLimit: 1 << 20, ProxyURL: "http://10.0.1.5:3128"}
}
func buildSpec() builder.BuildSpec {
	return builder.BuildSpec{ProjectID: "prj_one", DeploymentID: "dep_one", Env: []string{"SECRET=never-in-user-data"}}
}
func TestPythonIsRefusedBeforeLaunch(t *testing.T) {
	api := &fakeEC2{}
	e := &Executor{API: api, Config: vmConfig(), Remote: &fakeRemote{api: api}, PollInterval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	spec := buildSpec()
	spec.Runtime = builder.PythonRuntime
	if err := e.Run(ctx, spec, io.Discard); err == nil || !strings.Contains(err.Error(), "CodeBuild") || api.request != nil {
		t.Fatalf("error = %v, launched = %v", err, api.request != nil)
	}
}
func TestLifecycle(t *testing.T) {
	api := &fakeEC2{}
	remote := &fakeRemote{api: api}
	e := &Executor{API: api, Config: vmConfig(), Remote: remote, PollInterval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var logs bytes.Buffer
	if err := e.Run(ctx, buildSpec(), &logs); err != nil {
		t.Fatal(err)
	}
	if !remote.built || len(api.terminated) == 0 {
		t.Fatal("build or cleanup missing")
	}
	in := api.request
	if in.IamInstanceProfile != nil || aws.ToBool(in.NetworkInterfaces[0].AssociatePublicIpAddress) || !aws.ToBool(in.BlockDeviceMappings[0].Ebs.Encrypted) || !aws.ToBool(in.BlockDeviceMappings[0].Ebs.DeleteOnTermination) {
		t.Fatal("unsafe launch")
	}
	data, err := base64.StdEncoding.DecodeString(aws.ToString(in.UserData))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "never-in-user-data") || strings.Contains(logs.String(), "never-in-user-data") {
		t.Fatal("secret escaped transport")
	}
	if tag(api.instances[0], "app2it:project") != "prj_one" || tag(api.instances[0], "app2it:expires") == "" || aws.ToString(in.ClientToken) == "" {
		t.Fatal("missing recovery tags")
	}
}
func TestFailuresCleanUpAndDoNotSendSecretsEarly(t *testing.T) {
	for _, scenario := range []string{"ambiguous launch", "pending metadata", "not ready", "build failure", "cancel", "cleanup failure"} {
		t.Run(scenario, func(t *testing.T) {
			api := &fakeEC2{}
			remote := &fakeRemote{api: api}
			e := &Executor{API: api, Config: vmConfig(), Remote: remote, PollInterval: time.Millisecond}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			switch scenario {
			case "ambiguous launch":
				api.launchErr = errors.New("connection lost")
			case "pending metadata":
				api.metadataPending = true
			case "not ready":
				remote.readyErr = errors.New("booting")
			case "build failure":
				remote.buildErr = errors.New("npm failed")
			case "cancel":
				remote.cancel = cancel
			case "cleanup failure":
				api.terminateErr = errors.New("AWS unavailable")
			}
			if err := e.Run(ctx, buildSpec(), io.Discard); err == nil {
				t.Fatal("expected failure")
			}
			if scenario != "cleanup failure" && len(api.terminated) == 0 {
				t.Fatal("VM leaked")
			}
			if (scenario == "ambiguous launch" || scenario == "pending metadata" || scenario == "not ready") && remote.built {
				t.Fatal("sent build before readiness/metadata verification")
			}
		})
	}
}
func TestReaperIsolationPaginationAndRetry(t *testing.T) {
	api := &fakeEC2{page: true}
	e := &Executor{API: api, Config: vmConfig()}
	mk := func(id, install, purpose, expires string) types.Instance {
		return types.Instance{InstanceId: aws.String(id), Tags: []types.Tag{{Key: aws.String("app2it:installation"), Value: aws.String(install)}, {Key: aws.String("app2it:purpose"), Value: aws.String(purpose)}, {Key: aws.String("app2it:expires"), Value: aws.String(expires)}}}
	}
	api.instances = []types.Instance{mk("expired", "app2it-test", "build", "1"), mk("active", "app2it-test", "build", "9999999999"), mk("other", "other", "build", "1"), mk("host", "app2it-test", "control-plane", "1"), mk("bad", "app2it-test", "build", "bad")}
	api.terminateErr = errors.New("offline")
	if err := e.Reap(context.Background(), time.Now()); err == nil {
		t.Fatal("lost cleanup failure")
	}
	api.terminateErr = nil
	if err := e.Reap(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(api.terminated, ",") != "expired" {
		t.Fatalf("wrong instances terminated: %v", api.terminated)
	}
}
func TestCleanupAttemptDoesNotTerminateOtherJobs(t *testing.T) {
	api := &fakeEC2{}
	e := &Executor{API: api, Config: vmConfig(), Remote: &fakeRemote{api: api}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Run(ctx, buildSpec(), io.Discard); err != nil {
		t.Fatal(err)
	}
	api.terminated = nil
	if err := e.cleanupAttempt(context.Background(), "different-attempt"); err != nil {
		t.Fatal(err)
	}
	if len(api.terminated) != 0 {
		t.Fatal("terminated another job")
	}
}
func TestUnsafeConfigurationRejected(t *testing.T) {
	for _, proxy := range []string{"", "http://public.example:3128", "http://169.254.169.254:80", "http://127.0.0.1:3128", "http://10.0.0.2", "http://user:password@10.0.0.2:3128", "https://10.0.0.2:3128"} {
		c := vmConfig()
		c.ProxyURL = proxy
		if c.Validate() == nil {
			t.Fatalf("accepted %s", proxy)
		}
	}
	e := &Executor{Config: vmConfig()}
	if err := e.Run(context.Background(), buildSpec(), io.Discard); err == nil {
		t.Fatal("accepted build without deadline")
	}
}

// EC2 is eventually consistent: a just-launched instance can be briefly unknown
// to DescribeInstances (seen on AWS during acceptance).
func TestNewInstanceNotYetVisibleIsRetried(t *testing.T) {
	api := &fakeEC2{notVisible: 3}
	remote := &fakeRemote{api: api}
	e := &Executor{API: api, Config: vmConfig(), Remote: remote, PollInterval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.Run(ctx, buildSpec(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if !remote.built || api.notVisible != 0 {
		t.Fatal("build did not wait for the instance to become visible")
	}
}

func TestOtherDescribeErrorsStayFatal(t *testing.T) {
	api := &fakeEC2{describeErr: &smithy.GenericAPIError{Code: "UnauthorizedOperation", Message: "denied"}}
	remote := &fakeRemote{api: api}
	e := &Executor{API: api, Config: vmConfig(), Remote: remote, PollInterval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := e.Run(ctx, buildSpec(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "UnauthorizedOperation") {
		t.Fatalf("expected the authorization error, got %v", err)
	}
	if remote.built || len(api.terminated) == 0 {
		t.Fatal("must not build and must clean up")
	}
}

func TestExecutorReadyQueriesBuildInstances(t *testing.T) {
	f := &fakeEC2{}
	e := &Executor{API: f, Config: vmConfig()}
	if err := e.Ready(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	in := f.lastFiltered
	if in == nil || aws.ToInt32(in.MaxResults) != 5 || len(in.InstanceIds) != 0 {
		t.Fatalf("describe input = %+v", in)
	}
	found := false
	for _, fl := range in.Filters {
		if aws.ToString(fl.Name) == "tag:app2it:installation" && len(fl.Values) == 1 && fl.Values[0] == "app2it-test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("installation filter missing: %+v", in.Filters)
	}

	injected := errors.New("UnauthorizedOperation")
	f.filterErr = injected
	if err := e.Ready(context.Background()); err == nil || !errors.Is(err, injected) || !strings.Contains(err.Error(), "describe build instances") {
		t.Fatalf("ready with filter error = %v", err)
	}
	f.filterErr = nil

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.Ready(ctx); err == nil {
		t.Fatal("ready with a cancelled context should fail")
	}
}

func TestExecutorReadyRequiresInstallation(t *testing.T) {
	f := &fakeEC2{}
	cfg := vmConfig()
	cfg.Installation = ""
	e := &Executor{API: f, Config: cfg}
	if err := e.Ready(context.Background()); err == nil || !strings.Contains(err.Error(), "missing installation") {
		t.Fatalf("ready = %v", err)
	}
	if f.lastFiltered != nil {
		t.Fatal("EC2 must not be called without an installation")
	}
}
