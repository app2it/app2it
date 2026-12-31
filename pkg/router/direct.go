package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
)

// emptyBodySHA256 is the payload hash of a request without a body.
const emptyBodySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// DirectRequest readdresses a bodyless request for one of the project's hosts
// to one of its endpoints ("" is the live one) and signs it as the control
// plane. The request skips the edge, so it has no sign-in and may run as long
// as the release allows. Publish grants the permission. Lambda removes the signature before the app
// sees the request (docs/design/long-jobs.md).
func (r *Router) DirectRequest(ctx context.Context, projectID, endpoint string, req *http.Request) error {
	if endpoint == "" {
		endpoint = deployer.DefaultEndpointName
	}
	if req.Body != nil {
		return errors.New("a direct request can't have a body")
	}
	ep, err := r.Functions.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{
		FunctionName: aws.String(deployer.FunctionName(projectID)), EndpointName: aws.String(endpoint)})
	if err != nil {
		return fmt.Errorf("read the %s endpoint: %w", endpoint, err)
	}
	domain := aws.ToString(ep.DomainName)
	if !originPattern.MatchString(domain) {
		return fmt.Errorf("the %s endpoint has an unexpected address", endpoint)
	}
	creds, err := r.Credentials.Retrieve(ctx)
	if err != nil {
		return fmt.Errorf("sign the request: %w", err)
	}
	req.Header.Set("X-Forwarded-Host", req.URL.Host)
	req.Header.Set("X-Amz-Content-Sha256", emptyBodySHA256)
	req.URL.Scheme, req.URL.Host, req.Host = "https", domain, domain
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, emptyBodySHA256, "lambda", r.Region, time.Now()); err != nil {
		return fmt.Errorf("sign the request: %w", err)
	}
	return nil
}

// principal is the IAM ARN that a policy names for a caller: an assumed
// role's session ARN becomes the role's. The control plane's role has no path.
func principal(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 || parts[2] != "sts" {
		return arn
	}
	role, ok := strings.CutPrefix(parts[5], "assumed-role/")
	if !ok {
		return arn
	}
	role, _, _ = strings.Cut(role, "/")
	return "arn:" + parts[1] + ":iam::" + parts[4] + ":role/" + role
}
