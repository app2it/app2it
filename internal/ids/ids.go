// Package ids generates random, prefixed identifiers such as "dep_1f2e3d4c5b6a7980".
package ids

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// New returns prefix + "_" + 16 random hex characters.
func New(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b)
}
