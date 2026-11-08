package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
)

// resolveProject returns the flag value, or the slug from the `app2it` remote.
func resolveProject(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if slug := slugFromRemote(); slug != "" {
		return slug, nil
	}
	return "", fmt.Errorf("could not determine the project; pass --project or add an `app2it` git remote")
}

// loggedIn returns an API client with a token, or an error telling the user to log in.
// Inside a project, it uses the instance the project's Git remote points at.
func loggedIn() (*client.Client, error) {
	var api *client.Client
	var err error
	if instance := instanceFromRemote(); instance != "" {
		api, err = client.ResolveInstance(instance)
	} else {
		api, err = client.Resolve("")
	}
	if err != nil {
		return nil, err
	}
	if api.Token == "" {
		return nil, fmt.Errorf("not logged in; run `app2it login`")
	}
	return api, nil
}

func newDeploymentsCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "deployments",
		Short: "List recent deployments and their status",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runDeployments(project) },
	}
	addProjectFlag(cmd, &project)
	return cmd
}

// runDeployments implements `app2it deployments [--project <slug>]`.
func runDeployments(project string) error {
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
	deps, err := api.ListDeployments(ctx, slug)
	if err != nil {
		return err
	}
	if len(deps) == 0 {
		fmt.Printf("No deployments for %s yet. Push with `git push app2it main`.\n", slug)
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tTRIGGER\tTARGET\tCOMMIT\tCREATED\tDETAILS")
	for _, d := range deps {
		target := d.Target
		if target == "" {
			target = models.TargetLive
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Status, d.Trigger, target, ref(d), ago(d.CreatedAt), details(d))
	}
	tw.Flush()
	fmt.Printf("\nBuild log: app2it logs <id>\n")
	return nil
}

func newLogsCmd() *cobra.Command {
	var project, source string
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs [deployment-id]",
		Short: "Show build logs; follow live output with logs -f [deployment-id]",
		Long: `Prints a deployment's build log, or its runtime log with --source runtime.
Find IDs with "app2it deployments". With -f, follows live output of the given
deployment (default: the latest); press Ctrl-C to stop.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			if id == "" && !follow {
				return fmt.Errorf("a deployment ID is required (or use -f for the latest)")
			}
			return runLogs(project, id, source, follow)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "follow live deployment logs")
	cmd.Flags().StringVar(&source, "source", "", "log source: build, runtime, or all (default: build, or runtime with -f)")
	addProjectFlag(cmd, &project)
	return cmd
}

// runLogs prints a deployment's saved logs, or follows them live.
func runLogs(project, id, sourceFlag string, followFlag bool) error {
	follow, source := &followFlag, &sourceFlag
	if *source == "" {
		if *follow {
			*source = "runtime"
		} else {
			*source = "build"
		}
	}
	if *source != "build" && *source != "runtime" && *source != "all" {
		return fmt.Errorf("source must be build, runtime, or all")
	}
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	if *follow {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if id == "" {
			lookupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			deps, err := api.ListDeployments(lookupCtx, slug)
			cancel()
			if err != nil {
				return err
			}
			if len(deps) == 0 {
				return fmt.Errorf("no deployments for %s", slug)
			}
			id = deps[0].ID
		}
		err := api.FollowLogs(ctx, slug, id, func(event logger.Event) error {
			if *source != "all" && event.Source != *source {
				return nil
			}
			_, err := fmt.Fprint(os.Stdout, event.Message)
			return err
		}, func() { fmt.Fprintln(os.Stderr, "Earlier live output is unavailable; showing retained logs") })
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	d, err := api.GetDeployment(ctx, slug, id)
	if err != nil {
		return err
	}

	fmt.Printf("Deployment %s (%s) — %s, %s\n", d.ID, ref(d), d.Status, d.Trigger)
	if d.DeployedURL != "" {
		fmt.Printf("URL: %s\n", d.DeployedURL)
	}
	if d.ErrorMessage != "" {
		fmt.Printf("Error: %s\n", d.ErrorMessage)
	}
	fmt.Println()
	if *source == "runtime" || *source == "all" {
		token := ""
		seen := map[string]bool{}
		for {
			page, err := api.RuntimeHistory(ctx, slug, id, token)
			if err != nil {
				return err
			}
			for _, event := range page.Events {
				if _, err := fmt.Fprint(os.Stdout, event.Message); err != nil {
					return err
				}
			}
			if page.NextToken == "" {
				break
			}
			if seen[page.NextToken] {
				return fmt.Errorf("runtime history pagination did not advance")
			}
			seen[page.NextToken] = true
			token = page.NextToken
		}
		if *source == "runtime" {
			return nil
		}
	}
	if d.BuildLog == "" {
		fmt.Println("(no build output yet)")
		return nil
	}
	fmt.Print(d.BuildLog)
	if !strings.HasSuffix(d.BuildLog, "\n") {
		fmt.Println()
	}
	return nil
}

func ref(d *models.Deployment) string {
	sha := d.CommitSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	if d.Branch != "" {
		return d.Branch + "@" + sha
	}
	return sha
}

func details(d *models.Deployment) string {
	switch {
	case d.DeployedURL != "":
		return d.DeployedURL + timings(d)
	case d.ErrorMessage != "":
		msg := d.ErrorMessage
		if len(msg) > 60 {
			msg = msg[:57] + "..."
		}
		return msg
	}
	return ""
}

// timings describes the first requests to a release: cold (its first
// request anywhere) and warm (the first live request after warming).
func timings(d *models.Deployment) string {
	var parts []string
	if d.ColdResponseMS > 0 {
		parts = append(parts, fmt.Sprintf("cold %dms", d.ColdResponseMS))
	}
	if d.WarmResponseMS > 0 {
		parts = append(parts, fmt.Sprintf("warm %dms", d.WarmResponseMS))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return t.Local().Format("2006-01-02")
}
