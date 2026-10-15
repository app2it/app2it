package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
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
	tokens.AddCommand(&cobra.Command{
		Use:   "create <name>",
		Short: "Create a token (shown once), e.g. for CI or another machine",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return tokensCreate(args[0]) },
	})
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
	fmt.Fprintln(tw, "ID\tNAME\tPREFIX\tCREATED\tLAST USED")
	for _, t := range list {
		used := "never"
		if t.LastUsedAt != nil {
			used = ago(*t.LastUsedAt)
		}
		current := ""
		if len(api.Token) >= len(t.Prefix) && api.Token[:len(t.Prefix)] == t.Prefix {
			current = " (this machine)"
		}
		fmt.Fprintf(tw, "%s\t%s%s\t%s…\t%s\t%s\n", t.ID, t.Name, current, t.Prefix, ago(t.CreatedAt), used)
	}
	return tw.Flush()
}

func tokensCreate(name string) error {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := api.CreateToken(ctx, name)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Created token %s (%s). It is shown only once:\n", res.APIToken.ID, res.APIToken.Name)
	fmt.Println(res.Token)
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
