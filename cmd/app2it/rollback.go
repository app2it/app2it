package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/models"
)

func newRollbackCmd() *cobra.Command {
	var project string
	var yes, wait, detach bool
	cmd := &cobra.Command{
		Use:   "rollback [deployment-id]",
		Short: "Put an earlier release back live without rebuilding",
		Long: `Releases an earlier deployment's bundle again, without building, using the
project's current environment variables and secrets. With no deployment ID it
restores the release that was live before the current one; running it again
keeps going back.

Rollback turns auto-deploy off so the next push does not redeploy the release
being undone. Turn it back on with "app2it auto-deploy on".

Rollback does not undo database changes; keep migrations backward compatible.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			interactive := isTerminal(os.Stdout)
			if !cmd.Flags().Changed("wait") {
				wait = interactive
			}
			if detach {
				wait = false
			}
			return runRollback(project, id, yes, wait, interactive, os.Stdin)
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "roll back without asking for confirmation")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the rollback to finish (default: on in a terminal)")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the rollback is queued")
	return cmd
}

// runRollback implements `app2it rollback [--project <slug>] [deployment-id]`.
func runRollback(project, id string, yes, wait, interactive bool, in io.Reader) error {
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

	if !yes {
		if !isTerminal(os.Stdin) {
			return fmt.Errorf("rollback needs confirmation; rerun with --yes")
		}
		plan, err := api.Rollback(ctx, slug, id, true)
		if err != nil {
			return err
		}
		fmt.Printf("Roll back %s to %s? [y/N] ", slug, describeRelease(plan.Target))
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Println("Cancelled.")
			return nil
		}
		id = plan.Target.ID // what was confirmed, even if newer releases land meanwhile
	}

	resp, err := api.Rollback(ctx, slug, id, false)
	if err != nil {
		return err
	}
	if resp.Deployment.Status == models.StatusReady { // a page, which has nothing to build
		fmt.Printf("%s is back to %s: %s\n", slug, describeRelease(resp.Target), resp.Deployment.DeployedURL)
		return nil
	}
	fmt.Printf("Rollback %s queued for %s: restoring %s\n", resp.Deployment.ID, slug, describeRelease(resp.Target))
	if resp.AutoDeployPaused {
		fmt.Println("Auto-deploy is now off, so pushes won't redeploy. Turn it back on with: app2it auto-deploy on")
	}
	if !wait {
		return nil
	}
	return watch(api, slug, resp.Deployment.ID, interactive)
}

// describeRelease names a deployment by ID, branch@commit and age.
func describeRelease(d *models.Deployment) string {
	commit := d.CommitSHA
	if len(commit) > 7 {
		commit = commit[:7]
	}
	if d.Branch != "" {
		commit = d.Branch + "@" + commit
	}
	when := d.CreatedAt
	if d.CompletedAt != nil {
		when = *d.CompletedAt
	}
	return fmt.Sprintf("%s (%s, deployed %s)", d.ID, commit, ago(when))
}
