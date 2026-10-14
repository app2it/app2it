// Package secrets encrypts values at rest with envelope encryption
// (DECISIONS.md D18): each value gets its own random AES-256-GCM data key,
// which is wrapped by a key-encryption key held locally (development) or in
// AWS KMS (production).
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Prefix marks an encrypted value: enc:v1:<wrapper>:<wrapped key>:<nonce+ciphertext>.
const Prefix = "enc:v1:"

var b64 = base64.RawURLEncoding

// KeyWrapper protects data keys with a key-encryption key.
type KeyWrapper interface {
	// Name identifies the wrapper in stored values, e.g. "local" or "kms".
	Name() string
	Wrap(ctx context.Context, dataKey []byte) ([]byte, error)
	Unwrap(ctx context.Context, wrapped []byte) ([]byte, error)
}

// Cipher encrypts and decrypts values. It is safe for concurrent use.
type Cipher struct {
	wrapper KeyWrapper

	mu    sync.Mutex
	cache map[string][]byte // wrapped key -> data key, to avoid repeat KMS calls
}

// maxCachedKeys bounds the unwrap cache.
const maxCachedKeys = 1024

// New returns a Cipher that wraps data keys with w.
func New(w KeyWrapper) *Cipher {
	return &Cipher{wrapper: w, cache: make(map[string][]byte)}
}

// IsEncrypted reports whether v was produced by Encrypt.
func IsEncrypted(v string) bool { return strings.HasPrefix(v, Prefix) }

// Encrypt seals plaintext. aad (associated data) binds the ciphertext to
// where it is stored, e.g. "env:<project>:<key>"; Decrypt must be given the
// same aad, so a value copied to another row fails to decrypt.
func (c *Cipher) Encrypt(ctx context.Context, plaintext, aad string) (string, error) {
	dataKey := make([]byte, 32)
	if _, err := rand.Read(dataKey); err != nil {
		return "", err
	}
	wrapped, err := c.wrapper.Wrap(ctx, dataKey)
	if err != nil {
		return "", fmt.Errorf("wrap data key: %w", err)
	}
	sealed, err := seal(dataKey, []byte(plaintext), []byte(aad))
	if err != nil {
		return "", err
	}
	return Prefix + c.wrapper.Name() + ":" + b64.EncodeToString(wrapped) + ":" + b64.EncodeToString(sealed), nil
}

// Decrypt opens a value from Encrypt. Values without the prefix are legacy
// plaintext and are returned unchanged.
func (c *Cipher) Decrypt(ctx context.Context, value, aad string) (string, error) {
	if !IsEncrypted(value) {
		return value, nil
	}
	parts := strings.Split(strings.TrimPrefix(value, Prefix), ":")
	if len(parts) != 3 {
		return "", errors.New("malformed encrypted value")
	}
	if parts[0] != c.wrapper.Name() {
		return "", fmt.Errorf("value was encrypted with the %q key provider, but %q is configured", parts[0], c.wrapper.Name())
	}
	wrapped, err1 := b64.DecodeString(parts[1])
	sealed, err2 := b64.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		return "", errors.New("malformed encrypted value")
	}
	dataKey, err := c.unwrap(ctx, parts[1], wrapped)
	if err != nil {
		return "", err
	}
	plaintext, err := open(dataKey, sealed, []byte(aad))
	if err != nil {
		return "", errors.New("decrypt value: authentication failed (wrong key or the value was moved)")
	}
	return string(plaintext), nil
}

func (c *Cipher) unwrap(ctx context.Context, cacheKey string, wrapped []byte) ([]byte, error) {
	c.mu.Lock()
	if k, ok := c.cache[cacheKey]; ok {
		c.mu.Unlock()
		return k, nil
	}
	c.mu.Unlock()

	dataKey, err := c.wrapper.Unwrap(ctx, wrapped)
	if err != nil {
		return nil, fmt.Errorf("unwrap data key: %w", err)
	}
	c.mu.Lock()
	if len(c.cache) >= maxCachedKeys {
		c.cache = make(map[string][]byte)
	}
	c.cache[cacheKey] = dataKey
	c.mu.Unlock()
	return dataKey, nil
}

// seal encrypts with AES-256-GCM, returning nonce||ciphertext.
func seal(key, plaintext, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func open(key, sealed, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], aad)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
