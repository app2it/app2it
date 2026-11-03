package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appit-platform/appit/internal/version"
)

func main() {
	root := newRootCmd()
	cmd, err := root.ExecuteC()
	if err != nil {
		// Errors read as "appit <command>: <message>", as before Cobra.
		name := strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
		if cmd == root {
			fmt.Fprintf(os.Stderr, "appit: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "appit %s: %v\n", name, err)
		}
		os.Exit(1)
	}
}

// newRootCmd builds the command tree. Every command keeps the names, flags
// and arguments of the original flag-based CLI.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "appit",
		Short: "Serverless PaaS on AWS Lambda Web Functions",
		Long: `appit deploys git repositories to AWS Lambda Web Functions.

Get started:
  appit login                 Save an API token for this machine
  appit init                  Create a project and add the "appit" git remote
  git push appit main         Build and deploy
  appit logs -f               Follow live logs`,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{
			HiddenDefaultCmd: true,
		},
	}
	root.SetVersionTemplate("appit CLI version {{.Version}}\n")
	root.Flags().BoolP("version", "v", false, "show the appit CLI version")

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
	add("start", newLoginCmd(), newInitCmd(), newTokensCmd())
	add("deploy", newDeployCmd(), newRollbackCmd(), newPromoteCmd(), newPreviewCmd(), newDeploymentsCmd(), newLogsCmd(), newAutoDeployCmd())
	add("config", newEnvCmd(), newDBCmd(), newVerifyFirstCmd(), newGitHubCmd(), newRootDirCmd(), newJobsCmd())
	add("admin", newProjectsCmd(), newOrgsCmd(), newOrgCmd(), newTeamCmd(), newAccessCmd(), newProtectCmd(), newServiceAccountCmd(), newAdminCmd())
	root.AddCommand(newGitCredentialCmd(), newVersionCmd())
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the appit CLI version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "appit CLI version %s\n", version.String())
		},
	}
}

// addProjectFlag registers --project, defaulting to $APPIT_PROJECT.
func addProjectFlag(cmd *cobra.Command, project *string) {
	cmd.Flags().StringVar(project, "project", os.Getenv("APPIT_PROJECT"), "project slug (default: from the \"appit\" git remote)")
}
