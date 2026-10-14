package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/appit-platform/appit/pkg/client"
	"github.com/appit-platform/appit/pkg/models"
)

// projectFlag registers --project, defaulting to $APPIT_PROJECT.
func projectFlag(fs *flag.FlagSet) *string {
	return fs.String("project", os.Getenv("APPIT_PROJECT"), "project slug (default: from the `appit` git remote)")
}

// resolveProject returns the flag value, or the slug from the `appit` remote.
func resolveProject(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if slug := slugFromRemote(); slug != "" {
		return slug, nil
	}
	return "", fmt.Errorf("could not determine the project; pass --project or add an `appit` git remote")
}

// loggedIn returns an API client with a token, or an error telling the user to log in.
func loggedIn() (*client.Client, error) {
	api, err := client.Resolve("")
	if err != nil {
		return nil, err
	}
	if api.Token == "" {
		return nil, fmt.Errorf("not logged in; run `appit login`")
	}
	return api, nil
}

// runDeployments implements `appit deployments [--project <slug>]`.
func runDeployments(args []string) error {
	fs := flag.NewFlagSet("deployments", flag.ContinueOnError)
	project := projectFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	slug, err := resolveProject(*project)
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
		fmt.Printf("No deployments for %s yet. Push with `git push appit main`.\n", slug)
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tTRIGGER\tCOMMIT\tCREATED\tDETAILS")
	for _, d := range deps {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Status, d.Trigger, ref(d), ago(d.CreatedAt), details(d))
	}
	tw.Flush()
	fmt.Printf("\nBuild log: appit logs <id>\n")
	return nil
}

// runLogs implements `appit logs <deployment-id> [--project <slug>]`, which
// prints a deployment's saved build log.
func runLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	project := projectFlag(fs)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: appit logs [--project <slug>] <deployment-id>")
		fmt.Fprintln(fs.Output(), "\nPrints the build log of a deployment. Find IDs with `appit deployments`.")
	}
	// Accept flags before or after the ID.
	var id string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		if id != "" {
			fs.Usage()
			return fmt.Errorf("expected one deployment ID")
		}
		id, args = fs.Arg(0), fs.Args()[1:]
	}
	if id == "" {
		fs.Usage()
		return fmt.Errorf("a deployment ID is required")
	}
	slug, err := resolveProject(*project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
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
		return d.DeployedURL
	case d.ErrorMessage != "":
		msg := d.ErrorMessage
		if len(msg) > 60 {
			msg = msg[:57] + "..."
		}
		return msg
	}
	return ""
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
