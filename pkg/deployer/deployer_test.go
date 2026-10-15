package deployer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
)

// fakeAPI simulates Lambda Web Functions: revisions become Active (or
// Failed) after a few polls, and endpoint updates land after a few polls.
type fakeAPI struct {
	mu                    sync.Mutex
	domain                string
	pollsToActive         int
	failRevision          bool
	noEndpoint            bool // the function exists without a production endpoint
	endpointPollsToActive int

	functions map[string]bool
	revisions map[string]*fakeRevision
	endpoint  *fakeEndpoint
	nextRev   int

	createdFunction *lambdaweb.CreateWebFunctionInput
	createdRevision *lambdaweb.CreateWebFunctionRevisionInput
	createdEndpoint bool
}

type fakeRevision struct {
	polls int
	state types.RevisionState
}

type fakeEndpoint struct {
	weights       []types.RevisionWeight
	pendingPolls  int
	creationPolls int
}

func newFakeAPI(domain string) *fakeAPI {
	return &fakeAPI{domain: domain, pollsToActive: 2, functions: map[string]bool{}, revisions: map[string]*fakeRevision{}}
}

func (f *fakeAPI) newRevision() string {
	f.nextRev++
	id := fmt.Sprintf("rev-%d", f.nextRev)
	f.revisions[id] = &fakeRevision{state: types.RevisionStatePending}
	return id
}

func notFound() error { return &types.ResourceNotFoundException{Message: aws.String("not found")} }

func (f *fakeAPI) GetWebFunction(_ context.Context, in *lambdaweb.GetWebFunctionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.functions[aws.ToString(in.FunctionName)] {
		return nil, notFound()
	}
	return &lambdaweb.GetWebFunctionOutput{FunctionName: in.FunctionName, State: types.FunctionStateActive}, nil
}

func (f *fakeAPI) CreateWebFunction(_ context.Context, in *lambdaweb.CreateWebFunctionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdFunction = in
	f.functions[aws.ToString(in.FunctionName)] = true
	id := f.newRevision()
	f.endpoint = &fakeEndpoint{weights: []types.RevisionWeight{{RevisionId: aws.String(id), Weight: aws.Int32(100)}}, creationPolls: f.endpointPollsToActive}
	return &lambdaweb.CreateWebFunctionOutput{
		FunctionArn: aws.String("arn:fn:" + aws.ToString(in.FunctionName)),
		Revision:    &types.FunctionRevisionSummary{RevisionId: aws.String(id)},
	}, nil
}

func (f *fakeAPI) CreateWebFunctionRevision(_ context.Context, in *lambdaweb.CreateWebFunctionRevisionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionRevisionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdRevision = in
	id := f.newRevision()
	return &lambdaweb.CreateWebFunctionRevisionOutput{FunctionArn: aws.String("arn:fn"), RevisionId: aws.String(id)}, nil
}

func (f *fakeAPI) GetWebFunctionRevision(_ context.Context, in *lambdaweb.GetWebFunctionRevisionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionRevisionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rev := f.revisions[aws.ToString(in.RevisionId)]
	if rev == nil {
		return nil, notFound()
	}
	if rev.polls++; rev.polls >= f.pollsToActive {
		rev.state = types.RevisionStateActive
		if f.failRevision {
			rev.state = types.RevisionStateFailed
		}
	}
	out := &lambdaweb.GetWebFunctionRevisionOutput{RevisionId: in.RevisionId, RevisionArn: aws.String("arn:rev:" + aws.ToString(in.RevisionId)), State: rev.state}
	if rev.state == types.RevisionStateFailed {
		out.StateReason = aws.String("code could not be loaded")
		out.Errors = []types.RevisionError{{Attribute: aws.String("BuildConfig.CodeConfig"), ErrorCode: aws.String("S3AccessDenied"), ErrorMessage: aws.String("access denied")}}
	}
	return out, nil
}

func (f *fakeAPI) CreateWebFunctionEndpoint(_ context.Context, in *lambdaweb.CreateWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdEndpoint = true
	f.noEndpoint = false
	f.endpoint = &fakeEndpoint{weights: in.RevisionWeights, pendingPolls: 1}
	return &lambdaweb.CreateWebFunctionEndpointOutput{DomainName: aws.String(f.domain)}, nil
}

func (f *fakeAPI) GetWebFunctionEndpoint(_ context.Context, _ *lambdaweb.GetWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.endpoint == nil || f.noEndpoint {
		return nil, notFound()
	}
	out := &lambdaweb.GetWebFunctionEndpointOutput{DomainName: aws.String(f.domain), State: types.EndpointStateActive,
		RevisionWeights: f.endpoint.weights, UpdateStatus: types.EndpointUpdateStatusSuccessful}
	if f.endpoint.creationPolls > 0 {
		f.endpoint.creationPolls--
		out.State = types.EndpointStatePending
	}
	if f.endpoint.pendingPolls > 0 {
		f.endpoint.pendingPolls--
		out.UpdateStatus = types.EndpointUpdateStatusInProgress
	}
	return out, nil
}

func (f *fakeAPI) UpdateWebFunctionEndpoint(_ context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.endpoint == nil || f.noEndpoint {
		return nil, notFound()
	}
	if f.endpoint.creationPolls > 0 || f.endpoint.pendingPolls > 0 {
		return nil, &types.ConflictException{Message: aws.String("endpoint is not ready for an update")}
	}
	f.endpoint.weights = in.RevisionWeights
	f.endpoint.pendingPolls = 2
	return &lambdaweb.UpdateWebFunctionEndpointOutput{}, nil
}

func (f *fakeAPI) weights() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var parts []string
	for _, w := range f.endpoint.weights {
		parts = append(parts, fmt.Sprintf("%s=%d", aws.ToString(w.RevisionId), aws.ToInt32(w.Weight)))
	}
	return strings.Join(parts, ",")
}

// newDeployer returns a deployer whose endpoint domain is a local TLS server.
func newDeployer(t *testing.T, handler http.HandlerFunc) (*Deployer, *fakeAPI) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	api := newFakeAPI(strings.TrimPrefix(srv.URL, "https://"))
	return &Deployer{API: api, Config: Config{
		Bucket: "appit-bundles", ExecutionRoleARN: "arn:aws:iam::1:role/appit", PollInterval: time.Millisecond,
		TimeoutSeconds: 60, ProbeClient: srv.Client(),
	}}, api
}

func request() Request {
	return Request{ProjectID: "prj_abc", DeploymentID: "dep_1", CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		ArtifactKey: "prj_abc/dep_1.zip", ArtifactVersion: "v1", Entry: "dist/server.js",
		Env: map[string]string{"API_URL": "https://x", "PORT": "8080", "NODE_ENV": "staging"}}
}

func ok(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func TestFirstDeployCreatesFunctionAndEndpoint(t *testing.T) {
	d, api := newDeployer(t, ok)
	var log bytes.Buffer
	res, err := d.Deploy(context.Background(), request(), &log)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log.String())
	}

	in := api.createdFunction
	if in == nil || aws.ToString(in.FunctionName) != "appit-prj-abc" {
		t.Fatalf("CreateWebFunction input = %+v", in)
	}
	ep := in.EndpointConfig
	if aws.ToString(ep.EndpointName) != "production" || ep.EndpointType != types.EndpointTypeHomeRegion ||
		ep.AuthType != types.AuthTypeApplicationManaged || ep.AutoDeploymentMode != types.AutoDeploymentModeDisabled {
		t.Errorf("endpoint config = %+v", ep)
	}
	code := in.RevisionConfig.BuildConfig.CodeConfig.S3Object
	if aws.ToString(code.Bucket) != "appit-bundles" || aws.ToString(code.Key) != "prj_abc/dep_1.zip" || aws.ToString(code.VersionId) != "v1" {
		t.Errorf("code = %+v", code)
	}
	if rt := aws.ToString(in.RevisionConfig.BuildConfig.RuntimeConfig.Runtime); rt != "nodejs24.x" {
		t.Errorf("runtime = %q", rt)
	}
	svc := in.RevisionConfig.ServiceConfig
	env := svc.EnvironmentVariables
	if env["PORT"] != "3000" || env["AWS_LAMBDA_NODEJS_ENTRYPOINT"] != "dist/server.js" ||
		env["API_URL"] != "https://x" || env["NODE_ENV"] != "staging" {
		t.Errorf("env = %v (PORT and the entrypoint must not be overridable; other project vars must pass through)", env)
	}
	if aws.ToString(svc.ExecutionRoleArn) != "arn:aws:iam::1:role/appit" || aws.ToInt32(svc.TimeoutSeconds) != 60 || svc.EgressNetworkConnectorArn != nil {
		t.Errorf("service config = %+v", svc)
	}

	if res.RevisionID != "rev-1" || res.RevisionARN != "arn:rev:rev-1" || res.URL != "https://"+api.domain || res.FirstResponse <= 0 {
		t.Errorf("result = %+v", res)
	}
	if got := api.weights(); got != "rev-1=100" {
		t.Errorf("endpoint weights = %s", got)
	}
	for _, want := range []string{"creating web function", "waiting for it to become active", "now serves revision rev-1", "first request (cold start): HTTP 200"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log missing %q:\n%s", want, log.String())
		}
	}
}

func TestLaterDeployCreatesRevisionAndSwitchesTraffic(t *testing.T) {
	d, api := newDeployer(t, ok)
	d.Config.NetworkConnectorARN = "arn:connector:1"
	if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	req := request()
	req.DeploymentID, req.ArtifactVersion = "dep_2", "v2"
	res, err := d.Deploy(context.Background(), req, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if api.createdRevision == nil || aws.ToString(api.createdRevision.BuildConfig.CodeConfig.S3Object.VersionId) != "v2" {
		t.Fatalf("second deploy should create a revision from v2: %+v", api.createdRevision)
	}
	if aws.ToString(api.createdRevision.ServiceConfig.EgressNetworkConnectorArn) != "arn:connector:1" {
		t.Error("network connector not set on the revision")
	}
	if !strings.Contains(aws.ToString(api.createdRevision.Description), "dep_2 (0123456)") {
		t.Errorf("description = %q", aws.ToString(api.createdRevision.Description))
	}
	if res.RevisionID != "rev-2" || api.weights() != "rev-2=100" {
		t.Fatalf("traffic not switched: result %+v, weights %s", res, api.weights())
	}
}

func TestDeployWaitsForEndpointCreation(t *testing.T) {
	d, api := newDeployer(t, ok)
	api.endpointPollsToActive = 5 // revision becomes Active after only two polls
	res, err := d.Deploy(context.Background(), request(), &bytes.Buffer{})
	if err != nil || res == nil || api.weights() != "rev-1=100" {
		t.Fatalf("pending endpoint was not waited for: result=%+v, err=%v", res, err)
	}
}

func TestDeployEndpointReadinessTimeoutKeepsTraffic(t *testing.T) {
	d, api := newDeployer(t, ok)
	if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	api.endpoint.pendingPolls = 1 << 30 // an independent endpoint update is busy
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := d.Deploy(ctx, request(), &bytes.Buffer{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if got := api.weights(); got != "rev-1=100" {
		t.Fatalf("traffic moved before readiness: %s", got)
	}
}

func TestDeployCreatesMissingEndpoint(t *testing.T) {
	d, api := newDeployer(t, ok)
	if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	api.noEndpoint = true
	if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !api.createdEndpoint || api.weights() != "rev-2=100" {
		t.Fatalf("endpoint should be recreated pointing at rev-2: created=%v weights=%s", api.createdEndpoint, api.weights())
	}
}

func TestDeployFailures(t *testing.T) {
	t.Run("failed revision", func(t *testing.T) {
		d, api := newDeployer(t, ok)
		api.failRevision = true
		_, err := d.Deploy(context.Background(), request(), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "code could not be loaded") || !strings.Contains(err.Error(), "S3AccessDenied") {
			t.Fatalf("err = %v", err)
		}
		if api.weights() != "rev-1=100" {
			// The fake's initial endpoint already points at rev-1; a later
			// failed revision must never receive traffic.
			t.Fatalf("weights = %s", api.weights())
		}
	})
	t.Run("failed later revision keeps traffic on the old one", func(t *testing.T) {
		d, api := newDeployer(t, ok)
		if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		api.failRevision = true
		if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err == nil {
			t.Fatal("expected failure")
		}
		if api.weights() != "rev-1=100" {
			t.Fatalf("traffic moved to a failed revision: %s", api.weights())
		}
	})
	t.Run("unversioned artifact", func(t *testing.T) {
		d, _ := newDeployer(t, ok)
		req := request()
		req.ArtifactVersion = ""
		if _, err := d.Deploy(context.Background(), req, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "versioned") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("timeout waiting for revision", func(t *testing.T) {
		d, api := newDeployer(t, ok)
		api.pollsToActive = 1 << 30
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := d.Deploy(ctx, request(), &bytes.Buffer{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestBrokenReleaseRollsBack(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusOK)
	d, api := newDeployer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(status.Load())) })
	if _, err := d.Deploy(context.Background(), request(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	// A release that fails to start (the platform answers 502) is rolled back.
	status.Store(http.StatusBadGateway)
	req := request()
	req.DeploymentID, req.ArtifactVersion = "dep_2", "v2"
	var log bytes.Buffer
	_, err := d.Deploy(context.Background(), req, &log)
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") || !strings.Contains(err.Error(), "previous release is serving again") {
		t.Fatalf("err = %v\n%s", err, log.String())
	}
	if api.weights() != "rev-1=100" || !strings.Contains(log.String(), "rolling back") {
		t.Fatalf("weights after rollback = %s\n%s", api.weights(), log.String())
	}

	// The app's own 500 is reported, not treated as a failed release.
	status.Store(http.StatusInternalServerError)
	req.DeploymentID, req.ArtifactVersion = "dep_3", "v3"
	log.Reset()
	if _, err := d.Deploy(context.Background(), req, &log); err != nil || !strings.Contains(log.String(), "warning: the app answered 500") {
		t.Fatalf("500 release: err=%v\n%s", err, log.String())
	}
	if api.weights() != "rev-3=100" {
		t.Errorf("weights = %s", api.weights())
	}
}

func TestBrokenFirstReleaseFails(t *testing.T) {
	d, _ := newDeployer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) })
	_, err := d.Deploy(context.Background(), request(), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no earlier release") {
		t.Fatalf("err = %v", err)
	}
}

func TestProbeNetworkProblemsDoNotFailTheRelease(t *testing.T) {
	var log bytes.Buffer
	d, _ := newDeployer(t, ok)
	d.Config.ProbeClient = &http.Client{Timeout: time.Second} // does not trust the test certificate
	res, err := d.Deploy(context.Background(), request(), &log)
	if err != nil || res.FirstResponse != 0 || !strings.Contains(log.String(), "warning: first request") {
		t.Fatalf("res=%+v err=%v\n%s", res, err, log.String())
	}
}

func TestFunctionName(t *testing.T) {
	if got := FunctionName("prj_1f2e3d4c5b6a7980"); got != "appit-prj-1f2e3d4c5b6a7980" {
		t.Fatalf("FunctionName = %q", got)
	}
}

type testRoutes struct {
	url          string
	err          error
	slug, origin string
}

func (r *testRoutes) Publish(_ context.Context, slug, arn, name, endpoint, origin string) (string, error) {
	r.slug, r.origin = slug, origin
	if arn == "" || name != "appit-prj-abc" || endpoint != "production" {
		return "", errors.New("incorrect route identity")
	}
	return r.url, r.err
}
func TestDeploymentPublishesProtectedRoute(t *testing.T) {
	d, api := newDeployer(t, ok)
	routes := &testRoutes{url: "https://example.apps.example.com"}
	d.Routes = routes
	req := request()
	req.ProjectSlug = "example"
	var output bytes.Buffer
	res, err := d.Deploy(context.Background(), req, &output)
	if err != nil {
		t.Fatal(err)
	}
	if api.createdFunction.EndpointConfig.AuthType != types.AuthTypeIamAuth {
		t.Fatal("origin created without IAM protection")
	}
	if res.URL != routes.url || routes.slug != req.ProjectSlug || routes.origin != api.domain {
		t.Fatalf("route = %+v, result = %+v", routes, res)
	}
	routes.err = errors.New("route publishing failed")
	if _, err := d.Deploy(context.Background(), req, &output); err == nil || !strings.Contains(err.Error(), "route publishing failed") {
		t.Fatalf("routing failure = %v", err)
	}
}

type failingLogSubscriptions struct{}

func (failingLogSubscriptions) Configure(context.Context, string) error {
	return errors.New("subscription rejected")
}
func TestSubscriptionFailurePreventsRelease(t *testing.T) {
	d, api := newDeployer(t, ok)
	d.Logs = failingLogSubscriptions{}
	var output bytes.Buffer
	if _, err := d.Deploy(context.Background(), request(), &output); err == nil || api.createdFunction != nil {
		t.Fatal("release proceeded without runtime subscription")
	}
}

func TestProbeWaitsForRoutePropagation(t *testing.T) {
	calls := 0
	d, _ := newDeployer(t, ok)
	d.Routes = &testRoutes{}
	var output bytes.Buffer
	// The configured probe client points at an httptest server through its URL
	// supplied by the fake API's endpoint.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("X-Appit-Route", "missing")
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	d.Config.ProbeClient = server.Client()
	if elapsed, status := d.probe(context.Background(), server.URL, &output); elapsed == 0 || status != 200 || calls != 2 || strings.Contains(output.String(), "HTTP 404") {
		t.Fatalf("calls=%d log=%s", calls, output.String())
	}
}

func TestProjectIDFromFunctionName(t *testing.T) {
	for _, id := range []string{"prj_1f2e3d4c5b6a7980", "prj_1"} {
		got, ok := ProjectIDFromFunctionName(FunctionName(id))
		if !ok || got != id {
			t.Errorf("round trip %q = %q, %v", id, got, ok)
		}
	}
	for _, name := range []string{"appit-", "appit-prj", "other-prj-1", "appit--1", "appit-prj-"} {
		if id, ok := ProjectIDFromFunctionName(name); ok {
			t.Errorf("%q parsed as %q", name, id)
		}
	}
}
