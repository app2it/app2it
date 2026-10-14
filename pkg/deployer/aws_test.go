package deployer_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/deployer"
)

// TestRealLambdaWebFunctions deploys a tiny app to real AWS and measures its
// cold start (DECISIONS.md D14). It costs money and needs credentials, so it
// runs only when opted in:
//
//	APPIT_TEST_LAMBDAWEB=1
//	APPIT_TEST_LAMBDAWEB_BUCKET=<versioned bucket that lambda.amazonaws.com can read>
//	APPIT_TEST_LAMBDAWEB_ROLE_ARN=<execution role>
//	AWS_REGION=<a launch region>, plus the usual AWS credentials
func TestRealLambdaWebFunctions(t *testing.T) {
	if os.Getenv("APPIT_TEST_LAMBDAWEB") != "1" {
		t.Skip("set APPIT_TEST_LAMBDAWEB=1 (and bucket/role/region) to deploy to real AWS")
	}
	bucket, role, region := os.Getenv("APPIT_TEST_LAMBDAWEB_BUCKET"), os.Getenv("APPIT_TEST_LAMBDAWEB_ROLE_ARN"), os.Getenv("AWS_REGION")
	if bucket == "" || role == "" || region == "" {
		t.Fatal("APPIT_TEST_LAMBDAWEB_BUCKET, APPIT_TEST_LAMBDAWEB_ROLE_ARN, and AWS_REGION are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// A nested entry file verifies the documented bundle-relative entrypoint.
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}

	s3c, err := builder.NewS3Client(ctx, region, "")
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	projectID := "prj_test" + hex.EncodeToString(suffix)
	d, err := deployer.New(ctx, region, os.Getenv("LAMBDAWEB_ENDPOINT_URL"), deployer.Config{Bucket: bucket, ExecutionRoleARN: role})
	if err != nil {
		t.Fatal(err)
	}
	d.API = &trafficObserver{API: d.API, t: t}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cfg, err := awsconfig.LoadDefaultConfig(cleanCtx, awsconfig.WithRegion(region))
		if err != nil {
			t.Errorf("cleanup config: %v", err)
			return
		}
		name := deployer.FunctionName(projectID)
		client := lambdaweb.NewFromConfig(cfg)
		var missing *types.ResourceNotFoundException
		if _, err := client.DeleteWebFunction(cleanCtx, &lambdaweb.DeleteWebFunctionInput{FunctionName: aws.String(name)}); err != nil && !errors.As(err, &missing) {
			t.Errorf("cleanup: delete %s: %v", name, err)
			return
		}
		for {
			_, err := client.GetWebFunction(cleanCtx, &lambdaweb.GetWebFunctionInput{FunctionName: aws.String(name)})
			if errors.As(err, &missing) {
				break
			}
			if err != nil || cleanCtx.Err() != nil {
				t.Errorf("cleanup: wait for deletion: %v", err)
				return
			}
			time.Sleep(time.Second)
		}
	})

	var firstRevision, endpointURL string
	for i := 1; i <= 2; i++ {
		deploymentID := fmt.Sprintf("dep_%d", i)
		want := fmt.Sprintf("hello from appit %d", i)
		app := fmt.Sprintf("require('http').createServer((req, res) => res.end(%q)).listen(process.env.PORT)\n", want)
		if err := os.WriteFile(filepath.Join(src, "dist", "server.js"), []byte(app), 0o644); err != nil {
			t.Fatal(err)
		}
		var bundle bytes.Buffer
		if err := builder.WriteZip(src, &bundle); err != nil {
			t.Fatal(err)
		}
		key := projectID + "/" + deploymentID + ".zip"
		version, err := builder.NewS3Artifacts(s3c, bucket).Put(ctx, key, &bundle)
		if err != nil {
			t.Fatal(err)
		}
		if version == "" {
			t.Fatal("S3 upload returned no object version")
		}
		t.Cleanup(func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := s3c.DeleteObject(cleanCtx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: aws.String(version)}); err != nil {
				t.Errorf("cleanup bundle: %v", err)
			}
		})
		var log bytes.Buffer
		res, err := d.Deploy(ctx, deployer.Request{ProjectID: projectID, DeploymentID: deploymentID, CommitSHA: strings.Repeat("0", 40),
			ArtifactKey: key, ArtifactVersion: version, Entry: "dist/server.js"}, &log)
		t.Log(log.String())
		if err != nil {
			t.Fatalf("deploy %d: %v", i, err)
		}
		t.Logf("deploy %d cold start (first request after switching traffic): %s", i, res.FirstResponse)
		if i == 1 {
			firstRevision, endpointURL = res.RevisionID, res.URL
		} else if res.RevisionID == firstRevision || res.URL != endpointURL {
			t.Fatalf("later deploy must create a new revision at the same endpoint: %+v", res)
		}
		client := &http.Client{Timeout: 30 * time.Second}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, res.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		resp, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Logf("deploy %d warm request: HTTP %d in %s", i, resp.StatusCode, time.Since(start))
		if readErr != nil || resp.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("got %d %q, read error %v", resp.StatusCode, body, readErr)
		}
	}
}

// Record the service's initial weights before appit explicitly moves traffic.
// This resolves the launch-week question about Disabled auto-deployment.
type trafficObserver struct {
	deployer.API
	t *testing.T
}

func (o *trafficObserver) UpdateWebFunctionEndpoint(ctx context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, opts ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error) {
	ep, err := o.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: in.FunctionName, EndpointName: in.EndpointName})
	if err != nil {
		return nil, err
	}
	weights := make(map[string]int32, len(ep.RevisionWeights))
	for _, weight := range ep.RevisionWeights {
		weights[aws.ToString(weight.RevisionId)] = aws.ToInt32(weight.Weight)
	}
	o.t.Logf("endpoint before explicit switch: auto-deployment=%s, weights=%v", ep.AutoDeploymentMode, weights)
	return o.API.UpdateWebFunctionEndpoint(ctx, in, opts...)
}
