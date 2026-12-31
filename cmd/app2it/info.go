package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/internal/version"
	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newInfoCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show your instance, your sign-in, and this folder's project",
		Long: `Shows which app2it instance you're using, who you're signed in as and until
when, and the project this folder deploys to, with its latest deployment.

It changes nothing, and exits non-zero if you aren't signed in.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return runInfo(os.Stdout, project) },
	}
	addProjectFlag(cmd, &project)
	return cmd
}

// runInfo implements `app2it info`. It prints what it knows before returning
// an error, so a signed-out user still sees the instance and project.
func runInfo(out io.Writer, project string) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	defer tw.Flush()
	row := func(name, format string, args ...any) {
		fmt.Fprintf(tw, "%s:\t%s\n", name, fmt.Sprintf(format, args...))
	}
	row("CLI", "%s", version.String())

	instance, err := infoInstance()
	if err != nil {
		return err
	}
	if instance == "" {
		row("Instance", "none")
	} else {
		row("Instance", "%s", instance)
	}

	slug, projectText := project, project
	if slug == "" {
		if slug = slugFromRemote(); slug != "" {
			projectText = slug + " (from this folder's Git remote)"
		} else {
			projectText = "none (this folder isn't linked to one; `app2it init` creates one)"
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	api, err := loggedIn()
	var user *models.User
	if err == nil {
		user, err = api.Me(ctx)
	}
	if err != nil {
		var refused *client.HTTPError
		if api == nil || (errors.As(err, &refused) && refused.Status == http.StatusUnauthorized) {
			row("Signed in", "no")
		} else {
			row("Signed in", "unknown")
		}
		row("Project", "%s", projectText)
		return err
	}
	row("Signed in", "%s%s", user.Email, signInDetails(ctx, api))

	if slug == "" {
		row("Project", "%s", projectText)
		return nil
	}
	p, err := api.GetProject(ctx, slug)
	var missing *client.HTTPError
	if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
		row("Project", "%s: not found, or you don't have access", slug)
		return nil
	}
	row("Project", "%s", projectText)
	if err != nil {
		return err
	}
	if p.Role != "" {
		row("Your role", "%s", p.Role)
	}
	switch {
	case p.LiveURL == "":
		row("URL", "not live yet")
	case p.AppProtected:
		row("URL", "%s (sign-in required)", p.LiveURL)
	default:
		row("URL", "%s (public)", p.LiveURL)
	}
	if p.Disabled != nil {
		row("Service", "disabled: %s", p.Disabled.Reason)
	}
	if p.Maintenance != nil {
		row("Service", "in maintenance: %s", p.Maintenance.Reason)
	}
	if d := p.Latest; d != nil {
		target := ""
		if d.Target != "" && d.Target != models.TargetLive {
			target = ", " + d.Target
		}
		row("Latest deploy", "%s, %s%s, %s", d.Status, ref(&models.Deployment{CommitSHA: d.CommitSHA, Branch: d.Branch}), target, ago(d.CreatedAt))
	} else {
		row("Latest deploy", "none yet; push with `git push app2it main`")
	}
	return nil
}

// infoInstance is the instance commands use in this folder, as loggedIn picks
// it: APP2IT_API_URL, the project's Git remote, or the last login.
func infoInstance() (string, error) {
	if client.Getenv("APP2IT_API_URL") == "" {
		if instance := instanceFromRemote(); instance != "" {
			return instance, nil
		}
	}
	return client.CurrentInstance()
}

// signInDetails says when the token stops working and whether it came from the
// environment. A project-limited token can't look up its own expiry.
func signInDetails(ctx context.Context, api *client.Client) string {
	var parts []string
	if tokens, err := api.ListTokens(ctx); err == nil {
		if t := ownToken(api, tokens); t != nil {
			if t.ExpiresAt == nil {
				parts = append(parts, "doesn't expire")
			} else {
				parts = append(parts, "until "+t.ExpiresAt.Local().Format("Mon Jan 2 15:04"))
			}
		}
	}
	if client.Getenv("APP2IT_TOKEN") != "" {
		parts = append(parts, "token from APP2IT_TOKEN")
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// ownToken finds the client's token among the user's tokens by its visible
// prefix, or returns nil unless exactly one matches.
func ownToken(api *client.Client, tokens []models.APIToken) *models.APIToken {
	var match *models.APIToken
	for i, t := range tokens {
		if t.Prefix == "" || !strings.HasPrefix(api.Token, t.Prefix) {
			continue
		}
		if match != nil {
			return nil
		}
		match = &tokens[i]
	}
	return match
}
