package deployer_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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

	// A minimal app in the shape the builder produces.
	src := t.TempDir()
	app := "require('http').createServer((req, res) => res.end('hello from appit')).listen(process.env.PORT)\n"
	if err := os.WriteFile(filepath.Join(src, "server.js"), []byte(app), 0o644); err != nil {
		t.Fatal(err)
	}
	var bundle bytes.Buffer
	if err := builder.WriteZip(src, &bundle); err != nil {
		t.Fatal(err)
	}

	s3c, err := builder.NewS3Client(ctx, region, "")
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	projectID := "prj_test" + hex.EncodeToString(suffix)
	key := projectID + "/dep_1.zip"
	version, err := builder.NewS3Artifacts(s3c, bucket).Put(ctx, key, &bundle)
	if err != nil {
		t.Fatal(err)
	}

	d, err := deployer.New(ctx, region, os.Getenv("LAMBDAWEB_ENDPOINT_URL"), deployer.Config{Bucket: bucket, ExecutionRoleARN: role})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(region))
		if err != nil {
			return
		}
		name := deployer.FunctionName(projectID)
		if _, err := lambdaweb.NewFromConfig(cfg).DeleteWebFunction(context.Background(), &lambdaweb.DeleteWebFunctionInput{FunctionName: aws.String(name)}); err != nil {
			t.Logf("cleanup: delete %s: %v", name, err)
		}
	})

	var log bytes.Buffer
	res, err := d.Deploy(ctx, deployer.Request{ProjectID: projectID, DeploymentID: "dep_1", CommitSHA: strings.Repeat("0", 40),
		ArtifactKey: key, ArtifactVersion: version, Entry: "server.js"}, &log)
	t.Log(log.String())
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	t.Logf("cold start (first request after switching traffic): %s", res.FirstResponse)

	start := time.Now()
	resp, err := http.Get(res.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	t.Logf("warm request: HTTP %d in %s", resp.StatusCode, time.Since(start))
	if resp.StatusCode != http.StatusOK || string(body) != "hello from appit" {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
}
