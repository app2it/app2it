package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/models"
)

func newTokensCmd() *cobra.Command {
	tokens := &cobra.Command{
		Use:   "tokens",
		Short: "Manage your API tokens: tokens list | create <name> | revoke <id>",
		Long: `Manage the API tokens that authenticate the CLI and git pushes. Revoke a token
as soon as it may have leaked; it stops working immediately.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	tokens.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your tokens",
		Args:    cobra.NoArgs,
		RunE:    func(*cobra.Command, []string) error { return tokensList() },
	})
	var scope models.CreateTokenRequest
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a token (shown once), e.g. for CI or another machine",
		Long: `Create a token, shown once. Limit what it can do with --project (repeat for
several), --role (viewer, builder or maintainer) and --expires (e.g. 720h).
Without --expires, most tokens last 90 days, or less if your administrator set
a shorter limit.
A scoped token works only with those projects, at most with that role, and
cannot manage tokens or anything outside projects.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			scope.Name = args[0]
			return tokensCreate(scope)
		},
	}
	addScopeFlags(create, &scope)
	tokens.AddCommand(create)
	tokens.AddCommand(&cobra.Command{
		Use:     "revoke <id>",
		Aliases: []string{"rm"},
		Short:   "Revoke a token immediately",
		Args:    cobra.ExactArgs(1),
		RunE:    func(_ *cobra.Command, args []string) error { return tokensRevoke(args[0]) },
	})
	return tokens
}

func tokensList() error {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	list, err := api.ListTokens(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tPREFIX\tCREATED\tLAST USED\tEXPIRES")
	for _, t := range list {
		used := "never"
		if t.LastUsedAt != nil {
			used = ago(*t.LastUsedAt)
		}
		current := ""
		if len(api.Token) >= len(t.Prefix) && api.Token[:len(t.Prefix)] == t.Prefix {
			current = " (this machine)"
		}
		expires := "never"
		if t.ExpiresAt != nil {
			expires = t.ExpiresAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s%s\t%s…\t%s\t%s\t%s\n", t.ID, t.Name, current, t.Prefix, ago(t.CreatedAt), used, expires)
	}
	return tw.Flush()
}

// addScopeFlags registers --project, --role and --expires.
func addScopeFlags(cmd *cobra.Command, req *models.CreateTokenRequest) {
	cmd.Flags().StringArrayVar(&req.Projects, "project", nil, "limit the token to this project (repeat for several)")
	cmd.Flags().StringVar(&req.Role, "role", "", "most the token may do: viewer, builder or maintainer")
	cmd.Flags().StringVar(&req.ExpiresIn, "expires", "", "lifetime, e.g. 720h, or never (default: the installation's, usually 90 days)")
}

func printNewToken(res *models.CreateTokenResponse) {
	expires := "It never expires, so revoke it when it's no longer needed."
	if at := res.APIToken.ExpiresAt; at != nil {
		expires = "It expires on " + at.Local().Format("January 2, 2006 at 15:04") + "."
	}
	// The token comes last, on stdout, so scripts can read it.
	fmt.Fprintf(os.Stderr, "Created token %s (%s). %s It is shown only once:\n", res.APIToken.ID, res.APIToken.Name, expires)
	fmt.Println(res.Token)
}

func tokensCreate(req models.CreateTokenRequest) error {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := api.CreateScopedToken(ctx, req)
	if err != nil {
		return err
	}
	printNewToken(res)
	return nil
}

func tokensRevoke(id string) error {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := api.RevokeToken(ctx, id); err != nil {
		return err
	}
	fmt.Printf("Revoked token %s.\n", id)
	return nil
}
