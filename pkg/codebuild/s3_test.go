package codebuild

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/buildvm"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}

// TestS3Transfer runs the real agent's download and upload against S3 (Floci).
func TestS3Transfer(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"), awsconfig.WithBaseEndpoint(endpoint),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}
	bucket := "app2it-build-transfer"
	admin := s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true })
	if _, err := admin.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal(err)
	}
	roles := iam.NewFromConfig(cfg)
	if _, err := roles.CreateRole(ctx, &iam.CreateRoleInput{RoleName: aws.String("transfer"),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"sts:AssumeRole"}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := roles.PutRolePolicy(ctx, &iam.PutRolePolicyInput{RoleName: aws.String("transfer"), PolicyName: aws.String("transfer"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"arn:aws:s3:::app2it-build-transfer/*"}]}`)}); err != nil {
		t.Fatal(err)
	}
	tr := &S3Transfer{STS: sts.NewFromConfig(cfg), RoleARN: "arn:aws:iam::000000000000:role/transfer", Bucket: bucket, Region: "us-east-1", Endpoint: endpoint}
	s, err := tr.Open(ctx, "build-1", "jobs/1/in", "jobs/1/out")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "jobs/2/in", strings.NewReader("x")); err == nil {
		t.Log("Floci doesn't enforce session policies; TestSessionPolicy checks the policy itself")
	}
	post, fields, err := s.SignPost(ctx, "jobs/1/out", 1<<20, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	job := `{"marker":"m","result_url":"` + post + `","result_fields":{`
	sep := ""
	for k, v := range fields {
		job += sep + `"` + k + `":"` + v + `"`
		sep = ","
	}
	if err := s.Put(ctx, "jobs/1/in", strings.NewReader(job+"}}\npayload")); err != nil {
		t.Fatal(err)
	}
	get, err := s.SignGet(ctx, "jobs/1/in", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	if err := buildvm.RunHosted(ctx, get, t.TempDir(), &logs, func(_ context.Context, in io.Reader, out, _ io.Writer) error {
		_, err := io.Copy(out, in)
		return err
	}); err != nil {
		t.Fatalf("%v\n%s", err, &logs)
	}
	body, err := s.Get(ctx, "jobs/1/out")
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	for _, k := range []string{"jobs/1/in", "jobs/1/out"} {
		if err := s.Delete(ctx, k); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, k); err == nil {
			t.Errorf("%s is still there", k)
		}
	}
}
