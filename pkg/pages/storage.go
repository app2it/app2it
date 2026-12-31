// Package pages publishes single HTML files (docs/design/single-page-publishing.md).
//
// Each page is a project of kind "page" with two kinds of object in a private
// bucket: <project ID>/live.html, which CloudFront serves, and
// <project ID>/versions/<deployment ID>.html, one for each published version.
package pages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	contentType = "text/html; charset=utf-8"
	// cacheControl lets CloudFront and browsers keep a page for one second.
	// With no-cache, CloudFront sends an unchanged page in full every time.
	cacheControl = "max-age=1, must-revalidate"
	// versionMeta names the version a live object was copied from.
	versionMeta = "app2it-version"
)

// Storage keeps pages' files.
type Storage interface {
	// PutVersion stores one published version.
	PutVersion(ctx context.Context, key string, body io.ReadSeeker) error
	// SetLive makes the version at key what the project's address serves.
	SetLive(ctx context.Context, projectID, key string) error
	// LiveVersion is the key SetLive last made live, or "" if none.
	LiveVersion(ctx context.Context, projectID string) (string, error)
	// DeleteProject removes all of a deleted page's files.
	DeleteProject(ctx context.Context, projectID string) error
}

var idPattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// VersionKey is where a version is stored.
func VersionKey(projectID, deploymentID string) string {
	return projectID + "/versions/" + deploymentID + ".html"
}

func liveKey(projectID string) (string, error) {
	if !idPattern.MatchString(projectID) {
		return "", fmt.Errorf("invalid project ID %q", projectID)
	}
	return projectID + "/live.html", nil
}

// S3 is Storage in a bucket that only CloudFront may read.
type S3 struct {
	Client *s3.Client
	Bucket string
}

func (b *S3) PutVersion(ctx context.Context, key string, body io.ReadSeeker) error {
	_, err := b.Client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(b.Bucket), Key: aws.String(key), Body: body,
		ContentType: aws.String(contentType), CacheControl: aws.String(cacheControl)})
	if err != nil {
		return fmt.Errorf("store page version: %w", err)
	}
	return nil
}

func (b *S3) SetLive(ctx context.Context, projectID, key string) error {
	live, err := liveKey(projectID)
	if err != nil {
		return err
	}
	_, err = b.Client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(b.Bucket), Key: aws.String(live),
		CopySource: aws.String(b.Bucket + "/" + key), MetadataDirective: types.MetadataDirectiveReplace,
		ContentType: aws.String(contentType), CacheControl: aws.String(cacheControl), Metadata: map[string]string{versionMeta: key}})
	if err != nil {
		return fmt.Errorf("make page version live: %w", err)
	}
	return nil
}

func (b *S3) LiveVersion(ctx context.Context, projectID string) (string, error) {
	live, err := liveKey(projectID)
	if err != nil {
		return "", err
	}
	out, err := b.Client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.Bucket), Key: aws.String(live)})
	var missing *types.NotFound
	if errors.As(err, &missing) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read live page: %w", err)
	}
	return out.Metadata[versionMeta], nil
}

func (b *S3) DeleteProject(ctx context.Context, projectID string) error {
	if _, err := liveKey(projectID); err != nil {
		return err
	}
	list := s3.NewListObjectsV2Paginator(b.Client, &s3.ListObjectsV2Input{Bucket: aws.String(b.Bucket), Prefix: aws.String(projectID + "/")})
	for list.HasMorePages() {
		out, err := list.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list page files of %s: %w", projectID, err)
		}
		for _, o := range out.Contents {
			if _, err := b.Client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.Bucket), Key: o.Key}); err != nil {
				return fmt.Errorf("delete %s: %w", aws.ToString(o.Key), err)
			}
		}
	}
	return nil
}

// Dir is Storage in a local directory, for development and tests.
type Dir struct{ Path string }

func (d *Dir) PutVersion(_ context.Context, key string, body io.ReadSeeker) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	return d.write(key, raw)
}

func (d *Dir) SetLive(_ context.Context, projectID, key string) error {
	live, err := liveKey(projectID)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(d.file(key))
	if err != nil {
		return err
	}
	if err := d.write(live, raw); err != nil {
		return err
	}
	return d.write(projectID+"/version", []byte(key))
}

func (d *Dir) LiveVersion(_ context.Context, projectID string) (string, error) {
	raw, err := os.ReadFile(d.file(projectID + "/version"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

func (d *Dir) DeleteProject(_ context.Context, projectID string) error {
	if _, err := liveKey(projectID); err != nil {
		return err
	}
	return os.RemoveAll(d.file(projectID))
}

func (d *Dir) file(key string) string { return filepath.Join(d.Path, filepath.FromSlash(key)) }

func (d *Dir) write(key string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(d.file(key)), 0o750); err != nil {
		return err
	}
	tmp := d.file(key) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.file(key))
}
