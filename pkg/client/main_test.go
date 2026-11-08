package client

import (
	"os"
	"testing"
)

// Tests must never write to the real Keychain or Secret Service of the machine
// running them. Tests of the store replace systemTokenStore with a fake.
func TestMain(m *testing.M) {
	os.Setenv("APP2IT_TOKEN_STORE", "file")
	os.Exit(m.Run())
}
