package secrets

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/kms"

	"github.com/app2it/app2it/internal/testutil"
)

var ctx = context.Background()

func localCipher(t *testing.T) *Cipher {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	w, err := NewLocalKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return New(w)
}

func TestRoundTripAndBinding(t *testing.T) {
	c := localCipher(t)
	enc, err := c.Encrypt(ctx, "sk_live_123", "env:prj_1:STRIPE_KEY")
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(enc) || strings.Contains(enc, "sk_live_123") || !strings.HasPrefix(enc, "enc:v1:local:") {
		t.Fatalf("unexpected ciphertext %q", enc)
	}
	again, _ := c.Encrypt(ctx, "sk_live_123", "env:prj_1:STRIPE_KEY")
	if again == enc {
		t.Fatal("encryption must be randomized")
	}
	if got, err := c.Decrypt(ctx, enc, "env:prj_1:STRIPE_KEY"); err != nil || got != "sk_live_123" {
		t.Fatalf("decrypt = %q, %v", got, err)
	}

	// A value moved to another row (different associated data) fails.
	if _, err := c.Decrypt(ctx, enc, "env:prj_2:STRIPE_KEY"); err == nil {
		t.Fatal("decrypting with different associated data must fail")
	}
	// Empty strings round-trip too.
	e, _ := c.Encrypt(ctx, "", "x")
	if got, err := c.Decrypt(ctx, e, "x"); err != nil || got != "" {
		t.Fatalf("empty value: %q, %v", got, err)
	}
}

func TestDecryptFailures(t *testing.T) {
	c := localCipher(t)
	enc, _ := c.Encrypt(ctx, "secret", "aad")

	if _, err := localCipher(t).Decrypt(ctx, enc, "aad"); err == nil {
		t.Error("a different key must not decrypt")
	}
	// Flip a bit in the last ciphertext byte. Overwriting characters instead can
	// leave the value as it was.
	cut := strings.LastIndex(enc, ":") + 1
	raw, err := b64.DecodeString(enc[cut:])
	if err != nil || len(raw) == 0 {
		t.Fatalf("ciphertext: %d bytes, %v", len(raw), err)
	}
	raw[len(raw)-1] ^= 1
	tampered := enc[:cut] + b64.EncodeToString(raw)
	if _, err := c.Decrypt(ctx, tampered, "aad"); err == nil {
		t.Error("tampered ciphertext must not decrypt")
	}
	if _, err := c.Decrypt(ctx, "enc:v1:local:bad", "aad"); err == nil {
		t.Error("malformed value must fail")
	}
	if _, err := c.Decrypt(ctx, strings.Replace(enc, ":local:", ":kms:", 1), "aad"); err == nil || !strings.Contains(err.Error(), "kms") {
		t.Errorf("provider mismatch err = %v", err)
	}
	// Legacy plaintext passes through for migration.
	if got, err := c.Decrypt(ctx, "plain value", "aad"); err != nil || got != "plain value" {
		t.Errorf("plaintext passthrough = %q, %v", got, err)
	}
}

func TestLoadLocalKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "secrets.key")

	k1, created, err := LoadLocalKey("", path)
	if err != nil || !created {
		t.Fatalf("first load: created=%v err=%v", created, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %o, want 600", info.Mode().Perm())
	}
	k2, created, err := LoadLocalKey("", path)
	if err != nil || created {
		t.Fatalf("second load: created=%v err=%v", created, err)
	}
	enc, _ := New(k1).Encrypt(ctx, "v", "a")
	if got, err := New(k2).Decrypt(ctx, enc, "a"); err != nil || got != "v" {
		t.Fatalf("reloaded key cannot decrypt: %q, %v", got, err)
	}

	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	if _, _, err := LoadLocalKey(base64.StdEncoding.EncodeToString(raw), path); err != nil {
		t.Fatalf("env key: %v", err)
	}
	if _, _, err := LoadLocalKey("not base64!", path); err == nil {
		t.Error("bad base64 must fail")
	}
	if _, _, err := LoadLocalKey(base64.StdEncoding.EncodeToString(raw[:16]), path); err == nil {
		t.Error("short key must fail")
	}
}

func TestKMSOnFloci(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	w, err := NewKMSKey(ctx, "us-east-1", endpoint, "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := w.Client.(*kms.Client).CreateKey(ctx, &kms.CreateKeyInput{})
	if err != nil {
		t.Fatalf("create KMS key on Floci: %v", err)
	}
	w.KeyID = *key.KeyMetadata.KeyId

	c := New(w)
	enc, err := c.Encrypt(ctx, "db-password", "db:prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "enc:v1:kms:") {
		t.Fatalf("ciphertext %q", enc)
	}
	// A fresh cipher (no cache) must unwrap through KMS.
	if got, err := New(w).Decrypt(ctx, enc, "db:prj_1"); err != nil || got != "db-password" {
		t.Fatalf("decrypt via KMS = %q, %v", got, err)
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}
