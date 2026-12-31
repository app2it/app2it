package main

import (
	"bufio"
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

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

// newProtectCmd manages app2it sign-in for a project's app.
func newProtectCmd() *cobra.Command {
	var project string
	run := func(fn func(ctx context.Context, api *client.Client, slug string) error) error {
		slug, err := resolveProject(project)
		if err != nil {
			return err
		}
		return adminCall(func(ctx context.Context, api *client.Client) error { return fn(ctx, api, slug) })
	}
	protect := &cobra.Command{
		Use:   "protect",
		Short: "Require app2it sign-in for the app: protect | on | off | grant | revoke",
		Long: `A protected app only lets in people who sign in with app2it and have access:
project members, and the teams and users granted here. Each grant carries a role
name the app can read (default "user"). Project owners, organization owners and
platform admins change this; every project member can see whether the app is
protected.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return run(func(ctx context.Context, api *client.Client, slug string) error {
				return protectStatus(ctx, api, slug, os.Stdout)
			})
		},
	}
	addProjectFlag(protect, &project)
	protect.PersistentFlags().AddFlagSet(protect.Flags())

	protect.AddCommand(&cobra.Command{
		Use:   "on",
		Short: "Require app2it sign-in",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return run(func(ctx context.Context, api *client.Client, slug string) error {
				a, err := api.SetAppProtection(ctx, slug, true, "")
				if err == nil {
					printProtectionChange(os.Stdout, slug, a)
				}
				return err
			})
		},
	})

	var yes bool
	var reason string
	off := &cobra.Command{
		Use:   "off",
		Short: "Make the app public, or ask to where sign-in is required",
		Long: `Turns off app sign-in, so anyone with the link can use the app. Grants are kept.

Where every app must use sign-in, give a --reason. That asks a platform admin,
and the app becomes public when one approves. If you are a platform admin, it
becomes public at once. "app2it protect on" withdraws a request.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			slug, err := resolveProject(project)
			if err != nil {
				return err
			}
			api, err := loggedIn()
			if err != nil {
				return err
			}
			if ok, err := confirmPublic(slug, yes, isTerminal(os.Stdin), os.Stdin, os.Stdout); err != nil || !ok {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			a, err := api.SetAppProtection(ctx, slug, false, reason)
			if err == nil {
				printProtectionChange(os.Stdout, slug, a)
			}
			return err
		},
	}
	off.Flags().StringVar(&reason, "reason", "", "why the app should be public, where sign-in is required")
	off.Flags().BoolVar(&yes, "yes", false, "skip the confirmation")
	protect.AddCommand(off)

	for _, add := range []bool{true, false} {
		var team, user, role string
		use, short := "grant", "Let a team or user sign in to the app"
		if !add {
			use, short = "revoke", "Remove a team's or user's grant"
		}
		cmd := &cobra.Command{
			Use:   use + " (--team <slug> | --user <email|id>) [--role <role>]",
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				g, err := grantRequest(team, user, role)
				if err != nil {
					return err
				}
				return run(func(ctx context.Context, api *client.Client, slug string) error {
					a, err := api.SetAppGrant(ctx, slug, g, add)
					if err == nil {
						printAppAuth(os.Stdout, slug, a)
					}
					return err
				})
			},
		}
		cmd.Flags().StringVar(&team, "team", "", "team slug in the project's organization")
		cmd.Flags().StringVar(&user, "user", "", "user email or ID")
		cmd.Flags().StringVar(&role, "role", "", `role name the app sees (default "user")`)
		protect.AddCommand(cmd)
	}
	return protect
}

// grantRequest requires exactly one of --team and --user.
func grantRequest(team, user, role string) (client.AppGrantRequest, error) {
	if (team == "") == (user == "") {
		return client.AppGrantRequest{}, errors.New("give exactly one of --team or --user")
	}
	return client.AppGrantRequest{Team: team, User: user, Role: role}, nil
}

// confirmPublic asks before making an app public. Without a terminal it
// requires --yes.
func confirmPublic(slug string, yes, interactive bool, in io.Reader, out io.Writer) (bool, error) {
	if yes {
		return true, nil
	}
	if !interactive {
		return false, fmt.Errorf("making %s public needs confirmation; rerun with --yes", slug)
	}
	fmt.Fprintf(out, "Make %s public? Anyone with the link can use it without signing in. [y/N] ", slug)
	answer, _ := bufio.NewReader(in).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a == "y" || a == "yes" {
		return true, nil
	}
	fmt.Fprintln(out, "Cancelled.")
	return false, nil
}

// protectStatus prints the policy for owners and the status alone for
// other members, who may not read grants (403 on app-auth).
func protectStatus(ctx context.Context, api *client.Client, slug string, out io.Writer) error {
	a, err := api.GetAppAuth(ctx, slug)
	var httpErr *client.HTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusForbidden {
		p, err := api.GetProject(ctx, slug)
		if err != nil {
			return err
		}
		state := "public"
		if p.AppProtected {
			state = "protected"
		}
		fmt.Fprintf(out, "%s is %s.\nOnly project owners, organization owners and platform admins can see and change who may sign in.\n", slug, state)
		return nil
	}
	if err != nil {
		return err
	}
	printAppAuth(out, slug, a)
	return nil
}

// printProtectionChange is printAppAuth after turning sign-in on or off.
func printProtectionChange(out io.Writer, slug string, a *client.AppAuth) {
	printAppAuth(out, slug, a)
	if a.PublicRequest == "" {
		fmt.Fprintln(out, "It can take a minute or two to reach every visitor.")
	}
}

func printAppAuth(out io.Writer, slug string, a *client.AppAuth) {
	if a.Protected {
		fmt.Fprintf(out, "%s is protected: visitors must sign in with app2it.\n", slug)
	} else {
		fmt.Fprintf(out, "%s is public: anyone with the link can use it.\n", slug)
	}
	if a.PublicRequest != "" {
		fmt.Fprintf(out, "Waiting for a platform admin to make it public: %s\n", a.PublicRequest)
	}
	if !a.Available {
		fmt.Fprintln(out, "This installation cannot enforce app2it sign-in: it needs CloudFront routing and the control plane at api.<domain>.")
	}
	if len(a.Grants) == 0 {
		if a.Protected {
			fmt.Fprintln(out, "Not shared: only the project's owner and teams with access to the project can open it. Share it with: app2it protect grant --team <slug> | --user <email>")
		} else {
			fmt.Fprintln(out, "No grants.")
		}
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WHO\tROLE")
	for _, g := range a.Grants {
		who := g.Name
		if g.SubjectType == models.AppGrantTeam {
			who = "team " + g.Name
		}
		fmt.Fprintf(tw, "%s\t%s\n", who, g.Role)
	}
	_ = tw.Flush()
}
