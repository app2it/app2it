package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	var watchNewest bool
	cmd := &cobra.Command{
		Use:   "deployments",
		Short: "List recent deployments, or follow the newest with --watch",
		Long: `Lists recent deployments and their status.

With --watch, shows the newest deployment's progress until it finishes, and
exits non-zero if it failed. Run it after "git push app2it main".`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if watchNewest {
				return runWatchNewest(project, isTerminal(os.Stdout) && isTerminal(os.Stdin))
			}
			return runDeployments(project)
		},
	}
	cmd.Flags().BoolVarP(&watchNewest, "watch", "w", false, "follow the newest deployment until it finishes")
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
	fmt.Fprintln(tw, "ID\tSTATUS\tTRIGGER\tBY\tTARGET\tCOMMIT\tCREATED\tDETAILS")
	for _, d := range deps {
		target := d.Target
		if target == "" {
			target = models.TargetLive
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Status, d.Trigger, dashIfEmpty(startedBy(d)), target, ref(d), ago(d.CreatedAt), details(d))
	}
	tw.Flush()
	fmt.Printf("\nBuild log: app2it logs <id>\n")
	return nil
}

// runWatchNewest implements `app2it deployments --watch`.
func runWatchNewest(project string, interactive bool) error {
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
		return fmt.Errorf("no deployments for %s yet; push with `git push app2it main`", slug)
	}
	d := deps[0]
	if terminal(d.Status) {
		fmt.Printf("%s (%s) already finished: %s, started %s\n", d.ID, ref(d), d.Status, ago(d.CreatedAt))
		return finish(d)
	}
	fmt.Printf("Following %s (%s)\n", d.ID, ref(d))
	return watch(api, slug, d.ID, interactive)
}

func newLogsCmd() *cobra.Command {
	var project, source string
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs [deployment-id]",
		Short: "Show build logs; follow live output with logs -f [deployment-id]",
		Long: `Prints a deployment's build log, or its runtime log with --source runtime.
With no ID, uses the latest deployment; find IDs with "app2it deployments".
With -f, follows live output instead; press Ctrl-C to stop.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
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
	if id == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		deps, err := api.ListDeployments(ctx, slug)
		cancel()
		if err != nil {
			return err
		}
		if len(deps) == 0 {
			return fmt.Errorf("no deployments for %s yet; push with `git push app2it main`", slug)
		}
		id = deps[0].ID
	}
	if *follow {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err := api.FollowLogs(ctx, slug, id, func(event logger.Event) error {
			if *source != "all" && event.Source != *source {
				return nil
			}
			return printLog(os.Stdout, event)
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

	fmt.Printf("Deployment %s (%s) — %s, %s, %s\n", d.ID, ref(d), d.Status, d.Trigger, d.CreatedAt.Local().Format("2006-01-02 15:04"))
	if by := startedBy(d); by != "" {
		fmt.Printf("Started by: %s\n", by)
	}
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
				event.Source = "runtime"
				if err := printLog(os.Stdout, event); err != nil {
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
	fmt.Print(logger.LocalTimes(d.BuildLog, time.Local))
	if !strings.HasSuffix(d.BuildLog, "\n") {
		fmt.Println()
	}
	return nil
}

// printLog prints a piece of log with local times. Build output carries its
// own; a line from the app gets the date too, because those can span days.
func printLog(out io.Writer, e logger.Event) error {
	text := logger.LocalTimes(e.Message, time.Local)
	if e.Source == "runtime" {
		if !e.Time.IsZero() {
			text = e.Time.Local().Format("2006-01-02 15:04:05 ") + text
		}
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
	}
	_, err := io.WriteString(out, text)
	return err
}

// startedBy names who started d: an email address, or the ID if that user has
// none or the push came from GitHub.
func startedBy(d *models.Deployment) string {
	if d.TriggeredByEmail != "" {
		return d.TriggeredByEmail
	}
	return d.TriggeredBy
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
		return d.DeployedURL + timings(d) + taskSummary(d)
	case d.ErrorMessage != "":
		msg := d.ErrorMessage
		if len(msg) > 60 {
			msg = msg[:57] + "..."
		}
		return msg
	}
	return ""
}

// taskSummary names the deploy tasks that ran before the release went live.
func taskSummary(d *models.Deployment) string {
	var names []string
	for _, t := range d.Tasks {
		names = append(names, t.Task)
	}
	if len(names) == 0 {
		return ""
	}
	return ", ran " + strings.Join(names, ", ")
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
