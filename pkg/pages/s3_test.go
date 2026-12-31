package pages

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/builder"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}

func TestS3OnFloci(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	client, err := builder.NewS3Client(ctx, "us-east-1", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	b := &S3{Client: client, Bucket: "app2it-pages-" + hex.EncodeToString(suffix)}
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &b.Bucket}); err != nil {
		t.Fatal(err)
	}
	if v, err := b.LiveVersion(ctx, "prj_1"); err != nil || v != "" {
		t.Fatalf("live version of a page never published = %q, %v", v, err)
	}
	for _, version := range []string{"one", "two"} {
		for _, project := range []string{"prj_1", "prj_10"} {
			key := VersionKey(project, "dep_"+version)
			if err := b.PutVersion(ctx, key, strings.NewReader(version)); err != nil {
				t.Fatal(err)
			}
			if err := b.SetLive(ctx, project, key); err != nil {
				t.Fatal(err)
			}
		}
	}
	if v, err := b.LiveVersion(ctx, "prj_1"); err != nil || v != "prj_1/versions/dep_two.html" {
		t.Fatalf("live version = %q, %v", v, err)
	}
	out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.Bucket, Key: aws.String("prj_1/live.html")})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(out.Body)
	out.Body.Close()
	if string(body) != "two" || aws.ToString(out.ContentType) != contentType || aws.ToString(out.CacheControl) != cacheControl {
		t.Fatalf("live page = %q, %q, %q", body, aws.ToString(out.ContentType), aws.ToString(out.CacheControl))
	}
	if err := b.DeleteProject(ctx, "prj_1"); err != nil {
		t.Fatal(err)
	}
	left, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &b.Bucket})
	if err != nil || len(left.Contents) != 3 {
		t.Fatalf("%d files left (%v), want the 3 of prj_10", len(left.Contents), err)
	}
}
