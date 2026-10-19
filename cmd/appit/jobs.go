package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/appit-platform/appit/pkg/client"
	"github.com/appit-platform/appit/pkg/models"
)

func newJobsCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "Scheduled jobs: list | runs [job] | run <job>",
		Long: `Jobs are declared in appit.toml ([[jobs]] with name, schedule, path) and take
effect when a release goes live. At each schedule (cron, UTC) appit POSTs to
the path on the live app with an X-Appit-Job-Signature header the app should
verify with $APPIT_JOB_SECRET. See docs/users/jobs.md.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return jobsList(project) },
	}
	addProjectFlag(cmd, &project)
	list := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List the live release's jobs and when they run next", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return jobsList(project) },
	}
	runs := &cobra.Command{
		Use: "runs [job]", Short: "Show recent runs", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			job := ""
			if len(args) == 1 {
				job = args[0]
			}
			return jobRuns(project, job)
		},
	}
	run := &cobra.Command{
		Use: "run <job>", Short: "Run a job now", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return jobRun(project, args[0]) },
	}
	for _, c := range []*cobra.Command{list, runs, run} {
		addProjectFlag(c, &project)
		cmd.AddCommand(c)
	}
	return cmd
}

func jobsAPI(project string) (string, *client.Client, error) {
	slug, err := resolveProject(project)
	if err != nil {
		return "", nil, err
	}
	api, err := loggedIn()
	if err != nil {
		return "", nil, err
	}
	return slug, api, nil
}

func jobsList(project string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := c.Jobs(ctx, slug, "")
	if err != nil {
		return err
	}
	if len(info.Jobs) == 0 {
		fmt.Printf("%s has no scheduled jobs. Declare [[jobs]] in appit.toml and deploy.\n", slug)
		return nil
	}
	last := map[string]*models.JobRun{}
	for _, r := range info.Runs {
		if last[r.Job] == nil {
			last[r.Job] = r
		}
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "JOB\tSCHEDULE (UTC)\tPATH\tNEXT RUN\tLAST RUN")
	for _, j := range info.Jobs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", j.Name, j.Schedule, j.Path, j.NextRun.Local().Format("Jan 2 15:04"), runSummary(last[j.Name]))
	}
	return tw.Flush()
}

func runSummary(r *models.JobRun) string {
	switch {
	case r == nil:
		return "-"
	case r.FinishedAt == nil:
		return "running since " + ago(r.StartedAt)
	case r.Succeeded():
		return fmt.Sprintf("ok (HTTP %d) %s", r.HTTPStatus, ago(r.StartedAt))
	case r.HTTPStatus != 0:
		return fmt.Sprintf("failed (HTTP %d) %s", r.HTTPStatus, ago(r.StartedAt))
	}
	return "failed: " + r.Error
}

func jobRuns(project, job string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := c.Jobs(ctx, slug, job)
	if err != nil {
		return err
	}
	if len(info.Runs) == 0 {
		fmt.Println("No runs yet.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tJOB\tTRIGGER\tSTARTED\tDURATION\tRESULT")
	for _, r := range info.Runs {
		duration := "-"
		if r.FinishedAt != nil {
			duration = r.FinishedAt.Sub(r.StartedAt).Round(time.Millisecond).String()
		}
		result := runSummary(r)
		if r.Error != "" && r.FinishedAt != nil {
			result += ": " + r.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Job, r.Trigger, r.StartedAt.Local().Format("Jan 2 15:04:05"), duration, result)
	}
	return tw.Flush()
}

func jobRun(project, name string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	run, err := c.RunJob(ctx, slug, name)
	if err != nil {
		return err
	}
	fmt.Printf("Started %s (%s). Check the result with: appit jobs runs %s\n", name, run.ID, name)
	return nil
}
