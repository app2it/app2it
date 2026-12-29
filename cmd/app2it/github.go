package main

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/models"
)

func newGitHubCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "github [connect owner/repo | disconnect]",
		Short: "Deploy from a GitHub repository instead of `git push app2it`",
		Long: `With a repository connected, pushes to GitHub deploy the project: the default
branch goes live (or waits for "app2it promote" with verify-first) and other
branches get private previews. app2it reports a commit status for each deploy
and comments the preview host on pull requests. "git push app2it" is refused
while connected.

The app2it GitHub App must be installed on the repository, and the repository
must name the project in app2it.toml on its default branch. "app2it github"
prints the lines to add.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return githubStatus(project) },
	}
	addProjectFlag(cmd, &project)
	connect := &cobra.Command{
		Use:   "connect owner/repo",
		Short: "Make a GitHub repository the project's source",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return githubConnect(project, args[0]) },
	}
	disconnect := &cobra.Command{
		Use:   "disconnect",
		Short: "Stop deploying from GitHub; `git push app2it` works again",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return githubConnect(project, "") },
	}
	for _, c := range []*cobra.Command{connect, disconnect} {
		addProjectFlag(c, &project)
		cmd.AddCommand(c)
	}
	return cmd
}

func githubStatus(project string) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := api.GetProject(ctx, slug)
	if err != nil {
		return err
	}
	if info.GitHubRepo == "" {
		fmt.Printf("%s is not connected to GitHub; it deploys from `git push app2it`.\n\n", slug)
		fmt.Printf("To connect a repository, add this to %s on its default branch:\n\n%s\nThen run: app2it github connect owner/repo\n", githubFile(info), githubLines(info))
	} else if !info.GitHubConfirmed {
		fmt.Printf("%s deploys from GitHub repository %s, which hasn't named this project.\n\n", slug, info.GitHubRepo)
		fmt.Printf("To confirm the connection, add this to %s on its default branch:\n\n%s\nThen run: app2it github connect %s\n", githubFile(info), githubLines(info), info.GitHubRepo)
	} else {
		fmt.Printf("%s deploys from GitHub repository %s.\n", slug, info.GitHubRepo)
	}
	return nil
}

func githubFile(p *models.ProjectInfo) string { return path.Join(p.RootDir, "app2it.toml") }

func githubLines(p *models.ProjectInfo) string {
	return fmt.Sprintf("  [github]\n  projects = [%q]\n", p.ID)
}

func githubConnect(project, repo string) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := api.ConnectGitHub(ctx, slug, repo); err != nil {
		return err
	}
	if repo == "" {
		fmt.Printf("%s is disconnected from GitHub; deploy with `git push app2it`.\n", slug)
		return nil
	}
	fmt.Printf("%s now deploys from %s. Push there; `git push app2it` is refused while connected.\n", slug, repo)
	return nil
}
