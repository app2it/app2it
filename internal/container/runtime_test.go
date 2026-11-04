package container

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestReadyFailsForMissingRuntime(t *testing.T) {
	if err := Ready(context.Background(), "/nonexistent/appit-no-such-runtime"); err == nil {
		t.Fatal("expected an error for a missing runtime")
	}
}

func TestReadyProbeArgs(t *testing.T) {
	orig := runCommand
	defer func() { runCommand = orig }()
	cases := map[string][]string{
		"/usr/bin/docker":          {"version", "--format", "{{.Server.Version}}"},
		"/usr/local/bin/podman":    {"info"},
		"nerdctl":                  {"info"},
		"/usr/local/bin/container": {"system", "status"},
	}
	for rt, want := range cases {
		var got []string
		runCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			got = args
			return nil, nil
		}
		if err := Ready(context.Background(), rt); err != nil {
			t.Fatalf("%s: %v", rt, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: args = %v, want %v", rt, got, want)
		}
	}
}

func TestReadyErrorIncludesOutputLine(t *testing.T) {
	orig := runCommand
	defer func() { runCommand = orig }()
	runCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("\n  cannot connect to daemon\nsecond line\n"), errors.New("exit status 1")
	}
	err := Ready(context.Background(), "podman")
	if err == nil || !strings.Contains(err.Error(), "cannot connect to daemon") || strings.Contains(err.Error(), "second line") {
		t.Fatalf("err = %v", err)
	}
}
