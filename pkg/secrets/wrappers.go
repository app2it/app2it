package secrets

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"
)

// LocalKey wraps data keys with a 32-byte key held by the control plane.
// For development; production uses KMS (DECISIONS.md D18).
type LocalKey struct {
	key []byte
}

// NewLocalKey returns a wrapper for a 32-byte key.
func NewLocalKey(key []byte) (*LocalKey, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secrets key must be 32 bytes, got %d", len(key))
	}
	return &LocalKey{key: append([]byte(nil), key...)}, nil
}

// localKeyBinding is bound to every locally wrapped data key. Like kmsContext,
// it keeps the earlier name on purpose, because stored data keys depend on it.
var localKeyBinding = []byte("appit:data-key")

func (l *LocalKey) Name() string { return "local" }

func (l *LocalKey) Wrap(_ context.Context, dataKey []byte) ([]byte, error) {
	return seal(l.key, dataKey, localKeyBinding)
}

func (l *LocalKey) Unwrap(_ context.Context, wrapped []byte) ([]byte, error) {
	k, err := open(l.key, wrapped, localKeyBinding)
	if err != nil {
		return nil, errors.New("data key was not wrapped with this secrets key")
	}
	return k, nil
}

// LoadLocalKey returns the development key from, in order: base64 in
// envValue, the file at path, or a new random key written to path (0600).
func LoadLocalKey(envValue, path string) (*LocalKey, bool, error) {
	if envValue != "" {
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(envValue))
		if err != nil {
			return nil, false, fmt.Errorf("SECRETS_KEY is not valid base64: %w", err)
		}
		k, err := NewLocalKey(key)
		return k, false, err
	}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			return nil, false, fmt.Errorf("%s is not valid base64: %w", path, err)
		}
		k, err := NewLocalKey(key)
		return k, false, err
	case !errors.Is(err, fs.ErrNotExist):
		return nil, false, err
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	// O_EXCL: never overwrite a key another process just created.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("create secrets key file: %w", err)
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err != nil {
		f.Close()
		return nil, false, err
	}
	if err := f.Close(); err != nil {
		return nil, false, err
	}
	k, err := NewLocalKey(key)
	return k, true, err
}

// KMSAPI is the part of the KMS client KMSKey uses.
type KMSAPI interface {
	Encrypt(ctx context.Context, in *kms.EncryptInput, opts ...func(*kms.Options)) (*kms.EncryptOutput, error)
	Decrypt(ctx context.Context, in *kms.DecryptInput, opts ...func(*kms.Options)) (*kms.DecryptOutput, error)
}

// KMSKey wraps data keys with an AWS KMS key.
type KMSKey struct {
	Client KMSAPI
	KeyID  string
}

// kmsContext is the encryption context bound to every wrapped data key. It
// keeps the product's earlier name on purpose: KMS can't decrypt a stored data
// key under a different context.
var kmsContext = map[string]string{"appit:purpose": "secrets-data-key"}

// NewKMSKey returns a KMS wrapper using AWS configuration from the
// environment. endpoint, when set, targets an emulator such as Floci.
func NewKMSKey(ctx context.Context, region, endpoint, keyID string) (*KMSKey, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	client := kms.NewFromConfig(cfg, func(o *kms.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})
	return &KMSKey{Client: client, KeyID: keyID}, nil
}

func (k *KMSKey) Name() string { return "kms" }

func (k *KMSKey) Wrap(ctx context.Context, dataKey []byte) ([]byte, error) {
	out, err := k.Client.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String(k.KeyID), Plaintext: dataKey, EncryptionContext: kmsContext})
	if err != nil {
		return nil, err
	}
	return out.CiphertextBlob, nil
}

func (k *KMSKey) Unwrap(ctx context.Context, wrapped []byte) ([]byte, error) {
	out, err := k.Client.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: wrapped, EncryptionContext: kmsContext})
	if err != nil {
		return nil, err
	}
	return out.Plaintext, nil
}
