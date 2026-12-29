package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"

	"github.com/app2it/app2it/internal/version"
)

func main() {
	root := newRootCmd()
	cmd, err := root.ExecuteC()
	if err != nil {
		// Errors read as "app2it <command>: <message>", as before Cobra.
		name := strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
		if cmd == root {
			fmt.Fprintf(os.Stderr, "app2it: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "app2it %s: %v\n", name, err)
		}
		os.Exit(1)
	}
}

// newRootCmd builds the command tree. Every command keeps the names, flags
// and arguments of the original flag-based CLI.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "app2it",
		Short: "Serverless PaaS on AWS Lambda Web Functions",
		Long: `app2it deploys git repositories to AWS Lambda Web Functions.

Get started:
  app2it login                 Save an API token for this machine
  app2it init                  Create a project and add the "app2it" git remote
  git push app2it main         Build and deploy
  app2it logs -f               Follow live logs`,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{
			HiddenDefaultCmd: true,
		},
	}
	root.SetVersionTemplate("app2it CLI version {{.Version}}\n")
	root.Flags().BoolP("version", "v", false, "show the app2it CLI version")

	root.AddGroup(
		&cobra.Group{ID: "start", Title: "Getting started:"},
		&cobra.Group{ID: "deploy", Title: "Deploying:"},
		&cobra.Group{ID: "config", Title: "Configuration:"},
		&cobra.Group{ID: "admin", Title: "Administration:"},
	)
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("start", newLoginCmd(), newLogoutCmd(), newInitCmd(), newTokensCmd())
	add("deploy", newDeployCmd(), newRollbackCmd(), newPromoteCmd(), newPreviewCmd(), newDeploymentsCmd(), newLogsCmd(), newAutoDeployCmd())
	add("config", newEnvCmd(), newDBCmd(), newVerifyFirstCmd(), newGitHubCmd(), newRootDirCmd(), newJobsCmd(), newChecksCmd())
	add("admin", newProjectsCmd(), newOrgsCmd(), newOrgCmd(), newTeamCmd(), newAccessCmd(), newProtectCmd(), newServiceAccountCmd(), newAdminCmd())
	root.AddCommand(newGitCredentialCmd(), newVersionCmd())
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the app2it CLI version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "app2it CLI version %s\n", version.String())
		},
	}
}

// addProjectFlag registers --project, defaulting to $APP2IT_PROJECT.
func addProjectFlag(cmd *cobra.Command, project *string) {
	cmd.Flags().StringVar(project, "project", client.Getenv("APP2IT_PROJECT"), "project slug (default: from the \"app2it\" git remote)")
}
