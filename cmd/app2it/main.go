package main

import (
	"errors"
	"fmt"
	"net/http"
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
		if cmd.Name() != "login" {
			err = explainSignedOut(err)
		}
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

// explainSignedOut turns an instance's refusal of the CLI's token into what to
// do about it. Other errors are returned unchanged.
func explainSignedOut(err error) error {
	var refused *client.HTTPError
	if !errors.As(err, &refused) || refused.Status != http.StatusUnauthorized || refused.BaseURL == "" {
		return err
	}
	if client.Getenv("APP2IT_TOKEN") != "" {
		return fmt.Errorf("%s refused the token in APP2IT_TOKEN: it has expired or was revoked; set a new one", refused.BaseURL)
	}
	return fmt.Errorf("your sign-in to %s has expired or was revoked; run `app2it login %s`",
		refused.BaseURL, strings.TrimPrefix(refused.BaseURL, "https://"))
}

// newRootCmd builds the command tree. Every command keeps the names, flags
// and arguments of the original flag-based CLI.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "app2it",
		Short: "Serverless PaaS on AWS Lambda Web Functions",
		Long: `app2it deploys git repositories to AWS Lambda Web Functions.

Get started:
  app2it login                 Sign in to your app2it instance
  app2it init                  Create a project and add the "app2it" git remote
  git push app2it main         Build and deploy
  app2it publish page.html     Put one HTML file online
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
	add("start", newLoginCmd(), newLogoutCmd(), newInfoCmd(), newInitCmd(), newCheckCmd(), newSkillCmd(), newTokensCmd())
	add("deploy", newDeployCmd(), newPublishCmd(), newRollbackCmd(), newPromoteCmd(), newPreviewCmd(), newDeploymentsCmd(), newLogsCmd(), newAutoDeployCmd())
	add("config", newEnvCmd(), newDBCmd(), newVerifyFirstCmd(), newGitHubCmd(), newRootDirCmd(), newJobsCmd(), newTasksCmd(), newChecksCmd())
	add("admin", newProjectsCmd(), newOrgsCmd(), newOrgCmd(), newTeamCmd(), newAccessCmd(), newProtectCmd(), newMaintenanceCmd(), newDisableCmd(), newEnableCmd(), newServiceAccountCmd(), newAdminCmd())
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
