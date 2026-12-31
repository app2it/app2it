package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

// newMaintenanceCmd shows a holding page instead of the live app.
func newMaintenanceCmd() *cobra.Command {
	var project, reason, backAt string
	cmd := &cobra.Command{
		Use:   "maintenance",
		Short: "Show a holding page instead of the live app: maintenance | on | off",
		Long: `While maintenance is on, the app's live address answers with a holding page that
gives your reason. Previews, the private next address and scheduled jobs keep
working, and you can deploy. It stays on until you turn it off.

Anyone who opens the address sees the reason, even where the app needs sign-in.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return outageCall(project, func(ctx context.Context, api *client.Client, slug string) error {
				p, err := api.GetProject(ctx, slug)
				if err == nil {
					printService(os.Stdout, &p.Project)
				}
				return err
			})
		},
	}
	addProjectFlag(cmd, &project)
	cmd.PersistentFlags().AddFlagSet(cmd.Flags())
	on := &cobra.Command{
		Use:     "on --reason <text>",
		Short:   "Show the holding page",
		Example: `  app2it maintenance on --reason "Moving to the new price list" --back-at 30m`,
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			req := models.OutageRequest{Reason: reason}
			if backAt != "" {
				t, err := parseBackAt(backAt, time.Now())
				if err != nil {
					return err
				}
				req.BackAt = &t
			}
			return changeService(project, func(ctx context.Context, api *client.Client, slug string) (*models.Project, error) {
				return api.StartMaintenance(ctx, slug, req)
			})
		},
	}
	on.Flags().StringVar(&reason, "reason", "", "what visitors read on the holding page (required)")
	on.Flags().StringVar(&backAt, "back-at", "", "when you expect it back: 30m, 2h, 17:30 or 2027-01-05T09:00:00Z; it doesn't turn maintenance off")
	_ = on.MarkFlagRequired("reason")
	cmd.AddCommand(on, &cobra.Command{
		Use:   "off",
		Short: "Put the app back",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return changeService(project, func(ctx context.Context, api *client.Client, slug string) (*models.Project, error) {
				return api.EndMaintenance(ctx, slug)
			})
		},
	})
	return cmd
}

func newDisableCmd() *cobra.Command {
	var project, reason string
	cmd := &cobra.Command{
		Use:   "disable --reason <text>",
		Short: "Turn an app off without deleting it",
		Long: `A disabled app answers at none of its addresses, previews included. Its
scheduled jobs are skipped, and deploys, promotions, rollbacks and tasks are
refused. Its code, settings, database and history stay. "app2it enable" turns it
on again as it was.

Visitors don't see the reason; the project's members do.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return changeService(project, func(ctx context.Context, api *client.Client, slug string) (*models.Project, error) {
				return api.DisableApp(ctx, slug, reason)
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, for the project's members and the audit log (required)")
	_ = cmd.MarkFlagRequired("reason")
	addProjectFlag(cmd, &project)
	return cmd
}

func newEnableCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "enable",
		Short: "Turn a disabled app on again",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return changeService(project, func(ctx context.Context, api *client.Client, slug string) (*models.Project, error) {
				return api.EnableApp(ctx, slug)
			})
		},
	}
	addProjectFlag(cmd, &project)
	return cmd
}

// outageCall runs fn for the project, with time for its routes to change.
func outageCall(project string, fn func(ctx context.Context, api *client.Client, slug string) error) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return fn(ctx, api, slug)
}

func changeService(project string, change func(ctx context.Context, api *client.Client, slug string) (*models.Project, error)) error {
	return outageCall(project, func(ctx context.Context, api *client.Client, slug string) error {
		p, err := change(ctx, api, slug)
		if err != nil {
			return err
		}
		printService(os.Stdout, p)
		fmt.Println("It can take a minute to reach every visitor.")
		return nil
	})
}

// printService says whether visitors can use the app.
func printService(w io.Writer, p *models.Project) {
	if p.Disabled != nil {
		fmt.Fprintf(w, "%s is disabled: %s\n", p.Slug, p.Disabled.Reason)
	}
	if m := p.Maintenance; m != nil {
		fmt.Fprintf(w, "%s is in maintenance: %s\n", p.Slug, m.Reason)
		if m.BackAt != nil {
			fmt.Fprintf(w, "Visitors are told to expect it back at %s.\n", m.BackAt.Local().Format("Jan 2 15:04 MST"))
		}
	}
	if p.Disabled == nil && p.Maintenance == nil {
		fmt.Fprintf(w, "%s is in service.\n", p.Slug)
	}
}

// parseBackAt reads a duration from now, a time of day (the next one), or an
// RFC 3339 time.
func parseBackAt(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return time.Time{}, errors.New("--back-at must be in the future")
		}
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("15:04", s); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		return at, nil
	}
	return time.Time{}, fmt.Errorf("--back-at %q isn't a time; use 30m, 2h, 17:30 or 2027-01-05T09:00:00Z", s)
}
