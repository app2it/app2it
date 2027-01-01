package deployer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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

	"github.com/app2it/app2it/pkg/models"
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
	endpoint  *fakeEndpoint            // production
	others    map[string]*fakeEndpoint // next and previews
	nextRev   int

	createdFunction *lambdaweb.CreateWebFunctionInput
	createdRevision *lambdaweb.CreateWebFunctionRevisionInput
	createdEndpoint bool
}

type fakeRevision struct {
	polls int
	state types.RevisionState
	seq   int // creation order
}

type fakeEndpoint struct {
	weights       []types.RevisionWeight
	pendingPolls  int
	creationPolls int
}

func newFakeAPI(domain string) *fakeAPI {
	return &fakeAPI{domain: domain, pollsToActive: 2, functions: map[string]bool{}, revisions: map[string]*fakeRevision{}, others: map[string]*fakeEndpoint{}}
}

// lookup returns the named endpoint, nil when missing. Callers hold mu.
func (f *fakeAPI) lookup(name string) *fakeEndpoint {
	if name == DefaultEndpointName {
		if f.noEndpoint {
			return nil
		}
		return f.endpoint
	}
	return f.others[name]
}

func (f *fakeAPI) newRevision() string {
	f.nextRev++
	id := fmt.Sprintf("rev-%d", f.nextRev)
	f.revisions[id] = &fakeRevision{state: types.RevisionStatePending, seq: f.nextRev}
	return id
}

func notFound() error { return &types.ResourceNotFoundException{Message: aws.String("not found")} }

func (f *fakeAPI) GetWebFunction(_ context.Context, in *lambdaweb.GetWebFunctionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.functions[aws.ToString(in.FunctionName)] {
		return nil, notFound()
	}
	return &lambdaweb.GetWebFunctionOutput{FunctionName: in.FunctionName, FunctionArn: aws.String("arn:fn"), State: types.FunctionStateActive}, nil
}

func (f *fakeAPI) CreateWebFunction(_ context.Context, in *lambdaweb.CreateWebFunctionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdFunction = in
	f.functions[aws.ToString(in.FunctionName)] = true
	id := f.newRevision()
	ep := &fakeEndpoint{weights: []types.RevisionWeight{{RevisionId: aws.String(id), Weight: aws.Int32(100)}}, creationPolls: f.endpointPollsToActive}
	if first := aws.ToString(in.EndpointConfig.EndpointName); first == DefaultEndpointName {
		f.endpoint = ep
	} else {
		f.noEndpoint, f.others[first] = true, ep
	}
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
	ep := &fakeEndpoint{weights: in.RevisionWeights, pendingPolls: 1}
	if aws.ToString(in.EndpointName) != DefaultEndpointName {
		f.others[aws.ToString(in.EndpointName)] = ep
		return &lambdaweb.CreateWebFunctionEndpointOutput{DomainName: aws.String(f.domain)}, nil
	}
	f.createdEndpoint = true
	f.noEndpoint = false
	f.endpoint = ep
	return &lambdaweb.CreateWebFunctionEndpointOutput{DomainName: aws.String(f.domain)}, nil
}

func (f *fakeAPI) GetWebFunctionEndpoint(_ context.Context, in *lambdaweb.GetWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ep := f.lookup(aws.ToString(in.EndpointName))
	if ep == nil {
		return nil, notFound()
	}
	out := &lambdaweb.GetWebFunctionEndpointOutput{DomainName: aws.String(f.domain), State: types.EndpointStateActive,
		RevisionWeights: ep.weights, UpdateStatus: types.EndpointUpdateStatusSuccessful}
	if ep.creationPolls > 0 {
		ep.creationPolls--
		out.State = types.EndpointStatePending
	}
	if ep.pendingPolls > 0 {
		ep.pendingPolls--
		out.UpdateStatus = types.EndpointUpdateStatusInProgress
	}
	return out, nil
}

func (f *fakeAPI) UpdateWebFunctionEndpoint(_ context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ep := f.lookup(aws.ToString(in.EndpointName))
	if ep == nil {
		return nil, notFound()
	}
	if ep.creationPolls > 0 || ep.pendingPolls > 0 {
		return nil, &types.ConflictException{Message: aws.String("endpoint is not ready for an update")}
	}
	ep.weights = in.RevisionWeights
	ep.pendingPolls = 2
	return &lambdaweb.UpdateWebFunctionEndpointOutput{}, nil
}

func (f *fakeAPI) ListWebFunctionEndpoints(_ context.Context, in *lambdaweb.ListWebFunctionEndpointsInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.ListWebFunctionEndpointsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &lambdaweb.ListWebFunctionEndpointsOutput{}
	add := func(name string, ep *fakeEndpoint) {
		if ep != nil {
			out.Endpoints = append(out.Endpoints, types.FunctionEndpointSummary{EndpointName: aws.String(name), RevisionWeights: ep.weights})
		}
	}
	if !f.noEndpoint {
		add(DefaultEndpointName, f.endpoint)
	}
	for name, ep := range f.others {
		add(name, ep)
	}
	return out, nil
}

func (f *fakeAPI) ListWebFunctionRevisions(_ context.Context, in *lambdaweb.ListWebFunctionRevisionsInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.ListWebFunctionRevisionsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &lambdaweb.ListWebFunctionRevisionsOutput{}
	for id, r := range f.revisions {
		created := time.Unix(int64(r.seq), 0)
		out.Revisions = append(out.Revisions, types.FunctionRevisionSummary{RevisionId: aws.String(id), CreatedAt: &created, State: r.state})
	}
	return out, nil
}

func (f *fakeAPI) DeleteWebFunctionRevision(_ context.Context, in *lambdaweb.DeleteWebFunctionRevisionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionRevisionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revisions[aws.ToString(in.RevisionId)] == nil {
		return nil, notFound()
	}
	delete(f.revisions, aws.ToString(in.RevisionId))
	return &lambdaweb.DeleteWebFunctionRevisionOutput{}, nil
}

func (f *fakeAPI) DeleteWebFunction(_ context.Context, in *lambdaweb.DeleteWebFunctionInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.functions[aws.ToString(in.FunctionName)] {
		return nil, notFound()
	}
	delete(f.functions, aws.ToString(in.FunctionName))
	f.endpoint, f.others, f.revisions = nil, map[string]*fakeEndpoint{}, map[string]*fakeRevision{}
	return &lambdaweb.DeleteWebFunctionOutput{}, nil
}

func (f *fakeAPI) DeleteWebFunctionEndpoint(_ context.Context, in *lambdaweb.DeleteWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.others[aws.ToString(in.EndpointName)] == nil {
		return nil, notFound()
	}
	delete(f.others, aws.ToString(in.EndpointName))
	return &lambdaweb.DeleteWebFunctionEndpointOutput{}, nil
}

func (f *fakeAPI) weights() string { return f.weightsOf(DefaultEndpointName) }

func (f *fakeAPI) weightsOf(endpoint string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	ep := f.lookup(endpoint)
	if ep == nil {
		return ""
	}
	var parts []string
	for _, w := range ep.weights {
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
		Bucket: "app2it-bundles", ExecutionRoleARN: "arn:aws:iam::1:role/app2it", PollInterval: time.Millisecond,
		TimeoutSeconds: 60, ProbeClient: srv.Client(),
	}}, api
}

func request() Request {
	return Request{ProjectID: "prj_abc", DeploymentID: "dep_1", CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		ArtifactKey: "prj_abc/dep_1.zip", ArtifactVersion: "v1", Entry: "dist/server.js",
		Env: map[string]string{"API_URL": "https://x", "PORT": "8080", "NODE_ENV": "staging"}}
}

func ok(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func TestDeployUsesTheBundlesRuntime(t *testing.T) {
	d, api := newDeployer(t, ok)
	req := request()
	req.Runtime = "nodejs26.x"
	if _, err := d.Deploy(context.Background(), req, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if rt := aws.ToString(api.createdFunction.RevisionConfig.BuildConfig.RuntimeConfig.Runtime); rt != "nodejs26.x" {
		t.Errorf("runtime = %q", rt)
	}
}

func TestDeployPython(t *testing.T) {
	d, api := newDeployer(t, ok)
	req := request()
	req.Runtime, req.Entry, req.Env = "python3.15", "main:app", map[string]string{"API_URL": "https://x"}
	if _, err := d.Deploy(context.Background(), req, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	env := api.createdFunction.RevisionConfig.ServiceConfig.EnvironmentVariables
	if env["AWS_LAMBDA_PYTHON_ENTRYPOINT"] != "main:app" || env["API_URL"] != "https://x" || env["APP2IT_PROJECT_ID"] != "prj_abc" {
		t.Errorf("env = %v", env)
	}
	for _, k := range []string{"AWS_LAMBDA_NODEJS_ENTRYPOINT", "NODE_ENV"} {
		if v, ok := env[k]; ok {
			t.Errorf("%s = %q on a Python app", k, v)
		}
	}

	broken, _ := newDeployer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	if _, err := broken.Deploy(context.Background(), req, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "importing main:app") {
		t.Errorf("a Python app that doesn't start: %v", err)
	}
}

func TestFirstDeployCreatesFunctionAndEndpoint(t *testing.T) {
	d, api := newDeployer(t, ok)
	var log bytes.Buffer
	res, err := d.Deploy(context.Background(), request(), &log)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log.String())
	}

	in := api.createdFunction
	if in == nil || aws.ToString(in.FunctionName) != "app2it-prj-abc" {
		t.Fatalf("CreateWebFunction input = %+v", in)
	}
	ep := in.EndpointConfig
	if aws.ToString(ep.EndpointName) != "production" || ep.EndpointType != types.EndpointTypeHomeRegion ||
		ep.AuthType != types.AuthTypeApplicationManaged || ep.AutoDeploymentMode != types.AutoDeploymentModeDisabled {
		t.Errorf("endpoint config = %+v", ep)
	}
	code := in.RevisionConfig.BuildConfig.CodeConfig.S3Object
	if aws.ToString(code.Bucket) != "app2it-bundles" || aws.ToString(code.Key) != "prj_abc/dep_1.zip" || aws.ToString(code.VersionId) != "v1" {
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
	if aws.ToString(svc.ExecutionRoleArn) != "arn:aws:iam::1:role/app2it" || aws.ToInt32(svc.TimeoutSeconds) != 60 || svc.EgressNetworkConnectorArn != nil {
		t.Errorf("service config = %+v", svc)
	}

	if res.RevisionID != "rev-1" || res.RevisionARN != "arn:rev:rev-1" || res.URL != "https://"+api.domain || res.ColdResponse <= 0 || res.FirstResponse != 0 {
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

// A version without the key would leave its settings readable to anyone who can
// read the function in AWS.
func TestEveryVersionUsesTheAppsKey(t *testing.T) {
	d, api := newDeployer(t, ok)
	d.Config.AppsKMSKeyARN = "arn:key"
	for _, id := range []string{"dep_1", "dep_2"} {
		req := request()
		req.DeploymentID = id
		if _, err := d.Deploy(context.Background(), req, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	if k := aws.ToString(api.createdFunction.RevisionConfig.KmsKeyArn); k != "arn:key" {
		t.Errorf("first version's key = %q", k)
	}
	if k := aws.ToString(api.createdRevision.KmsKeyArn); k != "arn:key" {
		t.Errorf("second version's key = %q", k)
	}
	d.Config.AppsKMSKeyARN = "" // development: AWS's own key, not an empty ARN
	if in := d.revisionConfig(request(), "arn:role"); in.KmsKeyArn != nil {
		t.Errorf("key = %q", *in.KmsKeyArn)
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
	if got := FunctionName("prj_1f2e3d4c5b6a7980"); got != "app2it-prj-1f2e3d4c5b6a7980" {
		t.Fatalf("FunctionName = %q", got)
	}
}

type testRoutes struct {
	mu           sync.Mutex
	url          string
	err          error
	slug, origin string
	published    []string // "label endpoint private"
}

func (r *testRoutes) Publish(_ context.Context, slug, arn, name, endpoint, origin string, access RouteAccess) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.published = append(r.published, fmt.Sprintf("%s %s %v", slug, endpoint, access.Private))
	if endpoint == DefaultEndpointName {
		r.slug, r.origin = slug, origin
	}
	if arn == "" || name != "app2it-prj-abc" || access.ProjectID != "prj_abc" || (endpoint == DefaultEndpointName) == access.Private {
		return "", errors.New("incorrect route identity")
	}
	if r.url == "" {
		return "https://" + origin, r.err
	}
	return r.url, r.err
}

func (r *testRoutes) ProbeCookie(_ context.Context, label string, access RouteAccess) (string, error) {
	if !access.Private {
		return "", nil
	}
	return "__Host-app2it-preview=token-for-" + label, nil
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
	calls, lastMiss := 0, 4 // one server has the route, then another doesn't
	d, _ := newDeployer(t, ok)
	d.Routes = &testRoutes{}
	var output bytes.Buffer
	// The configured probe client points at an httptest server through its URL
	// supplied by the fake API's endpoint.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 || calls == lastMiss {
			w.Header().Set("X-App2it-Route", "missing")
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(200)
	}))
	defer server.Close()
	d.Config.ProbeClient = server.Client()
	if elapsed, status, err := d.probe(context.Background(), Request{}, server.URL, "", &output); err != nil || elapsed == 0 || status != 200 || calls != lastMiss+settledAnswers || strings.Contains(output.String(), "HTTP 404") {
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
	for _, name := range []string{"app2it-", "app2it-prj", "other-prj-1", "app2it--1", "app2it-prj-"} {
		if id, ok := ProjectIDFromFunctionName(name); ok {
			t.Errorf("%q parsed as %q", name, id)
		}
	}
}

// deployedOnce returns a routed deployer whose production endpoint already
// serves rev-1, and the routes it publishes to.
func deployedOnce(t *testing.T, handler http.HandlerFunc) (*Deployer, *fakeAPI, *testRoutes) {
	t.Helper()
	d, api := newDeployer(t, handler)
	routes := &testRoutes{}
	d.Routes = routes
	req := request()
	req.ProjectSlug, req.FirstLive = "shop", true
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil {
		t.Fatal(err)
	}
	routes.published = nil
	return d, api, routes
}

func TestLiveDeployWarmsAtNextBeforeSwitching(t *testing.T) {
	var cookies []string
	var mu sync.Mutex
	d, api, routes := deployedOnce(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cookies = append(cookies, r.Header.Get("Cookie"))
		mu.Unlock()
	})
	cookies = nil
	req := request()
	req.ProjectSlug = "shop"
	var log bytes.Buffer
	res, err := d.Deploy(context.Background(), req, &log)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log.String())
	}
	if got := strings.Join(routes.published, "; "); got != "shop--next next true; shop production false" {
		t.Fatalf("published = %s", got)
	}
	if api.weightsOf(NextEndpointName) != "rev-2=100" || api.weights() != "rev-2=100" {
		t.Fatalf("weights next=%s production=%s", api.weightsOf(NextEndpointName), api.weights())
	}
	if len(cookies) != 2 || cookies[0] != "__Host-app2it-preview=token-for-shop--next" || cookies[1] != "" {
		t.Fatalf("probe cookies = %q", cookies)
	}
	if res.ColdResponse <= 0 || res.FirstResponse <= 0 {
		t.Fatalf("timings = %+v", res)
	}
	if o := Outcome(res, nil); o.ColdResponseMS != res.ColdResponse.Milliseconds() || o.RevisionID != "rev-2" {
		t.Fatalf("outcome = %+v", o)
	}
}

func TestFailedWarmupLeavesLiveTrafficAlone(t *testing.T) {
	broken := false
	d, api, routes := deployedOnce(t, func(w http.ResponseWriter, r *http.Request) {
		if broken {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	broken = true
	req := request()
	req.ProjectSlug = "shop"
	_, err := d.Deploy(context.Background(), req, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "live traffic was not moved") {
		t.Fatalf("err = %v", err)
	}
	if api.weights() != "rev-1=100" {
		t.Fatalf("production weights = %s, want the old release", api.weights())
	}
	for _, p := range routes.published {
		if strings.Contains(p, "production") {
			t.Fatalf("live route touched: %v", routes.published)
		}
	}
}

func TestPreviewAndNextTargetsNeverTouchProduction(t *testing.T) {
	d, api, routes := deployedOnce(t, ok)
	preview := request()
	preview.ProjectSlug, preview.Target, preview.Label, preview.Endpoint = "shop", models.TargetPreview, "shop--feature", "pv-0123456789"
	res, err := d.Deploy(context.Background(), preview, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	next := request()
	next.ProjectSlug, next.Target = "shop", models.TargetNext
	if _, err := d.Deploy(context.Background(), next, io.Discard); err != nil {
		t.Fatal(err)
	}
	if api.weights() != "rev-1=100" || api.weightsOf("pv-0123456789") != "rev-2=100" || api.weightsOf(NextEndpointName) != "rev-3=100" {
		t.Fatalf("weights production=%s preview=%s next=%s", api.weights(), api.weightsOf("pv-0123456789"), api.weightsOf(NextEndpointName))
	}
	if got := strings.Join(routes.published, "; "); got != "shop--feature pv-0123456789 true; shop--next next true" {
		t.Fatalf("published = %s", got)
	}
	if res.ColdResponse <= 0 || res.FirstResponse != 0 {
		t.Fatalf("preview timings = %+v", res)
	}
	bad := request()
	bad.Target = models.TargetPreview
	if _, err := d.Deploy(context.Background(), bad, io.Discard); err == nil {
		t.Fatal("a preview without a label must fail")
	}
}

func TestPromoteMovesAnExistingRevisionLive(t *testing.T) {
	d, api, routes := deployedOnce(t, ok)
	next := request()
	next.ProjectSlug, next.Target = "shop", models.TargetNext
	staged, err := d.Deploy(context.Background(), next, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	routes.published = nil
	api.createdRevision = nil
	promote := Request{ProjectID: "prj_abc", ProjectSlug: "shop", DeploymentID: "dep_9", ArtifactVersion: "v1", RevisionID: staged.RevisionID}
	res, err := d.Deploy(context.Background(), promote, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if api.createdRevision != nil || api.weights() != staged.RevisionID+"=100" || res.RevisionID != staged.RevisionID {
		t.Fatalf("promote created=%v production=%s", api.createdRevision, api.weights())
	}
	if got := strings.Join(routes.published, "; "); got != "shop production false" {
		t.Fatalf("published = %s", got)
	}
	if res.FirstResponse <= 0 || res.ColdResponse != 0 {
		t.Fatalf("promote timings = %+v", res)
	}
}

func TestFirstLiveFailureDoesNotRestoreAPreviewRevision(t *testing.T) {
	broken := false
	d, api := newDeployer(t, func(w http.ResponseWriter, r *http.Request) {
		if broken {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	d.Routes = &testRoutes{}
	// The project's first push was a branch: its function exists with the
	// preview's revision on the production endpoint.
	preview := request()
	preview.ProjectSlug, preview.Target, preview.Label, preview.Endpoint = "shop", models.TargetPreview, "shop--b", "pv-0123456789"
	if _, err := d.Deploy(context.Background(), preview, io.Discard); err != nil {
		t.Fatal(err)
	}
	broken = true
	live := request()
	live.ProjectSlug, live.FirstLive = "shop", true
	_, err := d.Deploy(context.Background(), live, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no earlier release to restore") {
		t.Fatalf("err = %v", err)
	}
	if api.weights() != "rev-2=100" {
		t.Fatalf("production = %s; the preview's revision must not be restored", api.weights())
	}
}

func TestTasksRunBeforeLiveTrafficMoves(t *testing.T) {
	d, api, _ := deployedOnce(t, ok)
	staged := request()
	staged.ProjectSlug, staged.Target = "shop", models.TargetNext
	if _, err := d.Deploy(context.Background(), staged, io.Discard); err != nil {
		t.Fatal(err)
	}
	// rev-1 is live and rev-2 awaits promote.
	req := request()
	req.ProjectSlug = "shop"
	req.Tasks = func(_ context.Context, endpoint, url string) error {
		if endpoint != NextEndpointName || !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") ||
			api.weightsOf(NextEndpointName) != "rev-3=100" || api.weights() != "rev-1=100" {
			t.Errorf("task ran at %s %s with next=%s live=%s", endpoint, url, api.weightsOf(NextEndpointName), api.weights())
		}
		return errors.New("task migrate failed")
	}
	if _, err := d.Deploy(context.Background(), req, io.Discard); err == nil || !strings.Contains(err.Error(), "task migrate failed; live traffic was not moved") {
		t.Fatalf("err = %v", err)
	}
	if api.weights() != "rev-1=100" || api.weightsOf(NextEndpointName) != "rev-2=100" {
		t.Fatalf("after a failure live=%s next=%s", api.weights(), api.weightsOf(NextEndpointName))
	}
	ran := 0
	req.Tasks = func(context.Context, string, string) error { ran++; return nil }
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil || ran != 1 || api.weights() != "rev-4=100" {
		t.Fatalf("err = %v, ran %d, live %s", err, ran, api.weights())
	}
	req.Target = models.TargetNext
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil || ran != 2 || api.weights() != "rev-4=100" {
		t.Fatalf("verify-first: err = %v, ran %d, live %s", err, ran, api.weights())
	}
}

func TestTasksRunAtThePreviewsEndpoint(t *testing.T) {
	d, api, _ := deployedOnce(t, ok)
	const endpoint = "pv-0123456789"
	req := request()
	req.ProjectSlug, req.Target, req.Label, req.Endpoint = "shop", models.TargetPreview, "shop--b", endpoint
	var failure error
	ran := ""
	req.Tasks = func(_ context.Context, at, _ string) error { ran = at; return failure }
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil || ran != endpoint {
		t.Fatalf("err = %v, ran at %q", err, ran)
	}
	good := api.weightsOf(endpoint)
	failure = errors.New("task migrate failed")
	if _, err := d.Deploy(context.Background(), req, io.Discard); !errors.Is(err, failure) || api.weightsOf(endpoint) != good || api.weights() != "rev-1=100" {
		t.Fatalf("after a failure: %v, preview=%s live=%s", err, api.weightsOf(endpoint), api.weights())
	}
}

func TestAFirstReleaseHasNoLiveEndpointUntilItsTasksSucceed(t *testing.T) {
	d, api := newDeployer(t, ok)
	routes := &testRoutes{}
	d.Routes = routes
	req := request()
	req.ProjectSlug, req.FirstLive = "shop", true
	failure := errors.New("task migrate failed")
	req.Tasks = func(context.Context, string, string) error { return failure }
	if _, err := d.Deploy(context.Background(), req, io.Discard); !errors.Is(err, failure) {
		t.Fatalf("err = %v", err)
	}
	if api.lookup(DefaultEndpointName) != nil || strings.Join(routes.published, "; ") != "shop--next next true" {
		t.Fatalf("a live endpoint exists, or was published: %v", routes.published)
	}
	failure = nil
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !api.createdEndpoint || routes.slug != "shop" {
		t.Fatalf("not live: %v", routes.published)
	}
}

func TestAReleaseAwaitingPromoteCreatesNoLiveEndpoint(t *testing.T) {
	d, api := newDeployer(t, ok)
	d.Routes = &testRoutes{}
	req := request()
	req.ProjectSlug, req.Target = "shop", models.TargetNext
	if _, err := d.Deploy(context.Background(), req, io.Discard); err != nil {
		t.Fatal(err)
	}
	if api.lookup(DefaultEndpointName) != nil || api.weightsOf(NextEndpointName) != "rev-1=100" {
		t.Fatal("the first verify-first release has a live endpoint")
	}
}

func TestRemoveEndpoint(t *testing.T) {
	d, api, _ := deployedOnce(t, ok)
	preview := request()
	preview.ProjectSlug, preview.Target, preview.Label, preview.Endpoint = "shop", models.TargetPreview, "shop--b", "pv-0123456789"
	if _, err := d.Deploy(context.Background(), preview, io.Discard); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the second removal finds nothing and succeeds
		if err := d.RemoveEndpoint(context.Background(), "prj_abc", "pv-0123456789"); err != nil {
			t.Fatal(err)
		}
	}
	if api.weightsOf("pv-0123456789") != "" || api.weights() != "rev-1=100" {
		t.Fatal("wrong endpoint removed")
	}
	if err := d.RemoveEndpoint(context.Background(), "prj_abc", DefaultEndpointName); err == nil {
		t.Fatal("removed the production endpoint")
	}
}

func TestOldRevisionsArePruned(t *testing.T) {
	d, api, _ := deployedOnce(t, ok)
	// A preview pins an early revision; it must survive however old it gets.
	preview := request()
	preview.ProjectSlug, preview.Target, preview.Label, preview.Endpoint = "shop", models.TargetPreview, "shop--b", "pv-0123456789"
	if _, err := d.Deploy(context.Background(), preview, io.Discard); err != nil {
		t.Fatal(err)
	}
	pinned := api.weightsOf("pv-0123456789")
	var log bytes.Buffer
	for i := 0; i < 15; i++ {
		req := request()
		req.ProjectSlug = "shop"
		if _, err := d.Deploy(context.Background(), req, &log); err != nil {
			t.Fatal(err)
		}
	}
	api.mu.Lock()
	n := len(api.revisions)
	_, kept := api.revisions[strings.TrimSuffix(pinned, "=100")]
	api.mu.Unlock()
	if n != KeepRevisions+1 || !kept {
		t.Fatalf("revisions = %d (pinned kept: %v), want %d plus the preview's", n, kept, KeepRevisions)
	}
	if !strings.Contains(log.String(), "old revision(s)") {
		t.Errorf("pruning not logged:\n%s", log.String())
	}
}

func TestDeleteProjectFunction(t *testing.T) {
	d, api, _ := deployedOnce(t, ok)
	for i := 0; i < 2; i++ {
		if err := d.DeleteProject(context.Background(), "prj_abc"); err != nil {
			t.Fatal(err)
		}
	}
	if api.functions["app2it-prj-abc"] || len(api.revisions) != 0 {
		t.Fatal("function survived deletion")
	}
}

func TestRevisionSetsApp2itSignInVariables(t *testing.T) {
	d, _ := newDeployer(t, ok)
	req := request()
	req.Env["APP2IT_ISSUER"] = "https://evil.example" // a project value never wins
	cfg := d.revisionConfig(req, "arn:aws:iam::1:role/app2it")
	if env := cfg.ServiceConfig.EnvironmentVariables; env["APP2IT_PROJECT_ID"] != "prj_abc" || env["APP2IT_ISSUER"] != "" || env["APP2IT_JWKS_URL"] != "" {
		t.Fatalf("without an issuer: %v", env)
	}
	d.Config.AppAuthIssuer = "https://api.example.test"
	env := d.revisionConfig(req, "arn:aws:iam::1:role/app2it").ServiceConfig.EnvironmentVariables
	if env["APP2IT_ISSUER"] != "https://api.example.test" || env["APP2IT_PROJECT_ID"] != "prj_abc" ||
		env["APP2IT_JWKS_URL"] != "https://api.example.test/.well-known/app2it/jwks.json" || env["API_URL"] != "https://x" {
		t.Fatalf("env = %v", env)
	}
}

func TestJobsRaiseTheRequestLimit(t *testing.T) {
	d, _ := newDeployer(t, ok)
	for _, c := range []struct{ config, jobs, want int32 }{
		{60, 0, 60}, {60, 45, 60}, {60, 900, 900}, {0, 0, 0}, {0, 10, 30}, {0, 300, 300},
	} {
		d.Config.TimeoutSeconds = c.config
		req := request()
		req.TimeoutSeconds = c.jobs
		if got := aws.ToInt32(d.revisionConfig(req, "arn:role").ServiceConfig.TimeoutSeconds); got != c.want {
			t.Errorf("limit %d with jobs needing %d = %d, want %d", c.config, c.jobs, got, c.want)
		}
	}
}

func TestFunctionPrefixKeepsAnInstallationsNames(t *testing.T) {
	t.Cleanup(func() { SetFunctionPrefix("app2it-") })
	if got := FunctionName("prj_abc"); got != "app2it-prj-abc" {
		t.Errorf("default = %q", got)
	}
	SetFunctionPrefix("acme-")
	if got := FunctionName("prj_abc"); got != "acme-prj-abc" {
		t.Errorf("custom prefix = %q", got)
	}
	if id, ok := ProjectIDFromFunctionName("acme-prj-abc"); !ok || id != "prj_abc" {
		t.Errorf("inverse = %q, %v", id, ok)
	}
}

func TestProbeKnowsTheHoldingPage(t *testing.T) {
	var log bytes.Buffer
	d, _ := newDeployer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-App2it-Route", "maintenance")
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	res, err := d.Deploy(context.Background(), request(), &log)
	if err != nil || res.FirstResponse != 0 || res.ColdResponse != 0 || !strings.Contains(log.String(), "in maintenance") || strings.Contains(log.String(), "warning") {
		t.Fatalf("res=%+v err=%v\n%s", res, err, log.String())
	}
}

func TestDisablingAnAppStopsItsRelease(t *testing.T) {
	for _, when := range []string{"before the tasks", "during the tasks", "at the live switch"} {
		t.Run(when, func(t *testing.T) {
			var disabled atomic.Bool
			var api *fakeAPI
			d, api, _ := deployedOnce(t, func(w http.ResponseWriter, _ *http.Request) {
				if when == "at the live switch" && api != nil && api.weights() == "rev-2=100" {
					disabled.Store(true)
				}
				if disabled.Load() { // what the edge answers, however broken the release is
					w.Header().Set("X-App2it-Route", "disabled")
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			ran := 0
			req := request()
			req.ProjectSlug = "shop"
			req.InService = func(context.Context) error {
				if disabled.Load() {
					return errors.New("the app is disabled")
				}
				return nil
			}
			req.Tasks = func(context.Context, string, string) error {
				ran++
				disabled.Store(when == "during the tasks")
				return nil
			}
			disabled.Store(when == "before the tasks")
			_, err := d.Deploy(context.Background(), req, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "the app is disabled") || api.weights() != "rev-1=100" {
				t.Fatalf("err = %v, live = %s", err, api.weights())
			}
			if (ran == 0) != (when == "before the tasks") {
				t.Fatalf("tasks ran %d times", ran)
			}
		})
	}
}

// CloudFront's servers learn one by one that an app is enabled again.
func TestADeployRightAfterEnablingWaitsForTheRoute(t *testing.T) {
	calls := 0
	d, api, _ := deployedOnce(t, ok)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls <= 3 {
			w.Header().Set("X-App2it-Route", "disabled")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusBadGateway) // the release is broken
	}))
	defer srv.Close()
	d.Routes = &testRoutes{url: srv.URL}
	req := request()
	req.ProjectSlug = "shop"
	req.InService = func(context.Context) error { return nil }
	d.Config.ProbeClient = srv.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := d.Deploy(ctx, req, io.Discard); err == nil || !strings.Contains(err.Error(), "HTTP 502") || api.weights() != "rev-1=100" {
		t.Fatalf("err = %v, live = %s", err, api.weights())
	}
}
