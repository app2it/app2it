package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestCommandSurface pins the commands, aliases and flags of the pre-Cobra
// CLI so scripts keep working.
func TestCommandSurface(t *testing.T) {
	root := newRootCmd()
	for path, flags := range map[string][]string{
		"login":             {"token", "api-url"},
		"init":              {"name", "slug", "force"},
		"deploy":            {"project"},
		"deployments":       {"project"},
		"auto-deploy":       {"project"},
		"logs":              {"follow", "source", "project"},
		"env list":          {"project"},
		"env ls":            {"project"},
		"env set":           {"secret", "project"},
		"env unset":         {"project"},
		"env rm":            {"project"},
		"db create":         {"project"},
		"db info":           {"url", "project"},
		"db destroy":        {"confirm", "project"},
		"admin create-user": {"email", "name", "admin"},
		"git-credential":    nil,
		"version":           nil,
		"tokens list":       nil,
		"tokens create":     nil,
		"tokens revoke":     nil,
	} {
		cmd, rest, err := root.Find(strings.Fields(path))
		if err != nil || len(rest) != 0 {
			t.Errorf("%s: not found (%v, rest %v)", path, err, rest)
			continue
		}
		for _, f := range flags {
			if cmd.Flags().Lookup(f) == nil && cmd.InheritedFlags().Lookup(f) == nil {
				t.Errorf("%s: missing --%s", path, f)
			}
		}
	}
	if f := root.Commands(); len(f) == 0 {
		t.Fatal("no commands")
	}
	logs, _, _ := root.Find([]string{"logs"})
	if logs.Flags().ShorthandLookup("f") == nil {
		t.Error("logs: missing -f")
	}
}

func TestVersionForms(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
		root := newRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil || strings.TrimSpace(out.String()) != "appit CLI version "+version {
			t.Errorf("%v: %q, %v", args, out.String(), err)
		}
	}
}
