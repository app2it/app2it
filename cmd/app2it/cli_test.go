package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/app2it/app2it/internal/version"
)

// TestCommandSurface pins the commands, aliases and flags of the pre-Cobra
// CLI so scripts keep working.
func TestCommandSurface(t *testing.T) {
	root := newRootCmd()
	for path, flags := range map[string][]string{
		"login":                  {"token", "api-url", "sso", "no-browser"},
		"logout":                 {"keep-token"},
		"init":                   {"name", "slug", "org", "root", "force"},
		"root-dir":               {"project", "clear"},
		"jobs":                   {"project"},
		"projects delete":        {"confirm", "reason"},
		"jobs list":              {"project"},
		"jobs runs":              {"project"},
		"jobs run":               {"project"},
		"check":                  {"root", "project", "offline"},
		"skill install":          {"user", "force"},
		"skill show":             {},
		"tasks":                  {"project"},
		"tasks list":             {"project"},
		"tasks run":              {"project", "branch", "detach"},
		"tasks runs":             {"project"},
		"tasks cancel":           {"project"},
		"deploy":                 {"project", "no-traffic", "wait", "detach"},
		"promote":                {"project", "wait", "detach"},
		"preview list":           {"project"},
		"preview ls":             {"project"},
		"preview url":            {"project", "next", "ttl", "path"},
		"preview rm":             {"project"},
		"verify-first":           {"project"},
		"github":                 {"project"},
		"github connect":         {"project"},
		"github disconnect":      {"project"},
		"rollback":               {"project", "yes", "wait", "detach"},
		"deployments":            {"project"},
		"auto-deploy":            {"project"},
		"logs":                   {"follow", "source", "project"},
		"env list":               {"project"},
		"env ls":                 {"project"},
		"env set":                {"secret", "for", "project"},
		"env unset":              {"project"},
		"env rm":                 {"project"},
		"db create":              {"project"},
		"db info":                {"url", "project"},
		"db destroy":             {"confirm", "project"},
		"admin create-user":      {"email", "name", "admin"},
		"admin users":            {"all"},
		"admin user":             nil,
		"admin disable":          nil,
		"admin enable":           nil,
		"admin delete":           {"reason"},
		"admin reset-tokens":     {"issue", "name"},
		"admin projects":         {"needs-owner"},
		"admin transfer":         {"to"},
		"admin audit":            {"after", "limit", "json", "verify"},
		"admin scim-token":       {"revoke"},
		"projects":               {"all"},
		"publish":                {"name", "org", "public", "reason"},
		"orgs":                   nil,
		"org create":             {"name"},
		"org show":               nil,
		"org add":                {"owner"},
		"org remove":             nil,
		"team create":            {"name"},
		"team delete":            nil,
		"team add":               nil,
		"team remove":            nil,
		"team link":              nil,
		"team unlink":            nil,
		"access":                 {"project"},
		"access grant":           {"project"},
		"access revoke":          {"project"},
		"protect":                {"project"},
		"protect on":             {"project"},
		"protect off":            {"project", "yes"},
		"protect grant":          {"project", "team", "user", "role"},
		"protect revoke":         {"project", "team", "user", "role"},
		"service-account create": nil,
		"sa list":                nil,
		"sa token":               {"name", "project", "role", "expires"},
		"sa delete":              nil,
		"git-credential":         nil,
		"version":                nil,
		"info":                   {"project"},
		"tokens list":            nil,
		"tokens create":          {"project", "role", "expires"},
		"tokens revoke":          nil,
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
		if err := root.Execute(); err != nil || strings.TrimSpace(out.String()) != "app2it CLI version "+version.String() {
			t.Errorf("%v: %q, %v", args, out.String(), err)
		}
	}
}

func TestSlugFromRemoteReadsOnlyTheApp2itRemote(t *testing.T) {
	for remote, want := range map[string]string{"app2it": "my-app", "appit": ""} {
		t.Run(remote, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, args := range [][]string{{"init", "-q"}, {"remote", "add", remote, "https://api.example.com/git/my-app.git"}} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			if got := slugFromRemote(); got != want {
				t.Errorf("slugFromRemote() = %q, want %q", got, want)
			}
		})
	}
}
