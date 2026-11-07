package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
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
while connected. The app2it GitHub App must be installed on the repository.`,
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
		fmt.Printf("%s is not connected to GitHub; it deploys from `git push app2it`.\n", slug)
	} else {
		fmt.Printf("%s deploys from GitHub repository %s.\n", slug, info.GitHubRepo)
	}
	return nil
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
