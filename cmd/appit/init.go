package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/client"
	"github.com/appit-platform/appit/pkg/models"
)

// runInit implements `appit init [--name <name>] [--slug <slug>] [--force]`.
func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	name := fs.String("name", "", "project name (default: current directory name)")
	slug := fs.String("slug", "", "project slug, used in URLs (default: derived from the name)")
	force := fs.Bool("force", false, "replace an existing `appit` git remote that points elsewhere")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if out, err := exec.Command("git", "rev-parse", "--git-dir").CombinedOutput(); err != nil {
		return fmt.Errorf("not inside a git repository (run `git init` first): %s", strings.TrimSpace(string(out)))
	}
	// Check the remote before creating anything, so a refused init leaves no project behind.
	existing := gitOutput("remote", "get-url", "appit")
	if existing != "" && !*force {
		return fmt.Errorf("an `appit` remote already exists (%s); use --force to replace it", existing)
	}

	if *name == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		*name = filepath.Base(wd)
	}

	api, err := client.Resolve("")
	if err != nil {
		return err
	}
	if api.Token == "" {
		return fmt.Errorf("not logged in; run `appit login`")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	project, err := api.CreateProject(ctx, models.CreateProjectRequest{Name: *name, Slug: *slug})
	if err != nil {
		return err
	}

	if existing != "" {
		err = gitRun("remote", "set-url", "appit", project.GitURL)
	} else {
		err = gitRun("remote", "add", "appit", project.GitURL)
	}
	if err != nil {
		return fmt.Errorf("project %s was created, but configuring the git remote failed: %w", project.Slug, err)
	}
	if err := configureCredentialHelper(project.GitURL); err != nil {
		return fmt.Errorf("project %s was created, but configuring git credentials failed: %w", project.Slug, err)
	}

	fmt.Printf("Created project %s\n", project.Slug)
	fmt.Printf("Git remote `appit` -> %s\n", project.GitURL)
	fmt.Println("\nDeploy with: git push appit main")
	return nil
}

// configureCredentialHelper makes git in this repository get credentials for
// the git server from `appit git-credential`. The empty helper first clears
// helpers inherited from global config (such as osxkeychain), so the stored
// appit token is always the one used and never copied into another store.
func configureCredentialHelper(gitURL string) error {
	u, err := url.Parse(gitURL)
	if err != nil {
		return fmt.Errorf("parse git url: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate appit binary: %w", err)
	}
	key := fmt.Sprintf("credential.%s://%s.helper", u.Scheme, u.Host)
	helper := fmt.Sprintf("!'%s' git-credential", strings.ReplaceAll(exe, "'", `'\''`))

	_ = gitRun("config", "--local", "--unset-all", key) // absent on first run
	if err := gitRun("config", "--local", "--add", key, ""); err != nil {
		return err
	}
	return gitRun("config", "--local", "--add", key, helper)
}

func gitRun(args ...string) error {
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func gitOutput(args ...string) string {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
