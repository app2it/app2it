package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/client"
)

// runDeploy implements `appit deploy [--project <slug>] [ref]`.
func runDeploy(args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	project := fs.String("project", os.Getenv("APPIT_PROJECT"), "project slug (default: from the `appit` git remote)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: appit deploy [--project <slug>] [branch | commit-sha]")
		fmt.Fprintln(fs.Output(), "\nDeploys the given branch or commit (default: the project's default branch).")
		fmt.Fprintln(fs.Output(), "Use a commit SHA to roll back. The commit must already be pushed.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		fs.Usage()
		return fmt.Errorf("expected at most one ref")
	}

	slug := *project
	if slug == "" {
		slug = slugFromRemote()
	}
	if slug == "" {
		return fmt.Errorf("could not determine the project; pass --project or add an `appit` git remote")
	}

	ref := fs.Arg(0)
	if looksLikeSHA(ref) && len(ref) < 40 {
		// The control plane needs a full SHA, so expand abbreviations locally.
		// If git can't, the ref is passed through as a branch name.
		out, err := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
		if err == nil {
			ref = strings.TrimSpace(string(out))
		}
	}

	api := &client.Client{BaseURL: envOr("APPIT_API_URL", "http://localhost:4000")}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dep, err := api.Deploy(ctx, slug, ref)
	if err != nil {
		return err
	}

	target := dep.CommitSHA[:7]
	if dep.Branch != "" {
		target = dep.Branch + "@" + target
	}
	fmt.Printf("Deployment %s queued for %s (%s)\n", dep.ID, slug, target)
	return nil
}

// slugFromRemote reads the project slug from the `appit` remote URL, which
// has the form <host>/git/<slug>.git.
func slugFromRemote() string {
	out, err := exec.Command("git", "remote", "get-url", "appit").Output()
	if err != nil {
		return ""
	}
	u := strings.TrimSuffix(strings.TrimSpace(string(out)), "/")
	i := strings.LastIndex(u, "/")
	return strings.TrimSuffix(u[i+1:], ".git")
}

func looksLikeSHA(s string) bool {
	if len(s) < 4 || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
