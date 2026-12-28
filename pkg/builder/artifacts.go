package builder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ArtifactStore keeps built deployment bundles.
type ArtifactStore interface {
	// Put stores the stream under key, replacing any existing object, and
	// returns the stored object's version ("" for unversioned stores).
	Put(ctx context.Context, key string, r io.Reader) (version string, err error)
}

// LocalArtifacts stores bundles as files under Dir, for local development
// without S3. Keys map to paths relative to Dir.
type LocalArtifacts struct {
	Dir string
}

// DeleteProject removes a deleted project's bundles.
func (l *LocalArtifacts) DeleteProject(_ context.Context, projectID string) error {
	if !strings.HasPrefix(projectID, "prj_") || strings.ContainsAny(projectID, "/.") {
		return fmt.Errorf("invalid project ID %q", projectID)
	}
	return os.RemoveAll(filepath.Join(l.Dir, projectID))
}

// Put writes the stream to Dir/key atomically. Local files are unversioned.
func (l *LocalArtifacts) Put(_ context.Context, key string, r io.Reader) (string, error) {
	if key == "" || strings.Contains(key, "..") || filepath.IsAbs(key) {
		return "", fmt.Errorf("invalid artifact key %q", key)
	}
	dst := filepath.Join(l.Dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("create artifact dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".upload-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", fmt.Errorf("write artifact: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return "", os.Rename(tmp.Name(), dst)
}

// S3Artifacts stores bundles in an S3 bucket, streaming multipart uploads so
// bundles are never fully buffered in memory.
type S3Artifacts struct {
	Bucket   string
	client   *s3.Client
	uploader *transfermanager.Client
}

// NewS3Artifacts returns an S3-backed store for bucket.
func NewS3Artifacts(client *s3.Client, bucket string) *S3Artifacts {
	return &S3Artifacts{Bucket: bucket, client: client, uploader: transfermanager.New(client)}
}

// DeleteProject removes a deleted project's bundles (<projectID>/...). In a
// versioned bucket this adds delete markers; the lifecycle rule expires the
// old versions later, so a mistaken deletion stays recoverable.
func (a *S3Artifacts) DeleteProject(ctx context.Context, projectID string) error {
	if !strings.HasPrefix(projectID, "prj_") || strings.ContainsAny(projectID, "/.") {
		return fmt.Errorf("invalid project ID %q", projectID)
	}
	pages := s3.NewListObjectsV2Paginator(a.client, &s3.ListObjectsV2Input{Bucket: aws.String(a.Bucket), Prefix: aws.String(projectID + "/")})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list bundles of %s: %w", projectID, err)
		}
		for _, obj := range page.Contents {
			if _, err := a.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(a.Bucket), Key: obj.Key}); err != nil {
				return fmt.Errorf("delete %s: %w", aws.ToString(obj.Key), err)
			}
		}
	}
	return nil
}

// Put uploads the stream to s3://Bucket/key and returns the object version
// ("" if the bucket does not have versioning enabled).
func (a *S3Artifacts) Put(ctx context.Context, key string, r io.Reader) (string, error) {
	out, err := a.uploader.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket:      aws.String(a.Bucket),
		Key:         aws.String(key),
		Body:        r,
		ContentType: aws.String("application/zip"),
	})
	if err != nil {
		return "", fmt.Errorf("upload s3://%s/%s: %w", a.Bucket, key, err)
	}
	return aws.ToString(out.VersionID), nil
}

// NewS3Client loads AWS configuration from the environment for region. A
// non-empty endpoint (e.g. Floci at http://localhost:4566) switches to
// path-style addressing, which emulators require.
func NewS3Client(ctx context.Context, region, endpoint string) (*s3.Client, error) {
	if region == "" {
		return nil, errors.New("AWS region is required")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
		}
	}), nil
}

// OpenArtifactStore returns the store named by kind: "local" (files under
// dir) or "s3" (bucket, using region and an optional endpoint such as Floci).
func OpenArtifactStore(ctx context.Context, kind, dir, region, endpoint, bucket string) (ArtifactStore, error) {
	switch kind {
	case "local":
		return &LocalArtifacts{Dir: dir}, nil
	case "s3":
		client, err := NewS3Client(ctx, region, endpoint)
		if err != nil {
			return nil, err
		}
		return NewS3Artifacts(client, bucket), nil
	default:
		return nil, fmt.Errorf("unknown artifact store %q", kind)
	}
}

// pnpmStore is where pnpm keeps its package store when the project is on a
// different filesystem from the home directory, as in a build container.
const pnpmStore = ".pnpm-store"

// removePnpmStore deletes pnpm's store from a finished build. node_modules has
// its own copies (or hard links), so the store would only double the bundle.
// The exception is pnpm's global virtual store, whose node_modules are symlinks
// into <store>/<version>/links; that store stays.
func removePnpmStore(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	links, err := fs.Glob(root.FS(), pnpmStore+"/*/links")
	if err != nil {
		return err
	}
	if len(links) > 0 {
		return nil
	}
	if err := root.RemoveAll(pnpmStore); err != nil {
		return fmt.Errorf("remove the pnpm store: %w", err)
	}
	return nil
}
