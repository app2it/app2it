// Package deployer releases built bundles to AWS Lambda Web Functions
// (DECISIONS.md D9): one Web Function per project with a "production"
// endpoint, a new revision per deployment, and traffic switched to it once
// the revision is active.
package deployer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"

	"github.com/appit-platform/appit/pkg/models"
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
}

// Defaults (DECISIONS.md D9).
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
	Bucket              string // versioned S3 bucket holding bundles
	ExecutionRoleARN    string
	NetworkConnectorARN string // optional VPC access (Phase 5)
	Runtime             string // default DefaultRuntime
	EndpointName        string // default DefaultEndpointName
	TimeoutSeconds      int32  // per request; 0 = service default (30)
	MaxConcurrency      int32  // per environment; 0 = service default (64)
	PollInterval        time.Duration
	// ProbeClient times the first request after a deploy (D14). Optional.
	ProbeClient *http.Client
}

type RoutePublisher interface {
	Publish(context.Context, string, string, string, string, string) (string, error)
}

type LogSubscriptions interface {
	Configure(context.Context, string) error
}

// Deployer releases bundles to Lambda Web Functions.
type Deployer struct {
	API    API
	Routes RoutePublisher
	Logs   LogSubscriptions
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
	Env             map[string]string // project environment variables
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
}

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
	return &Deployer{API: client, Config: cfg}, nil
}

// FunctionName is the Web Function for a project, stable across slug renames.
func FunctionName(projectID string) string {
	return "appit-" + strings.ReplaceAll(projectID, "_", "-")
}

// ProjectIDFromFunctionName inverts FunctionName for generated project IDs
// ("prj_<hex>", one underscore). Callers must confirm the result with
// FunctionName, since IDs with other shapes don't round-trip.
func ProjectIDFromFunctionName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "appit-")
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

func (d *Deployer) runtime() string { return firstNonEmpty(d.Config.Runtime, DefaultRuntime) }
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
	revision := d.revisionConfig(req)

	fmt.Fprintf(log, "\n# deploying to Lambda Web Function %s\n", name)
	res := &Result{}
	_, err := d.API.GetWebFunction(ctx, &lambdaweb.GetWebFunctionInput{FunctionName: aws.String(name)})
	switch {
	case isNotFound(err):
		fmt.Fprintf(log, "# creating web function and %s endpoint\n", d.endpoint())
		out, err := d.API.CreateWebFunction(ctx, &lambdaweb.CreateWebFunctionInput{
			FunctionName: aws.String(name),
			RevisionConfig: &types.RevisionConfig{
				BuildConfig: revision.BuildConfig, ServiceConfig: revision.ServiceConfig, Description: revision.Description,
			},
			EndpointConfig: &types.EndpointConfig{
				AuthType:           d.authType(),
				EndpointName:       aws.String(d.endpoint()),
				EndpointType:       types.EndpointTypeHomeRegion,
				AutoDeploymentMode: types.AutoDeploymentModeDisabled,
			},
			Tags: map[string]string{"appit:project": req.ProjectID},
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
		out, err := d.API.CreateWebFunctionRevision(ctx, revision)
		if err != nil {
			return nil, fmt.Errorf("create revision: %w", err)
		}
		res.FunctionARN = aws.ToString(out.FunctionArn)
		res.RevisionID = aws.ToString(out.RevisionId)
	}
	fmt.Fprintf(log, "# created revision %s; waiting for it to become active\n", res.RevisionID)

	rev, err := d.waitForRevision(ctx, name, res.RevisionID)
	if err != nil {
		return nil, err
	}
	res.RevisionARN = aws.ToString(rev.RevisionArn)

	domain, previous, err := d.switchTraffic(ctx, name, res.RevisionID, log)
	if err != nil {
		return nil, err
	}
	// A new endpoint already routes to its first revision: nothing to restore.
	if sameWeights(previous, []types.RevisionWeight{{RevisionId: aws.String(res.RevisionID), Weight: aws.Int32(100)}}) {
		previous = nil
	}
	res.URL = "https://" + domain
	if d.Routes != nil {
		res.URL, err = d.Routes.Publish(ctx, req.ProjectSlug, res.FunctionARN, name, d.endpoint(), domain)
		if err != nil {
			return nil, fmt.Errorf("publish project route: %w", err)
		}
	}
	fmt.Fprintf(log, "# %s endpoint now serves revision %s at %s\n", d.endpoint(), res.RevisionID, res.URL)

	elapsed, status := d.probe(ctx, res.URL, log)
	res.FirstResponse = elapsed
	// 502 and 504 come from the platform, not the app: it failed to start
	// (e.g. no listen within the import limit) or to answer. Confirm, then
	// put the previous release back instead of leaving a broken one live.
	for retry := 0; unhealthy(status) && retry < 2; retry++ {
		if err := sleep(ctx, 2*time.Second); err != nil {
			return nil, err
		}
		_, status = d.probe(ctx, res.URL, io.Discard)
	}
	if unhealthy(status) {
		failure := fmt.Errorf("the new release answered HTTP %d: it did not start or respond in time (listen on process.env.PORT while the entry file is imported, within about 9 seconds)", status)
		if len(previous) == 0 {
			return nil, fmt.Errorf("%w; there is no earlier release to restore", failure)
		}
		fmt.Fprintf(log, "# rolling back: restoring the previous release\n")
		if _, _, err := d.setWeights(ctx, name, previous, log); err != nil {
			return nil, fmt.Errorf("%w; restoring the previous release also failed: %v", failure, err)
		}
		return nil, fmt.Errorf("%w; the previous release is serving again", failure)
	}
	return res, nil
}

// unhealthy reports whether a probe status means the release itself failed.
func unhealthy(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusGatewayTimeout
}

func (d *Deployer) revisionConfig(req Request) *lambdaweb.CreateWebFunctionRevisionInput {
	env := make(map[string]string, len(req.Env)+3)
	for k, v := range req.Env {
		env[k] = v
	}
	if _, ok := env["NODE_ENV"]; !ok {
		env["NODE_ENV"] = "production"
	}
	// Set last: the app must listen where the runtime sends traffic, and the
	// runtime must import the detected entry file.
	env["PORT"] = AppPort
	env["AWS_LAMBDA_NODEJS_ENTRYPOINT"] = req.Entry

	svc := &types.ServiceConfig{
		ExecutionRoleArn:     aws.String(d.Config.ExecutionRoleARN),
		EnvironmentVariables: env,
	}
	if d.Config.NetworkConnectorARN != "" {
		svc.EgressNetworkConnectorArn = aws.String(d.Config.NetworkConnectorARN)
	}
	if d.Config.TimeoutSeconds > 0 {
		svc.TimeoutSeconds = aws.Int32(d.Config.TimeoutSeconds)
	}
	if d.Config.MaxConcurrency > 0 {
		svc.MaxConcurrencyPerEnvironment = aws.Int32(d.Config.MaxConcurrency)
	}
	sha := req.CommitSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return &lambdaweb.CreateWebFunctionRevisionInput{
		FunctionName: aws.String(FunctionName(req.ProjectID)),
		BuildConfig: &types.BuildConfig{
			CodeConfig: &types.CodeConfig{S3Object: &types.S3Object{
				Bucket: aws.String(d.Config.Bucket), Key: aws.String(req.ArtifactKey), VersionId: aws.String(req.ArtifactVersion),
			}},
			RuntimeConfig: &types.RuntimeConfig{Runtime: aws.String(d.runtime())},
		},
		ServiceConfig: svc,
		Description:   aws.String(fmt.Sprintf("appit %s (%s)", req.DeploymentID, sha)),
	}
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

// switchTraffic points the endpoint at revisionID alone, creating the
// endpoint if it is missing, and returns its domain once the update lands
// and the weights it replaced (nil for a new endpoint).
func (d *Deployer) switchTraffic(ctx context.Context, name, revisionID string, log io.Writer) (string, []types.RevisionWeight, error) {
	return d.setWeights(ctx, name, []types.RevisionWeight{{RevisionId: aws.String(revisionID), Weight: aws.Int32(100)}}, log)
}

// setWeights replaces the endpoint's revision weights and waits until the
// endpoint serves exactly them. It returns the domain and the replaced weights.
func (d *Deployer) setWeights(ctx context.Context, name string, weights []types.RevisionWeight, log io.Writer) (string, []types.RevisionWeight, error) {
	var previous []types.RevisionWeight
	// A first revision can become Active while its endpoint is still Pending.
	// AWS rejects updates until the endpoint is Active and idle. Wait for that
	// independently rather than treating revision readiness as endpoint readiness.
	for {
		ep, err := d.API.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(d.endpoint()),
		})
		if isNotFound(err) {
			break // the update below falls back to creating the missing endpoint
		}
		if err != nil {
			return "", nil, fmt.Errorf("get %s endpoint before switch: %w", d.endpoint(), err)
		}
		if ep.State == types.EndpointStateFailed || ep.UpdateStatus == types.EndpointUpdateStatusFailed {
			return "", nil, fmt.Errorf("%s endpoint failed before switch: %s %s", d.endpoint(), aws.ToString(ep.StateReason), aws.ToString(ep.UpdateStatusReason))
		}
		if ep.State == types.EndpointStateActive && ep.UpdateStatus != types.EndpointUpdateStatusInProgress {
			previous = ep.RevisionWeights
			break
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return "", nil, fmt.Errorf("waiting for %s endpoint before switch: %w", d.endpoint(), err)
		}
	}
	_, err := d.API.UpdateWebFunctionEndpoint(ctx, &lambdaweb.UpdateWebFunctionEndpointInput{
		FunctionName: aws.String(name), EndpointName: aws.String(d.endpoint()), RevisionWeights: weights,
	})
	if isNotFound(err) {
		fmt.Fprintf(log, "# %s endpoint missing; creating it\n", d.endpoint())
		_, err = d.API.CreateWebFunctionEndpoint(ctx, &lambdaweb.CreateWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(d.endpoint()),
			AuthType: d.authType(), EndpointType: types.EndpointTypeHomeRegion,
			AutoDeploymentMode: types.AutoDeploymentModeDisabled, RevisionWeights: weights,
		})
	}
	if err != nil {
		return "", nil, fmt.Errorf("update %s endpoint weights: %w", d.endpoint(), err)
	}

	for {
		ep, err := d.API.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{
			FunctionName: aws.String(name), EndpointName: aws.String(d.endpoint()),
		})
		if err != nil {
			return "", nil, fmt.Errorf("get %s endpoint: %w", d.endpoint(), err)
		}
		if ep.State == types.EndpointStateFailed || ep.UpdateStatus == types.EndpointUpdateStatusFailed {
			return "", nil, fmt.Errorf("%s endpoint update failed: %s %s", d.endpoint(), aws.ToString(ep.StateReason), aws.ToString(ep.UpdateStatusReason))
		}
		if ep.State == types.EndpointStateActive && ep.UpdateStatus != types.EndpointUpdateStatusInProgress && sameWeights(ep.RevisionWeights, weights) {
			return aws.ToString(ep.DomainName), previous, nil
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return "", nil, fmt.Errorf("waiting for %s endpoint: %w", d.endpoint(), err)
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

// probe times the first request after traffic switches (DECISIONS.md D14).
// The new revision has no warm environments yet, so this approximates a
// cold start. It returns the time and HTTP status (0 when no response
// arrived; network problems are only logged, as they may be local).
func (d *Deployer) probe(ctx context.Context, url string, log io.Writer) (time.Duration, int) {
	client := d.Config.ProbeClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0
	}
	deadline := time.Now().Add(60 * time.Second)
	var elapsed time.Duration
	var resp *http.Response
	for {
		start := time.Now()
		resp, err = client.Do(req)
		elapsed = time.Since(start)
		if err != nil {
			fmt.Fprintf(log, "# warning: first request to %s failed after %s: %v\n", url, elapsed.Round(time.Millisecond), err)
			return 0, 0
		}
		resp.Body.Close()
		if d.Routes == nil || resp.StatusCode != http.StatusNotFound || resp.Header.Get("X-Appit-Route") != "missing" {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(log, "# warning: project route has not propagated to this edge yet")
			return 0, 0
		}
		if err := sleep(ctx, d.poll()); err != nil {
			return 0, 0
		}
	}
	fmt.Fprintf(log, "# first request (cold start): HTTP %d in %s\n", resp.StatusCode, elapsed.Round(time.Millisecond))
	if resp.StatusCode >= 500 && !unhealthy(resp.StatusCode) {
		fmt.Fprintf(log, "# warning: the app answered %d; check that it listens on process.env.PORT and that %s starts it\n", resp.StatusCode, "the entry file")
	}
	return elapsed, resp.StatusCode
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
	return models.DeployOutcome{Status: models.StatusReady, FunctionARN: res.RevisionARN, URL: res.URL}
}
