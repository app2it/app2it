package builder

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/appit-platform/appit/internal/testutil"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}

func TestLocalArtifacts(t *testing.T) {
	store := &LocalArtifacts{Dir: t.TempDir()}
	if version, err := store.Put(context.Background(), "prj_1/dep_1.zip", bytes.NewReader([]byte("zip bytes"))); err != nil || version != "" {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(store.Dir, "prj_1", "dep_1.zip")); err != nil || string(b) != "zip bytes" {
		t.Fatalf("got %q, %v", b, err)
	}
	for _, bad := range []string{"", "../escape.zip", "/abs.zip"} {
		if _, err := store.Put(context.Background(), bad, bytes.NewReader(nil)); err == nil {
			t.Errorf("Put(%q) should fail", bad)
		}
	}
}

// newFlociS3 returns an S3 client for Floci with a fresh bucket, or skips.
func newFlociS3(t *testing.T) (*s3.Client, string) {
	t.Helper()
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("floci: %v", err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	ctx := context.Background()
	client, err := NewS3Client(ctx, "us-east-1", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	bucket := "appit-test-" + randomSuffix()
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	// Web Functions load code by object version, so artifact buckets are versioned.
	if _, err := client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket:                  aws.String(bucket),
		VersioningConfiguration: &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled},
	}); err != nil {
		t.Fatalf("enable versioning: %v", err)
	}
	return client, bucket
}

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return string([]byte{'a' + b[0]%26, 'a' + b[1]%26, 'a' + b[2]%26, 'a' + b[3]%26})
}

func TestS3ArtifactsOnFloci(t *testing.T) {
	client, bucket := newFlociS3(t)
	store := NewS3Artifacts(client, bucket)
	ctx := context.Background()

	// A streamed body of unknown length larger than one part exercises multipart upload.
	big := make([]byte, 20<<20)
	_, _ = rand.Read(big)
	for key, body := range map[string][]byte{"prj_1/small.zip": []byte("small"), "prj_1/big.zip": big} {
		pr, pw := io.Pipe()
		go func() {
			_, err := pw.Write(body)
			pw.CloseWithError(err)
		}()
		version, err := store.Put(ctx, key, pr)
		if err != nil {
			t.Fatalf("put %s: %v", key, err)
		}
		if version == "" {
			t.Fatalf("put %s to a versioned bucket returned no version", key)
		}
		out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: aws.String(version)})
		if err != nil {
			t.Fatalf("get %s: %v", key, err)
		}
		got, _ := io.ReadAll(out.Body)
		out.Body.Close()
		if !bytes.Equal(got, body) {
			t.Fatalf("%s: got %d bytes, want %d", key, len(got), len(body))
		}
	}
}
