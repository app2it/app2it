// Package deployer releases built bundles to AWS Lambda Web Functions
// : one Web Function per project with a "production"
// endpoint, a new revision per deployment, and traffic switched to it once
// the revision is active.
package deployer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"

	"github.com/app2it/app2it/pkg/models"
)

// API is the part of the lambdaweb client the deployer uses.
type API interface {
	GetWebFunction(ctx context.Context, in *lambdaweb.GetWebFunctionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionOutput, error)
	CreateWebFunction(ctx context.Context, in *lambdaweb.CreateWebFunctionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionOutput, error)
	CreateWebFunctionRevision(ctx context.Context, in *lambdaweb.CreateWebFunctionRevisionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionRevisionOutput, error)
	GetWebFunctionRevision(ctx context.Context, in *lambdaweb.GetWebFunctionRevisionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionRevisionOutput, error)
	CreateWebFunctionEndpoint(ctx context.Context, in *lambdaweb.CreateWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.CreateWebFunctionEndpointOutput, error)
	GetWebFunctionEndpoint(ctx context.Context, in *lambdaweb.GetWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionEndpointOutput, error)
	UpdateWebFunctionEndpoint(ctx context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error)
	DeleteWebFunctionEndpoint(ctx context.Context, in *lambdaweb.DeleteWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionEndpointOutput, error)
	ListWebFunctionEndpoints(ctx context.Context, in *lambdaweb.ListWebFunctionEndpointsInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.ListWebFunctionEndpointsOutput, error)
	ListWebFunctionRevisions(ctx context.Context, in *lambdaweb.ListWebFunctionRevisionsInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.ListWebFunctionRevisionsOutput, error)
	DeleteWebFunctionRevision(ctx context.Context, in *lambdaweb.DeleteWebFunctionRevisionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionRevisionOutput, error)
	DeleteWebFunction(ctx context.Context, in *lambdaweb.DeleteWebFunctionInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.DeleteWebFunctionOutput, error)
}

// DeleteProject removes a deleted project's Web Function (with its endpoints
// and revisions) and, when project roles are in use, its execution role. Both
// tolerate "already gone".
func (d *Deployer) DeleteProject(ctx context.Context, projectID string) error {
	_, err := d.API.DeleteWebFunction(ctx, &lambdaweb.DeleteWebFunctionInput{FunctionName: aws.String(FunctionName(projectID))})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("delete web function: %w", err)
	}
	if roles, ok := d.Roles.(*ProjectRoles); ok && roles != nil {
		return roles.Delete(ctx, projectID)
	}
	return nil
}

// KeepRevisions is how many of a function's newest revisions survive pruning
// besides those an endpoint serves. Web Functions allow 50 revisions per
// function (verified Oct 19); rollback reuses bundles, not old revisions.
const KeepRevisions = 10

// pruneRevisions deletes revisions that no endpoint serves, keeping the
// newest KeepRevisions. It is best effort: a failure is logged, and the next
// release tries again.
func (d *Deployer) pruneRevisions(ctx context.Context, name string, log io.Writer) {
	serving := map[string]bool{}
	var token *string
	for {
		out, err := d.API.ListWebFunctionEndpoints(ctx, &lambdaweb.ListWebFunctionEndpointsInput{FunctionName: aws.String(name), NextToken: token})
		if err != nil {
			fmt.Fprintf(log, "# warning: could not list endpoints to prune old revisions: %v\n", err)
			return
		}
		for _, ep := range out.Endpoints {
			for _, w := range ep.RevisionWeights {
				serving[aws.ToString(w.RevisionId)] = true
			}
		}
		if token = out.NextToken; aws.ToString(token) == "" {
			break
		}
	}
	var revisions []types.FunctionRevisionSummary
	token = nil
	for {
		out, err := d.API.ListWebFunctionRevisions(ctx, &lambdaweb.ListWebFunctionRevisionsInput{FunctionName: aws.String(name), NextToken: token})
		if err != nil {
			fmt.Fprintf(log, "# warning: could not list revisions to prune: %v\n", err)
			return
		}
		revisions = append(revisions, out.Revisions...)
		if token = out.NextToken; aws.ToString(token) == "" {
			break
		}
	}
	sort.Slice(revisions, func(i, j int) bool {
		return aws.ToTime(revisions[i].CreatedAt).After(aws.ToTime(revisions[j].CreatedAt))
	})
	deleted := 0
	for i, r := range revisions {
		id := aws.ToString(r.RevisionId)
		if i < KeepRevisions || serving[id] {
			continue
		}
		if _, err := d.API.DeleteWebFunctionRevision(ctx, &lambdaweb.DeleteWebFunctionRevisionInput{FunctionName: aws.String(name), RevisionId: aws.String(id)}); err != nil && !isNotFound(err) {
			fmt.Fprintf(log, "# warning: could not delete old revision %s: %v\n", id, err)
			continue
		}
		deleted++
	}
	if deleted > 0 {
		fmt.Fprintf(log, "# removed %d old revision(s); %d remain\n", deleted, len(revisions)-deleted)
	}
}

// RemoveEndpoint deletes a preview's endpoint; one already gone is fine.
// The production endpoint is never removed this way.
func (d *Deployer) RemoveEndpoint(ctx context.Context, projectID, endpoint string) error {
	if endpoint == d.endpoint() || endpoint == "" {
		return fmt.Errorf("refusing to remove endpoint %q", endpoint)
	}
	_, err := d.API.DeleteWebFunctionEndpoint(ctx, &lambdaweb.DeleteWebFunctionEndpointInput{
		FunctionName: aws.String(FunctionName(projectID)), EndpointName: aws.String(endpoint)})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("delete endpoint %s: %w", endpoint, err)
	}
	return nil
}

// Defaults.
const (
	DefaultRuntime      = "nodejs24.x"
	DefaultEndpointName = "production"
	// AppPort is where the runtime expects the app (AWS_LAMBDA_HTTP_ENDPOINT
	// is 0.0.0.0:3000); PORT is set to it so process.env.PORT apps work.
	AppPort = "3000"
)

// LaunchRegions are where Lambda Web Functions launched (October 2026).
var LaunchRegions = []string{"us-east-1", "us-east-2", "us-west-2", "ap-northeast-1", "eu-west-1"}

// LaunchRegion reports whether region is one of LaunchRegions.
func LaunchRegion(region string) bool {
	for _, r := range LaunchRegions {
		if r == region {
			return true
		}
	}
	return false
}

// Config holds account-level settings shared by every deployment.
type Config struct {
	Bucket                 string // versioned S3 bucket holding bundles
	ExecutionRoleARN       string
	ProjectRolePrefix      string
	ProjectRoleBoundaryARN string
	NetworkConnectorARN    string // optional VPC access (Phase 5)
	AppsKMSKeyARN          string // encrypts each version's code and settings; AWS's own key if empty
	Runtime                string // default DefaultRuntime
	EndpointName           string // default DefaultEndpointName
	TimeoutSeconds         int32  // per request; 0 = service default (30)
	MaxConcurrency         int32  // per environment; 0 = service default (64)
	PollInterval           time.Duration
	// ProbeClient times the first request after a deploy. Optional.
	ProbeClient *http.Client
	// AppAuthIssuer is the control plane's public origin, the app2it sign-in
	// token issuer. When set, every function gets APP2IT_ISSUER and
	// APP2IT_JWKS_URL; APP2IT_PROJECT_ID is always set.
	AppAuthIssuer string
}

// RouteAccess says who may reach a published host. The router reads the
// project's app2it sign-in setting itself, when it writes the route,
// so a release and a protection change can never leave a host open.
type RouteAccess struct {
	ProjectID string
	Private   bool // a next or preview host: needs a share link unless protected
}

type RoutePublisher interface {
	// Publish(ctx, label, functionARN, functionName, endpoint, domain, access)
	// makes label.<domain> serve the endpoint and returns its URL.
	Publish(context.Context, string, string, string, string, string, RouteAccess) (string, error)
	// ProbeCookie returns a Cookie header value for the first-request probe
	// of label, or "" for a public host.
	ProbeCookie(context.Context, string, RouteAccess) (string, error)
}

type LogSubscriptions interface {
	Configure(context.Context, string) error
}

// Deployer releases bundles to Lambda Web Functions.
type Deployer struct {
	API    API
	Routes RoutePublisher
	Logs   LogSubscriptions
	Roles  ExecutionRoles
	Config Config
}

// Request is one bundle to release.
type Request struct {
	ProjectSlug     string
	ProjectID       string
	DeploymentID    string
	CommitSHA       string
	ArtifactKey     string
	ArtifactVersion string
	Entry           string            // bundle-relative file the runtime imports
	Runtime         string            // runtime the bundle was built for; "" = Config.Runtime
	Env             map[string]string // project environment variables
	// Target is models.TargetLive (default), TargetNext or TargetPreview.
	Target string
	// Label and Endpoint name a preview's host label and endpoint.
	Label, Endpoint string
	// RevisionID, for a promote, moves this existing revision live instead
	// of creating one.
	RevisionID string
	// TimeoutSeconds raises the release's request limit above
	// Config.TimeoutSeconds, for jobs that need longer.
	TimeoutSeconds int32
	// FirstLive means no earlier live release exists, so a failed live switch
	// has nothing to restore (the endpoint may hold a preview's revision).
	FirstLive bool
	// Tasks, when set, runs the release's deploy tasks once its private
	// endpoint serves it at url. An error keeps the release from going live.
	Tasks func(ctx context.Context, endpoint, url string) error
	// InService, when set, returns an error once the app is disabled. Then the
	// release stops, and what was served before is restored.
	InService func(ctx context.Context) error
}

func (r Request) inService(ctx context.Context) error {
	if r.InService == nil {
		return nil
	}
	return r.InService(ctx)
}

// Result describes a successful release.
type Result struct {
	FunctionARN string
	RevisionID  string
	RevisionARN string
	URL         string
	// FirstResponse is how long the first request took after traffic
	// switched (zero if the probe failed).
	FirstResponse time.Duration
	// ColdResponse is the first request at the next endpoint before a live
	// switch: the cold start that live traffic was spared (zero if none).
	ColdResponse time.Duration

	// replaced is what the endpoint served last by serve had before (nil if
	// it was new or already served this revision).
	replaced []types.RevisionWeight
}

// NextEndpointName serves a release awaiting promote, and warms live releases.
const NextEndpointName = "next"

// New returns a Deployer using AWS configuration from the environment.
// endpoint, when set, points the client at an emulator.
func New(ctx context.Context, region, endpoint string, cfg Config) (*Deployer, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	client := lambdaweb.NewFromConfig(awsCfg, func(o *lambdaweb.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})
	d := &Deployer{API: client, Config: cfg}
	if cfg.ProjectRolePrefix != "" || cfg.ProjectRoleBoundaryARN != "" {
		settings := RoleSettings{Prefix: cfg.ProjectRolePrefix, BoundaryARN: cfg.ProjectRoleBoundaryARN, Region: region}
		if err := settings.Validate(); err != nil {
			return nil, err
		}
		d.Roles = &ProjectRoles{API: iam.NewFromConfig(awsCfg), Settings: settings}
	}
	return d, nil
}

// functionPrefix starts every project's Web Function name. An installation
// keeps the prefix it was created with, because a change would strand its apps.
var functionPrefix = "app2it-"

// SetFunctionPrefix sets the prefix once at startup, from configuration.
func SetFunctionPrefix(prefix string) {
	if prefix != "" {
		functionPrefix = prefix
	}
}

// FunctionName is the Web Function for a project, stable across slug renames.
func FunctionName(projectID string) string {
	return functionPrefix + strings.ReplaceAll(projectID, "_", "-")
}

// ProjectIDFromFunctionName inverts FunctionName for generated project IDs
// ("prj_<hex>", one underscore). Callers must confirm the result with
// FunctionName, since IDs with other shapes don't round-trip.
func ProjectIDFromFunctionName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, functionPrefix)
	if !ok {
		return "", false
	}
	prefix, suffix, ok := strings.Cut(rest, "-")
	if !ok || prefix == "" || suffix == "" {
		return "", false
	}
	return prefix + "_" + suffix, true
}

func (d *Deployer) authType() types.AuthType {
	if d.Routes != nil {
		return types.AuthTypeIamAuth
	}
	return types.AuthTypeApplicationManaged
}

func (d *Deployer) runtime(req Request) string {
	return firstNonEmpty(req.Runtime, d.Config.Runtime, DefaultRuntime)
}
func (d *Deployer) endpoint() string {
	return firstNonEmpty(d.Config.EndpointName, DefaultEndpointName)
}

func (d *Deployer) poll() time.Duration {
	if d.Config.PollInterval > 0 {
		return d.Config.PollInterval
	}
	return 2 * time.Second
}

// Deploy creates a revision for the bundle, waits for it to become active,
// switches the production endpoint to it, and times the first request.
// ctx bounds the whole release.
func (d *Deployer) Deploy(ctx context.Context, req Request, log io.Writer) (*Result, error) {
	if req.ArtifactVersion == "" {
		return nil, errors.New("Lambda Web Functions require a versioned artifact; enable versioning on the artifact bucket")
	}
	if d.Routes != nil && !models.ValidSlug(req.ProjectSlug) {
		return nil, errors.New("routing requires a valid project slug")
	}
	name := FunctionName(req.ProjectID)
	if d.Logs != nil {
		if err := d.Logs.Configure(ctx, name); err != nil {
			return nil, err
		}
	}
	res := &Result{}
	if req.RevisionID != "" {
		fn, err := d.API.GetWebFunction(ctx, &lambdaweb.GetWebFunctionInput{FunctionName: aws.String(name)})
		if err != nil {
			return nil, fmt.Errorf("look up web function: %w", err)
		}
		res.FunctionARN, res.RevisionID = aws.ToString(fn.FunctionArn), req.RevisionID
		fmt.Fprintf(log, "\n# promoting revision %s of %s\n", req.RevisionID, name)
		return d.route(ctx, req, name, res, log)
	}
	roleARN := d.Config.ExecutionRoleARN
	if d.Roles != nil {
		var err error
		roleARN, err = d.Roles.ForProject(ctx, req.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("project execution role: %w", err)
		}
		if roleARN == "" {
			return nil, errors.New("project execution role provider returned no role")
		}
	}
	revision := d.revisionConfig(req, roleARN)

	fmt.Fprintf(log, "\n# deploying to Lambda Web Function %s\n", name)
	_, err := d.API.GetWebFunction(ctx, &lambdaweb.GetWebFunctionInput{FunctionName: aws.String(name)})
	switch {
	case isNotFound(err):
		first := d.firstEndpoint(req)
		fmt.Fprintf(log, "# creating web function and %s endpoint\n", first)
		out, err := retryExecutionRole(ctx, d.Roles != nil, d.poll(), func(callCtx context.Context) (*lambdaweb.CreateWebFunctionOutput, error) {
			return d.API.CreateWebFunction(callCtx, &lambdaweb.CreateWebFunctionInput{
				FunctionName: aws.String(name),
				RevisionConfig: &types.RevisionConfig{
					BuildConfig: revision.BuildConfig, ServiceConfig: revision.ServiceConfig, Description: revision.Description,
					KmsKeyArn: revision.KmsKeyArn,
				},
				EndpointConfig: &types.EndpointConfig{
					AuthType:           d.authType(),
					EndpointName:       aws.String(first),
					EndpointType:       types.EndpointTypeHomeRegion,
					AutoDeploymentMode: types.AutoDeploymentModeDisabled,
				},
				Tags: map[string]string{"app2it:project": req.ProjectID},
			})
		})
		if err != nil {
			return nil, fmt.Errorf("create web function: %w", err)
		}
		if out.Revision == nil {
			return nil, errors.New("create web function returned no revision")
		}
		res.FunctionARN = aws.ToString(out.FunctionArn)
		res.RevisionID = aws.ToString(out.Revision.RevisionId)
	case err != nil:
		return nil, fmt.Errorf("look up web function: %w", err)
	default:
		out, err := retryExecutionRole(ctx, d.Roles != nil, d.poll(), func(callCtx context.Context) (*lambdaweb.CreateWebFunctionRevisionOutput, error) {
			return d.API.CreateWebFunctionRevision(callCtx, revision)
		})
		if err != nil {
			return nil, fmt.Errorf("create revision: %w", err)
		}
		res.FunctionARN = aws.ToString(out.FunctionArn)
		res.RevisionID = aws.ToString(out.RevisionId)
	}
	fmt.Fprintf(log, "# created revision %s; waiting for it to become active\n", res.RevisionID)
	return d.route(ctx, req, name, res, log)
}

// route waits for the revision, then serves it at the request's target. A
// new live release is first served and probed at the private next host, so
// a release that fails to start never takes live traffic and the switch
// itself meets a warm revision.
func (d *Deployer) route(ctx context.Context, req Request, name string, res *Result, log io.Writer) (*Result, error) {
	rev, err := d.waitForRevision(ctx, name, res.RevisionID)
	if err != nil {
		return nil, err
	}
	res.RevisionARN = aws.ToString(rev.RevisionArn)

	switch req.Target {
	case models.TargetPreview:
		if req.Label == "" || req.Endpoint == "" {
			return nil, errors.New("a preview needs a host label and an endpoint")
		}
		res.URL, res.FirstResponse, err = d.serve(ctx, req, name, res, req.Endpoint, req.Label, true, false, log)
		if err == nil {
			err = d.runTasks(ctx, req, name, res, req.Endpoint, res.URL, log)
		}
	case models.TargetNext:
		res.URL, res.FirstResponse, err = d.serve(ctx, req, name, res, NextEndpointName, models.NextLabel(req.ProjectSlug), true, false, log)
		if err == nil {
			err = d.runTasks(ctx, req, name, res, NextEndpointName, res.URL, log)
		}
	case "", models.TargetLive:
		if req.RevisionID == "" && (req.Tasks != nil || d.Routes != nil && !req.FirstLive) {
			fmt.Fprintf(log, "# warming the release at the private next host before moving live traffic\n")
			var url string
			url, res.ColdResponse, err = d.serve(ctx, req, name, res, NextEndpointName, models.NextLabel(req.ProjectSlug), true, false, log)
			if err == nil {
				err = d.runTasks(ctx, req, name, res, NextEndpointName, url, log)
			}
			if err != nil {
				return nil, fmt.Errorf("%w; live traffic was not moved", err)
			}
		}
		if err := req.inService(ctx); err != nil {
			return nil, err
		}
		res.URL, res.FirstResponse, err = d.serve(ctx, req, name, res, d.endpoint(), req.ProjectSlug, false, req.FirstLive, log)
	default:
		return nil, fmt.Errorf("unknown deployment target %q", req.Target)
	}
	if err != nil {
		return nil, err
	}
	// ColdResponse is the first request the new revision served anywhere;
	// FirstResponse stays only when live traffic met an already warm revision.
	if res.ColdResponse == 0 && req.RevisionID == "" {
		res.ColdResponse, res.FirstResponse = res.FirstResponse, 0
	}
	d.pruneRevisions(ctx, name, log)
	return res, nil
}

// firstEndpoint is the endpoint a new function is created with: the first one
// the release is served at. Creating the live endpoint for a release that
// isn't live yet would let route syncing publish it.
func (d *Deployer) firstEndpoint(req Request) string {
	switch {
	case req.Target == models.TargetPreview && req.Endpoint != "":
		return req.Endpoint
	case req.Target == models.TargetNext, req.Target != models.TargetPreview && req.Tasks != nil:
		return NextEndpointName
	}
	return d.endpoint()
}

// runTasks runs the release's deploy tasks at endpoint, the next one or a
// preview's. If one fails, or the app is disabled by then, that endpoint gets
// back the release it had, which may be awaiting promote.
func (d *Deployer) runTasks(ctx context.Context, req Request, name string, res *Result, endpoint, url string, log io.Writer) error {
	failure := req.inService(ctx)
	if failure == nil && req.Tasks != nil {
		if failure = req.Tasks(ctx, endpoint, url); failure == nil {
			failure = req.inService(ctx)
		}
	}
	if failure == nil || len(res.replaced) == 0 {
		return failure
	}
	fmt.Fprintf(log, "# restoring the previous release at the %s endpoint\n", endpoint)
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, _, err := d.setWeights(restoreCtx, name, endpoint, res.replaced, log); err != nil {
		return fmt.Errorf("%w; restoring the previous release at %s also failed: %v", failure, endpoint, err)
	}
	return failure
}

// serve points endpoint at the revision, publishes label and times the first
// request. If that request shows the release failed to start, the
// endpoint's previous revision is restored unless noRestore is set.
func (d *Deployer) serve(ctx context.Context, req Request, name string, res *Result, endpoint, label string, private, noRestore bool, log io.Writer) (string, time.Duration, error) {
	weights := []types.RevisionWeight{{RevisionId: aws.String(res.RevisionID), Weight: aws.Int32(100)}}
	domain, previous, err := d.setWeights(ctx, name, endpoint, weights, log)
	if err != nil {
		return "", 0, err
	}
	// A new endpoint already routes to its first revision: nothing to restore.
	if sameWeights(previous, weights) || noRestore {
		previous = nil
	}
	res.replaced = previous
	url := "https://" + domain
	access := RouteAccess{ProjectID: req.ProjectID, Private: private}
	if d.Routes != nil {
		url, err = d.Routes.Publish(ctx, label, res.FunctionARN, name, endpoint, domain, access)
		if err != nil {
			return "", 0, fmt.Errorf("publish route %s: %w", label, err)
		}
	}
	fmt.Fprintf(log, "# %s endpoint now serves revision %s at %s\n", endpoint, res.RevisionID, url)

	cookie := ""
	if d.Routes != nil {
		// Live hosts need one too when the project uses app2it sign-in.
		if cookie, err = d.Routes.ProbeCookie(ctx, label, access); err != nil {
			return "", 0, fmt.Errorf("sign probe for %s: %w", label, err)
		}
	}
	elapsed, status, failure := d.probe(ctx, req, url, cookie, log)
	// 502 and 504 come from the platform, not the app: it failed to start
	// (e.g. no listen within the import limit) or to answer. Confirm, then
	// put the previous release back instead of leaving a broken one serving.
	for retry := 0; failure == nil && unhealthy(status) && retry < 2; retry++ {
		if err := sleep(ctx, 2*time.Second); err != nil {
			return "", 0, err
		}
		_, status, failure = d.probe(ctx, req, url, cookie, io.Discard)
	}
	if failure == nil && unhealthy(status) {
		hint := "listen on process.env.PORT while the entry file is imported, within about 9 seconds"
		if d.python(req) {
			hint = fmt.Sprintf("importing %s must succeed within about 9 seconds; the app's runtime logs show the error", req.Entry)
		}
		failure = fmt.Errorf("the new release answered HTTP %d: it did not start or respond in time (%s)", status, hint)
	}
	if failure != nil {
		if len(previous) == 0 {
			return "", 0, fmt.Errorf("%w; there is no earlier release to restore at %s", failure, endpoint)
		}
		fmt.Fprintf(log, "# rolling back: restoring the previous release at %s\n", endpoint)
		if _, _, err := d.setWeights(ctx, name, endpoint, previous, log); err != nil {
			return "", 0, fmt.Errorf("%w; restoring the previous release also failed: %v", failure, err)
		}
		return "", 0, fmt.Errorf("%w; the previous release is serving again", failure)
	}
	return url, elapsed, nil
}

// unhealthy reports whether a probe status means the release itself failed.
func unhealthy(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusGatewayTimeout
}

// minTimeoutSeconds is the limit a job's timeout can only raise: the
// installation's setting, or the service's default without one.
func minTimeoutSeconds(c Config) int32 {
	if c.TimeoutSeconds > 0 {
		return c.TimeoutSeconds
	}
	return 30
}

func (d *Deployer) python(req Request) bool {
	return strings.HasPrefix(d.runtime(req), "python")
}

func (d *Deployer) revisionConfig(req Request, roleARN string) *lambdaweb.CreateWebFunctionRevisionInput {
	env := make(map[string]string, len(req.Env)+6)
	for k, v := range req.Env {
		env[k] = v
	}
	// Set last: the app must listen where the runtime sends traffic, and the
	// runtime must import the detected entry file.
	env["PORT"] = AppPort
	if d.python(req) {
		env["AWS_LAMBDA_PYTHON_ENTRYPOINT"] = req.Entry
	} else {
		env["AWS_LAMBDA_NODEJS_ENTRYPOINT"] = req.Entry
		if _, ok := env["NODE_ENV"]; !ok {
			env["NODE_ENV"] = "production"
		}
	}
	// What the app2it sign-in SDK needs to verify App2it-Identity. Not
	// secret, and set on every function, so apps need no configuration.
	env["APP2IT_PROJECT_ID"] = req.ProjectID
	delete(env, "APP2IT_ISSUER")
	delete(env, "APP2IT_JWKS_URL")
	if d.Config.AppAuthIssuer != "" {
		env["APP2IT_ISSUER"] = d.Config.AppAuthIssuer
		env["APP2IT_JWKS_URL"] = d.Config.AppAuthIssuer + "/.well-known/app2it/jwks.json"
	}

	svc := &types.ServiceConfig{
		ExecutionRoleArn:     aws.String(roleARN),
		EnvironmentVariables: env,
	}
	if d.Config.NetworkConnectorARN != "" {
		svc.EgressNetworkConnectorArn = aws.String(d.Config.NetworkConnectorARN)
	}
	if limit := max(d.Config.TimeoutSeconds, req.TimeoutSeconds); limit > 0 {
		svc.TimeoutSeconds = aws.Int32(max(limit, minTimeoutSeconds(d.Config)))
	}
	if d.Config.MaxConcurrency > 0 {
		svc.MaxConcurrencyPerEnvironment = aws.Int32(d.Config.MaxConcurrency)
	}
	sha := req.CommitSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	in := &lambdaweb.CreateWebFunctionRevisionInput{
		FunctionName: aws.String(FunctionName(req.ProjectID)),
		BuildConfig: &types.BuildConfig{
			CodeConfig: &types.CodeConfig{S3Object: &types.S3Object{
				Bucket: aws.String(d.Config.Bucket), Key: aws.String(req.ArtifactKey), VersionId: aws.String(req.ArtifactVersion),
			}},
			RuntimeConfig: &types.RuntimeConfig{Runtime: aws.String(d.runtime(req))},
		},
		ServiceConfig: svc,
		Description:   aws.String(fmt.Sprintf("app2it %s (%s)", req.DeploymentID, sha)),
	}
	if d.Config.AppsKMSKeyARN != "" {
		in.KmsKeyArn = aws.String(d.Config.AppsKMSKeyARN)
	}
	return in
}

func (d *Deployer) waitForRevision(ctx context.Context, name, id string) (*lambdaweb.GetWebFunctionRevisionOutput, error) {
	for {
		rev, err := d.API.GetWebFunctionRevision(ctx, &lambdaweb.GetWebFunctionRevisionInput{
			FunctionName: aws.String(name), RevisionId: aws.String(id),
		})
		if err != nil {
			return nil, fmt.Errorf("get revision %s: %w", id, err)
		}
		switch rev.State {
		case types.RevisionStateActive:
			return rev, nil
		case types.RevisionStateFailed:
			return nil, fmt.Errorf("revision %s failed: %s", id, revisionErrors(rev))
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return nil, fmt.Errorf("waiting for revision %s: %w", id, err)
		}
	}
}

func revisionErrors(rev *lambdaweb.GetWebFunctionRevisionOutput) string {
	var parts []string
	if r := aws.ToString(rev.StateReason); r != "" {
		parts = append(parts, r)
	}
	for _, e := range rev.Errors {
		parts = append(parts, fmt.Sprintf("%s: %s (%s)", aws.ToString(e.Attribute), aws.ToString(e.ErrorMessage), aws.ToString(e.ErrorCode)))
	}
	if len(parts) == 0 {
		return "no reason given"
	}
	return strings.Join(parts, "; ")
}

// setWeights replaces the endpoint's revision weights, creating the endpoint
// if it is missing, and waits until the endpoint serves exactly them. It
// returns the domain and the replaced weights (nil for a new endpoint).
func (d *Deployer) setWeights(ctx context.Context, name, endpoint string, weights []types.RevisionWeight, log io.Writer) (string, []types.RevisionWeight, error) {
	var previous []types.RevisionWeight
	// A first revision can become Active while its endpoint is still Pending.
	// AWS rejects updates until the endpoint is Active and idle. Wait for that
	// independently rather than treating revision readiness as endpoint readiness.
	for {
		ep, err := d.API.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(endpoint),
		})
		if isNotFound(err) {
			break // the update below falls back to creating the missing endpoint
		}
		if err != nil {
			return "", nil, fmt.Errorf("get %s endpoint before switch: %w", endpoint, err)
		}
		if ep.State == types.EndpointStateFailed || ep.UpdateStatus == types.EndpointUpdateStatusFailed {
			return "", nil, fmt.Errorf("%s endpoint failed before switch: %s %s", endpoint, aws.ToString(ep.StateReason), aws.ToString(ep.UpdateStatusReason))
		}
		if ep.State == types.EndpointStateActive && ep.UpdateStatus != types.EndpointUpdateStatusInProgress {
			previous = ep.RevisionWeights
			break
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return "", nil, fmt.Errorf("waiting for %s endpoint before switch: %w", endpoint, err)
		}
	}
	_, err := d.API.UpdateWebFunctionEndpoint(ctx, &lambdaweb.UpdateWebFunctionEndpointInput{
		FunctionName: aws.String(name), EndpointName: aws.String(endpoint), RevisionWeights: weights,
	})
	if isNotFound(err) {
		fmt.Fprintf(log, "# %s endpoint missing; creating it\n", endpoint)
		_, err = d.API.CreateWebFunctionEndpoint(ctx, &lambdaweb.CreateWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(endpoint),
			AuthType: d.authType(), EndpointType: types.EndpointTypeHomeRegion,
			AutoDeploymentMode: types.AutoDeploymentModeDisabled, RevisionWeights: weights,
		})
	}
	if err != nil {
		return "", nil, fmt.Errorf("update %s endpoint weights: %w", endpoint, err)
	}

	for {
		ep, err := d.API.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(endpoint),
		})
		if err != nil {
			return "", nil, fmt.Errorf("get %s endpoint: %w", endpoint, err)
		}
		if ep.State == types.EndpointStateFailed || ep.UpdateStatus == types.EndpointUpdateStatusFailed {
			return "", nil, fmt.Errorf("%s endpoint update failed: %s %s", endpoint, aws.ToString(ep.StateReason), aws.ToString(ep.UpdateStatusReason))
		}
		if ep.State == types.EndpointStateActive && ep.UpdateStatus != types.EndpointUpdateStatusInProgress && sameWeights(ep.RevisionWeights, weights) {
			return aws.ToString(ep.DomainName), previous, nil
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return "", nil, fmt.Errorf("waiting for %s endpoint: %w", endpoint, err)
		}
	}
}

func sameWeights(got, want []types.RevisionWeight) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if aws.ToString(got[i].RevisionId) != aws.ToString(want[i].RevisionId) || aws.ToInt32(got[i].Weight) != aws.ToInt32(want[i].Weight) {
			return false
		}
	}
	return true
}

// probe times the first request after traffic switches.
// The new revision has no warm environments yet, so this approximates a
// cold start. It returns the time and HTTP status (0 when no response
// arrived; network problems are only logged, as they may be local). The error
// is set only when the edge answers that the app is disabled, and it is: that
// says nothing about the release.
func (d *Deployer) probe(ctx context.Context, release Request, url, cookie string, log io.Writer) (time.Duration, int, error) {
	client := d.Config.ProbeClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, nil
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	deadline := time.Now().Add(2 * time.Minute)
	missed := false
	var elapsed time.Duration
	var resp *http.Response
	for {
		start := time.Now()
		resp, err = client.Do(req)
		elapsed = time.Since(start)
		if err != nil {
			fmt.Fprintf(log, "# warning: first request to %s failed after %s: %v\n", url, elapsed.Round(time.Millisecond), err)
			return 0, 0, nil
		}
		resp.Body.Close()
		if d.Routes == nil || !staleRoute(resp) {
			break
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			if err := release.inService(ctx); err != nil {
				return 0, resp.StatusCode, err
			}
		}
		missed = true
		if time.Now().After(deadline) {
			fmt.Fprintln(log, "# warning: project route has not propagated to this edge yet")
			return 0, 0, nil
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return 0, 0, nil
		}
	}
	if resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("X-App2it-Route") == "maintenance" {
		fmt.Fprintf(log, "# the app is in maintenance: visitors see the holding page until `app2it maintenance off`, and this release wasn't tried at its live address\n")
		return 0, resp.StatusCode, nil
	}
	fmt.Fprintf(log, "# first request (cold start): HTTP %d in %s\n", resp.StatusCode, elapsed.Round(time.Millisecond))
	if missed && !d.routeSettled(ctx, client, req, deadline) {
		fmt.Fprintln(log, "# warning: the address is still reaching every CloudFront server; it may answer \"Application not found\" for another minute")
	}
	if resp.StatusCode >= 500 && !unhealthy(resp.StatusCode) {
		fmt.Fprintf(log, "# warning: the app answered %d; check that it listens on process.env.PORT and that %s starts it\n", resp.StatusCode, "the entry file")
	}
	return elapsed, resp.StatusCode, nil
}

// staleRoute reports whether the edge, not the app, answered that there is no
// app or that it is disabled. Soon after a route changes, both can be old.
func staleRoute(resp *http.Response) bool {
	route := resp.Header.Get("X-App2it-Route")
	return resp.StatusCode == http.StatusNotFound && route == "missing" ||
		resp.StatusCode == http.StatusServiceUnavailable && route == "disabled"
}

// settledAnswers is how many answers in a row show that a new route has
// arrived. CloudFront's servers learn it one by one, so for a while some
// requests find the app and others don't.
const settledAnswers = 10

// routeSettled repeats req until a new route answers every time, or until
// deadline. It opens a new connection each time, to reach other servers.
func (d *Deployer) routeSettled(ctx context.Context, client *http.Client, req *http.Request, deadline time.Time) bool {
	again := req.Clone(ctx)
	again.Close = true
	for found := 0; found < settledAnswers; {
		if time.Now().After(deadline) || sleep(ctx, d.poll()/2) != nil {
			return false
		}
		resp, err := client.Do(again)
		if err != nil {
			return false
		}
		resp.Body.Close()
		if staleRoute(resp) {
			found = 0
			continue
		}
		found++
	}
	return true
}

func isNotFound(err error) bool {
	var nf *types.ResourceNotFoundException
	return errors.As(err, &nf)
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Outcome converts a deploy result or error into what the store records.
func Outcome(res *Result, err error) models.DeployOutcome {
	if err != nil {
		return models.DeployOutcome{Status: models.StatusFailed, Error: err.Error()}
	}
	return models.DeployOutcome{Status: models.StatusReady, FunctionARN: res.RevisionARN, URL: res.URL, RevisionID: res.RevisionID,
		ColdResponseMS: res.ColdResponse.Milliseconds(), WarmResponseMS: res.FirstResponse.Milliseconds()}
}
