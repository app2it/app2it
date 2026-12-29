package codebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// S3Transfer is a Transfer on a bucket. Each session assumes a role with a
// policy naming its keys: addresses signed by the host's own role would stop
// working when that role's credentials rotate.
type S3Transfer struct {
	STS      *sts.Client
	RoleARN  string
	Bucket   string
	KeyARN   string // the bucket's KMS key, if it has one
	Region   string
	Endpoint string // an emulator's address; empty for AWS
}

func (t *S3Transfer) Open(ctx context.Context, name string, keys ...string) (Session, error) {
	policy, err := sessionPolicy(t.RoleARN, t.Bucket, t.KeyARN, keys)
	if err != nil {
		return nil, err
	}
	out, err := t.STS.AssumeRole(ctx, &sts.AssumeRoleInput{RoleArn: &t.RoleARN, RoleSessionName: &name, Policy: &policy,
		DurationSeconds: aws.Int32(3600)}) // the most one role may ask for another
	if err != nil {
		return nil, fmt.Errorf("assume transfer role: %w", err)
	}
	if out.Credentials == nil {
		return nil, errors.New("assume transfer role: no credentials returned")
	}
	c := out.Credentials
	client := s3.New(s3.Options{Region: t.Region,
		Credentials: credentials.NewStaticCredentialsProvider(aws.ToString(c.AccessKeyId), aws.ToString(c.SecretAccessKey), aws.ToString(c.SessionToken))},
		func(o *s3.Options) {
			if t.Endpoint != "" {
				o.BaseEndpoint, o.UsePathStyle = aws.String(t.Endpoint), true
			}
		})
	return &s3Session{bucket: t.Bucket, client: client, presign: s3.NewPresignClient(client)}, nil
}

// sessionPolicy narrows the role to the objects named, and the bucket's key.
func sessionPolicy(role, bucket, kmsKey string, keys []string) (string, error) {
	partition := "aws"
	if parts := strings.Split(role, ":"); len(parts) > 1 {
		partition = parts[1]
	}
	resources := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" || strings.ContainsAny(k, "*?$") {
			return "", fmt.Errorf("invalid transfer key %q", k)
		}
		resources = append(resources, "arn:"+partition+":s3:::"+bucket+"/"+k)
	}
	if len(resources) == 0 {
		return "", errors.New("a transfer session needs keys")
	}
	statements := []any{map[string]any{"Effect": "Allow",
		"Action": []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"}, "Resource": resources}}
	if kmsKey != "" {
		statements = append(statements, map[string]any{"Effect": "Allow",
			"Action": []string{"kms:Decrypt", "kms:GenerateDataKey"}, "Resource": kmsKey})
	}
	b, err := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": statements})
	return string(b), err
}

type s3Session struct {
	bucket  string
	client  *s3.Client
	presign *s3.PresignClient
}

func (s *s3Session) Put(ctx context.Context, key string, r io.Reader) error {
	_, err := transfermanager.New(s.client).UploadObject(ctx, &transfermanager.UploadObjectInput{Bucket: &s.bucket, Key: &key, Body: r})
	return err
}

func (s *s3Session) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s *s3Session) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &key})
	return err
}

func (s *s3Session) SignGet(ctx context.Context, key string, valid time.Duration) (string, error) {
	out, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key}, s3.WithPresignExpires(valid))
	if err != nil {
		return "", err
	}
	return out.URL, nil
}

func (s *s3Session) SignPost(ctx context.Context, key string, max int64, valid time.Duration) (string, map[string]string, error) {
	out, err := s.presign.PresignPostObject(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: &key}, func(o *s3.PresignPostOptions) {
		o.Expires = valid
		o.Conditions = []any{[]any{"content-length-range", 0, max}}
	})
	if err != nil {
		return "", nil, err
	}
	return out.URL, out.Values, nil
}
