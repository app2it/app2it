// Package router publishes project routes through one wildcard CloudFront
// distribution and protects WebFunction origins with IAM and OAC.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	kvstypes "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

type Keys interface {
	GetKey(context.Context, *cloudfrontkeyvaluestore.GetKeyInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.GetKeyOutput, error)
	ListKeys(context.Context, *cloudfrontkeyvaluestore.ListKeysInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.ListKeysOutput, error)
	DescribeKeyValueStore(context.Context, *cloudfrontkeyvaluestore.DescribeKeyValueStoreInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.DescribeKeyValueStoreOutput, error)
	PutKey(context.Context, *cloudfrontkeyvaluestore.PutKeyInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.PutKeyOutput, error)
	DeleteKey(context.Context, *cloudfrontkeyvaluestore.DeleteKeyInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.DeleteKeyOutput, error)
}
type Functions interface {
	PutResourcePolicy(context.Context, *lambdaweb.PutResourcePolicyInput, ...func(*lambdaweb.Options)) (*lambdaweb.PutResourcePolicyOutput, error)
	GetWebFunctionEndpoint(context.Context, *lambdaweb.GetWebFunctionEndpointInput, ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionEndpointOutput, error)
	UpdateWebFunctionEndpoint(context.Context, *lambdaweb.UpdateWebFunctionEndpointInput, ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error)
}

type Router struct {
	Keys            Keys
	Functions       Functions
	KVSARN          string
	DistributionARN string
	Domain          string
	PollInterval    time.Duration
	// Protections enables "a:" routes for projects using app2it sign-in
	//. Nil: no host is protected.
	Protections Protections
	// Caller is the control plane's own IAM principal, which may call live
	// endpoints directly, with Credentials, for scheduled jobs (DirectRequest).
	Caller      string
	Credentials aws.CredentialsProvider
	Region      string
	keys        keyCache
	sealKeys    sealKeyCache

	// pending holds the IDs of projects whose last ApplyProtection failed;
	// Run retries them every tick.
	pendingMu sync.Mutex
	pending   map[string]bool
}

// Backfill protects and publishes existing endpoints before workers start.
// Projects without an endpoint acquire their route on their first deployment.
// A project whose protection update fails is logged and left pending for
// Run to retry, so one project's routes cannot stop the others.
func (r *Router) Backfill(ctx context.Context, st store.Store) error {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return fmt.Errorf("list projects for routing: %w", err)
	}
	desired := make(map[string]string, len(projects))
	for _, project := range projects {
		// Next and preview hosts may exist without a live endpoint.
		if err := r.ApplyProtection(ctx, project); err != nil {
			log.Printf("[router] apply protection to %s: %v", project.Slug, err)
		}
		name := deployer.FunctionName(project.ID)
		ep, err := r.Functions.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: aws.String(name), EndpointName: aws.String(deployer.DefaultEndpointName)})
		var missing *types.ResourceNotFoundException
		if errors.As(err, &missing) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read endpoint for %s: %w", project.Slug, err)
		}
		url, err := r.Publish(ctx, project.Slug, aws.ToString(ep.FunctionArn), name, deployer.DefaultEndpointName, aws.ToString(ep.DomainName), deployer.RouteAccess{ProjectID: project.ID})
		if err != nil {
			return fmt.Errorf("backfill %s: %w", project.Slug, err)
		}
		desired[project.Slug] = aws.ToString(ep.DomainName)
		if err := st.ReconcileDeploymentURLs(ctx, project.ID, url); err != nil {
			return fmt.Errorf("reconcile %s URLs: %w", project.Slug, err)
		}
	}
	return r.prune(ctx, st, desired)
}

func New(ctx context.Context, region, kvsARN, distributionARN, domain string) (*Router, error) {
	if kvsARN == "" || distributionARN == "" || domain == "" {
		return nil, errors.New("routing requires store, distribution and platform domain")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	id, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("identify the control plane's role: %w", err)
	}
	return &Router{Keys: cloudfrontkeyvaluestore.NewFromConfig(cfg), Functions: lambdaweb.NewFromConfig(cfg), KVSARN: kvsARN, DistributionARN: distributionARN, Domain: strings.TrimSuffix(domain, "."),
		Caller: principal(aws.ToString(id.Arn)), Credentials: cfg.Credentials, Region: region}, nil
}

var originPattern = regexp.MustCompile(`^[a-z0-9.-]+\.lambda-web\.[a-z0-9-]+\.on\.aws$`)

// Publish protects the endpoint before making the host label reachable. A
// private route needs a signed token at the edge, and a project using
// app2it sign-in needs a sealed cookie. Route mutation is atomic and
// uses ETag retries, allowing concurrent projects.
func (r *Router) Publish(ctx context.Context, slug, functionARN, functionName, endpoint, domain string, access deployer.RouteAccess) (string, error) {
	if !models.ValidSlug(slug) || !originPattern.MatchString(domain) {
		return "", errors.New("invalid project slug or WebFunction origin")
	}
	statements := []any{map[string]any{
		"Sid": "App2itCloudFront", "Effect": "Allow", "Principal": map[string]string{"Service": "cloudfront.amazonaws.com"},
		// Every endpoint of the function: production, next and previews.
		"Action": "lambda:InvokeWebFunctionEndpoint", "Resource": functionARN + "/endpoint/*",
		"Condition": map[string]any{"StringEquals": map[string]string{"aws:SourceArn": r.DistributionARN}},
	}}
	if r.Caller != "" {
		statements = append(statements, map[string]any{
			"Sid": "App2itJobs", "Effect": "Allow", "Principal": map[string]string{"AWS": r.Caller},
			"Action": "lambda:InvokeWebFunctionEndpoint", "Resource": functionARN + "/endpoint/" + deployer.DefaultEndpointName,
		})
	}
	policy, err := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": statements})
	if err != nil {
		return "", err
	}
	if _, err := r.Functions.PutResourcePolicy(ctx, &lambdaweb.PutResourcePolicyInput{ResourceArn: aws.String(functionARN), Policy: aws.String(string(policy))}); err != nil {
		return "", fmt.Errorf("protect origin policy: %w", err)
	}
	for {
		ep, err := r.Functions.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: aws.String(functionName), EndpointName: aws.String(endpoint)})
		if err != nil {
			return "", err
		}
		if ep.State == types.EndpointStateFailed || ep.UpdateStatus == types.EndpointUpdateStatusFailed {
			return "", errors.New("protected endpoint update failed")
		}
		if ep.State == types.EndpointStateActive && ep.UpdateStatus != types.EndpointUpdateStatusInProgress {
			if ep.AuthType == types.AuthTypeIamAuth {
				break
			}
			if _, err := r.Functions.UpdateWebFunctionEndpoint(ctx, &lambdaweb.UpdateWebFunctionEndpointInput{FunctionName: aws.String(functionName), EndpointName: aws.String(endpoint), AuthType: types.AuthTypeIamAuth}); err != nil {
				return "", fmt.Errorf("protect origin auth: %w", err)
			}
		}

		delay := r.PollInterval
		if delay <= 0 {
			delay = time.Second
		}
		if err := wait(ctx, delay); err != nil {
			return "", err
		}
	}
	// The setting can change after the value is chosen but before it is
	// written; ApplyProtection then finds no host to rewrite. Recheck the
	// setting after writing and rewrite until the two agree.
	for attempt := 1; ; attempt++ {
		var written bool
		if err := r.mutate(ctx, func(tag *string) error {
			value, protected, err := r.routeValue(ctx, access, domain)
			if err != nil {
				return err
			}
			written = protected
			_, err = r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(slug), Value: aws.String(value)})
			return err
		}); err != nil {
			return "", fmt.Errorf("publish route: %w", err)
		}
		now, err := r.protected(ctx, access.ProjectID)
		if err != nil {
			return "", fmt.Errorf("publish route: %w", err)
		}
		if now == written {
			return "https://" + slug + "." + r.Domain, nil
		}
		if attempt == 3 {
			return "", errors.New("publish route: the protection setting kept changing")
		}
	}
}

// Remove forgets a route; absent keys are already removed.
func (r *Router) Remove(ctx context.Context, slug string) error {
	if !models.ValidSlug(slug) {
		return errors.New("invalid slug")
	}
	return r.mutate(ctx, func(tag *string) error {
		_, err := r.Keys.DeleteKey(ctx, &cloudfrontkeyvaluestore.DeleteKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(slug)})
		var missing *kvstypes.ResourceNotFoundException
		if errors.As(err, &missing) {
			return nil
		}
		return err
	})
}
func (r *Router) mutate(ctx context.Context, mutation func(*string) error) error {
	for attempt := 0; attempt < 5; attempt++ {
		state, err := r.Keys.DescribeKeyValueStore(ctx, &cloudfrontkeyvaluestore.DescribeKeyValueStoreInput{KvsARN: aws.String(r.KVSARN)})
		if err != nil {
			return err
		}
		err = mutation(state.ETag)
		if err == nil {
			return nil
		}
		var conflict *kvstypes.ConflictException
		if !errors.As(err, &conflict) {
			return err
		}
		if err := wait(ctx, time.Duration(attempt+1)*20*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("route store remained busy after five attempts")
}
func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
