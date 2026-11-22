package client

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCredentialsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app2it", "credentials.json")

	empty, err := LoadCredentials(path)
	if err != nil || empty != (Credentials{}) {
		t.Fatalf("missing file: %+v, %v", empty, err)
	}

	want := Credentials{APIURL: "https://api.apps.example.com", Token: "appit_secret"}
	if err := SaveCredentials(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadCredentials(path)
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("credentials mode = %o, want 600", perm)
		}
	}
}

func TestResolvePrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APP2IT_API_URL", "")
	t.Setenv("APP2IT_TOKEN", "")
	t.Setenv("APPIT_API_URL", "")
	t.Setenv("APPIT_TOKEN", "")

	if _, err := Resolve(""); !errors.Is(err, ErrNoInstance) {
		t.Fatalf("nothing configured: %v", err)
	}

	path, _ := DefaultCredentialsPath()
	if err := SaveCredentials(path, Credentials{APIURL: "http://saved", Token: "appit_saved"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := Resolve(""); c.BaseURL != "http://saved" || c.Token != "appit_saved" {
		t.Fatalf("saved: %+v", c)
	}

	t.Setenv("APP2IT_API_URL", "http://env")
	t.Setenv("APP2IT_TOKEN", "appit_env")
	if c, _ := Resolve(""); c.BaseURL != "http://env" || c.Token != "appit_env" {
		t.Fatalf("env: %+v", c)
	}
	if c, _ := Resolve("http://flag"); c.BaseURL != "http://flag" {
		t.Fatalf("flag: %+v", c)
	}
}

func TestDefaultCredentialsPathKeepsAnEarlierLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(base, "app2it", "credentials.json")
	if got, err := DefaultCredentialsPath(); err != nil || got != want {
		t.Fatalf("fresh machine: %q, %v", got, err)
	}
	earlier := filepath.Join(base, "appit", "credentials.json")
	if err := os.MkdirAll(filepath.Dir(earlier), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(earlier, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := DefaultCredentialsPath(); err != nil || got != earlier {
		t.Fatalf("earlier login: %q, %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := DefaultCredentialsPath(); err != nil || got != want {
		t.Fatalf("both present: %q, %v", got, err)
	}
}
