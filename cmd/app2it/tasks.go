package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newTasksCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "tasks",
		Aliases: []string{"task"},
		Short:   "Tasks: list | run <task> | runs [task] | cancel <run>",
		Long: `Tasks are declared in app2it.toml ([[tasks]] with name, trigger, path). One with
trigger = "manual" runs only when you start it here, and one with trigger =
"deploy" also runs on each new release. app2it POSTs to the path on the live app
with a signature the app should verify. See docs/users/one-off-runs.md.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return tasksList(project) },
	}
	addProjectFlag(cmd, &project)
	list := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List the live release's tasks", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return tasksList(project) },
	}
	var branch string
	var detach bool
	run := &cobra.Command{
		Use: "run <task>", Short: "Run a task now, on the live app or a preview", Args: cobra.ExactArgs(1),
		Long: `Runs a task on the live app and follows it. The exit status says whether it
succeeded. Ctrl-C stops following; the task goes on.`,
		RunE: func(_ *cobra.Command, args []string) error { return taskRun(project, args[0], branch, detach) },
	}
	run.Flags().StringVar(&branch, "branch", "", "run it on this branch's preview, which must have its own database")
	run.Flags().BoolVar(&detach, "detach", false, "start it and don't wait")
	runs := &cobra.Command{
		Use: "runs [task]", Short: "Show recent runs started by hand", Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return taskRuns(project, strings.Join(args, "")) },
	}
	cancel := &cobra.Command{
		Use: "cancel <run>", Short: "End a run's call; the app may go on if it doesn't check", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error { return taskCancel(project, args[0]) },
	}
	for _, c := range []*cobra.Command{list, run, runs, cancel} {
		addProjectFlag(c, &project)
		cmd.AddCommand(c)
	}
	return cmd
}

func tasksList(project string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := c.Tasks(ctx, slug, "")
	if err != nil {
		return err
	}
	if len(info.Tasks) == 0 {
		fmt.Printf("%s has no tasks. Declare [[tasks]] in app2it.toml and deploy.\n", slug)
		return nil
	}
	last := map[string]*models.TaskRun{}
	for _, r := range info.Latest {
		last[r.Task] = r
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tRUNS\tPATH\tLIMIT\tLAST RUN BY HAND")
	for _, t := range info.Tasks {
		when := "by hand"
		if t.Trigger == models.TaskTriggerDeploy {
			when = "on deploy"
		}
		result := "-"
		if r := last[t.Name]; r != nil {
			result = taskResult(r) + " " + ago(r.StartedAt)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.Name, when, t.Path, shortDuration(t.TimeoutSeconds), result)
	}
	return tw.Flush()
}

func shortDuration(seconds int) string {
	if seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	return (time.Duration(seconds) * time.Second).String()
}

func taskResult(r *models.TaskRun) string {
	switch {
	case r.FinishedAt == nil:
		return "running"
	case r.Error == "":
		return "ok"
	}
	return "failed: " + oneLine(r.Error)
}

func taskRuns(project, task string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := c.Tasks(ctx, slug, task)
	if err != nil {
		return err
	}
	if len(info.Runs) == 0 {
		fmt.Println("No runs yet.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tTASK\tON\tSTARTED\tBY\tDURATION\tRESULT")
	for _, r := range info.Runs {
		duration, on, by := "-", "live", r.StartedByEmail
		if r.FinishedAt != nil {
			duration = taskDuration(r)
		}
		if r.Branch != "" {
			on = r.Branch
		}
		if by == "" {
			by = r.StartedBy
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Task, on, r.StartedAt.Local().Format("Jan 2 15:04:05"), by, duration, taskResult(r))
	}
	return tw.Flush()
}

func taskDuration(r *models.TaskRun) string {
	d := r.FinishedAt.Sub(r.StartedAt)
	if d >= 10*time.Second {
		return d.Round(time.Second).String()
	}
	return d.Round(100 * time.Millisecond).String()
}

func taskCancel(project, id string) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.CancelTaskRun(ctx, slug, id); err != nil {
		return err
	}
	fmt.Printf("Cancelled %s. The app may go on working if it doesn't check for that.\n", id)
	return nil
}

func taskRun(project, name, branch string, detach bool) error {
	slug, c, err := jobsAPI(project)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	run, err := c.RunTask(startCtx, slug, name, branch)
	if err != nil {
		return err
	}
	where := slug
	if branch != "" {
		where = "the preview of " + branch
	}
	fmt.Fprintf(os.Stderr, "Running %s on %s (%s)\n", name, where, run.ID)
	if detach {
		fmt.Fprintf(os.Stderr, "Check the result with: app2it tasks runs %s\n", name)
		return nil
	}
	return followTask(ctx, os.Stdout, c, slug, run, taskPoll)
}

const taskPoll = time.Second

// followTask prints a run's answer as it arrives, until the run ends. A short
// loss of the connection, as during an upgrade of app2it, doesn't stop it.
func followTask(ctx context.Context, out io.Writer, c *client.Client, slug string, run *models.TaskRun, every time.Duration) error {
	var printed int64
	lost := time.Time{}
	endsLine := true
	for {
		if run.OutputDropped > printed {
			fmt.Fprintf(os.Stderr, "… %d bytes not shown\n", run.OutputDropped-printed)
			printed = run.OutputDropped
		}
		if at := printed - run.OutputDropped; at < int64(len(run.Output)) {
			text := run.Output[at:]
			fmt.Fprint(out, text)
			printed += int64(len(text))
			endsLine = strings.HasSuffix(text, "\n")
		}
		if run.FinishedAt != nil {
			break
		}
		select {
		case <-ctx.Done():
			fmt.Fprintf(os.Stderr, "\nStopped following. %s goes on; to end it: app2it tasks cancel %s\n", run.Task, run.ID)
			return nil
		case <-time.After(every):
		}
		getCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		next, err := c.TaskRun(getCtx, slug, run.ID)
		cancel()
		var refused *client.HTTPError
		switch {
		case err == nil:
			run, lost = next, time.Time{}
		case ctx.Err() != nil:
		case errors.As(err, &refused) && refused.Status < 500:
			return err
		case lost.IsZero():
			lost = time.Now()
		case time.Since(lost) > 3*time.Minute:
			return fmt.Errorf("lost the connection to app2it; the task may still be running: %w", err)
		}
	}
	if !endsLine {
		fmt.Fprintln(out)
	}
	if run.Error != "" {
		return fmt.Errorf("%s failed after %s: %s", run.Task, taskDuration(run), run.Error)
	}
	fmt.Fprintf(os.Stderr, "%s succeeded in %s\n", run.Task, taskDuration(run))
	return nil
}
