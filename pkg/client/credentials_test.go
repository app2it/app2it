package client

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCredentialsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "appit", "credentials.json")

	empty, err := LoadCredentials(path)
	if err != nil || empty != (Credentials{}) {
		t.Fatalf("missing file: %+v, %v", empty, err)
	}

	want := Credentials{APIURL: "https://api.appit.dev", Token: "appit_secret"}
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
	t.Setenv("APPIT_API_URL", "")
	t.Setenv("APPIT_TOKEN", "")

	c, err := Resolve("")
	if err != nil || c.BaseURL != DefaultAPIURL || c.Token != "" {
		t.Fatalf("defaults: %+v, %v", c, err)
	}

	path, _ := DefaultCredentialsPath()
	if err := SaveCredentials(path, Credentials{APIURL: "http://saved", Token: "appit_saved"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := Resolve(""); c.BaseURL != "http://saved" || c.Token != "appit_saved" {
		t.Fatalf("saved: %+v", c)
	}

	t.Setenv("APPIT_API_URL", "http://env")
	t.Setenv("APPIT_TOKEN", "appit_env")
	if c, _ := Resolve(""); c.BaseURL != "http://env" || c.Token != "appit_env" {
		t.Fatalf("env: %+v", c)
	}
	if c, _ := Resolve("http://flag"); c.BaseURL != "http://flag" {
		t.Fatalf("flag: %+v", c)
	}
}
