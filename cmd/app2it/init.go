package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newInitCmd() *cobra.Command {
	var name, slug, org, root string
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a project for this git repository and add the \"app2it\" git remote",
		Long: `Creates a project for the git repository in the current directory, adds an
"app2it" git remote, and configures git to authenticate with your app2it token.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return runInit(&name, &slug, org, root, force) },
	}
	cmd.Flags().StringVar(&name, "name", "", "project name (default: current directory name)")
	cmd.Flags().StringVar(&slug, "slug", "", "project slug, used in URLs (default: derived from the name)")
	cmd.Flags().StringVar(&org, "org", "", "organization to create the project in (default: the default organization)")
	cmd.Flags().StringVar(&root, "root", "", "monorepos: the repository subdirectory this project builds from, e.g. apps/web")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing \"app2it\" git remote that points elsewhere")
	return cmd
}

// runInit implements `app2it init [--name <name>] [--slug <slug>] [--force]`.
func runInit(name, slug *string, org, root string, force bool) error {

	if out, err := exec.Command("git", "rev-parse", "--git-dir").CombinedOutput(); err != nil {
		return fmt.Errorf("not inside a git repository (run `git init` first): %s", strings.TrimSpace(string(out)))
	}
	// Check the remote before creating anything, so a refused init leaves no project behind.
	existing := gitOutput("remote", "get-url", "app2it")
	if existing != "" && !force {
		return fmt.Errorf("an `app2it` remote already exists (%s); use --force to replace it", existing)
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
		return fmt.Errorf("not logged in; run `app2it login`")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	project, err := api.CreateProject(ctx, models.CreateProjectRequest{Name: *name, Slug: *slug, Org: org, RootDir: root})
	if err != nil {
		return err
	}

	if existing != "" {
		err = gitRun("remote", "set-url", "app2it", project.GitURL)
	} else {
		err = gitRun("remote", "add", "app2it", project.GitURL)
	}
	if err != nil {
		return fmt.Errorf("project %s was created, but configuring the git remote failed: %w", project.Slug, err)
	}
	if err := configureCredentialHelper(project.GitURL); err != nil {
		return fmt.Errorf("project %s was created, but configuring git credentials failed: %w", project.Slug, err)
	}

	fmt.Printf("Created project %s\n", project.Slug)
	fmt.Printf("Git remote `app2it` -> %s\n", project.GitURL)
	if project.AppProtected {
		fmt.Println("\nOnly you can open the app. To share it:")
		fmt.Println("  with a person or team:   app2it protect grant --user <email> | --team <slug>")
		fmt.Println("  with anyone:             app2it protect off --reason <text>")
	} else {
		fmt.Println("\nThe app will be public: anyone with the link can open it. This installation can't")
		fmt.Println("require sign-in until your platform team connects single sign-on.")
	}
	if found, err := inspectFolder(project.RootDir); err == nil && len(found.Problems)+len(found.Warnings) > 0 {
		fmt.Println("\nBefore you deploy (app2it check shows this again):")
		found.print(os.Stdout)
	}
	fmt.Println("\nDeploy with: git push app2it main")
	return nil
}

// configureCredentialHelper makes git in this repository get credentials for
// the git server from `app2it git-credential`. The empty helper first clears
// helpers inherited from global config (such as osxkeychain), so the stored
// app2it token is always the one used and never copied into another store.
func configureCredentialHelper(gitURL string) error {
	u, err := url.Parse(gitURL)
	if err != nil {
		return fmt.Errorf("parse git url: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate app2it binary: %w", err)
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
