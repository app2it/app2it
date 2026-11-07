package secrets

import (
	"bytes"
	"crypto/rand"
	"testing"
)

// Stored data keys are bound to these exact values. They keep the product's
// earlier name on purpose: changing either one makes every stored secret
// unreadable. These tests spell the values out so a rename can't update the
// code and the test together.

func TestLocalKeyUnwrapsDataKeysStoredUnderTheOriginalBinding(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	dataKey := []byte("0123456789abcdef0123456789abcdef")
	stored, err := seal(key, dataKey, []byte("appit:data-key"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewLocalKey(key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.Unwrap(ctx, stored)
	if err != nil {
		t.Fatalf("unwrap a stored data key: %v", err)
	}
	if !bytes.Equal(got, dataKey) {
		t.Fatalf("unwrapped %q", got)
	}
}

func TestKMSContextStaysTheOneStoredDataKeysUse(t *testing.T) {
	if len(kmsContext) != 1 || kmsContext["appit:purpose"] != "secrets-data-key" {
		t.Fatalf("kmsContext = %v; KMS can't decrypt stored data keys under a different context", kmsContext)
	}
}
