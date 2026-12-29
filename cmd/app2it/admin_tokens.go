package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newAdminTokensCmd() *cobra.Command {
	var attention, asJSON bool
	cmd := &cobra.Command{
		Use:   "tokens",
		Short: "List everyone's API tokens, and which never expire or go unused",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				all, err := api.ListAllTokens(ctx)
				if err != nil {
					return err
				}
				tokens := []models.AdminToken{}
				for _, t := range all {
					if !attention || len(t.Attention) > 0 {
						tokens = append(tokens, t)
					}
				}
				if asJSON {
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(tokens)
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tOWNER\tNAME\tCREATED\tLAST USED\tEXPIRES\tNEEDS ATTENTION")
				for _, t := range tokens {
					used, expires := "never", "never"
					if t.LastUsedAt != nil {
						used = ago(*t.LastUsedAt)
					}
					if t.ExpiresAt != nil {
						expires = t.ExpiresAt.Local().Format("2006-01-02 15:04")
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.UserEmail, t.Name, ago(t.CreatedAt), used, expires,
						dashIfEmpty(strings.Join(t.Attention, "; ")))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&attention, "attention", false, "only tokens that never expire or haven't been used for 90 days")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.AddCommand(&cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke one token of any user immediately",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				if err := api.RevokeAnyToken(ctx, args[0]); err != nil {
					return err
				}
				fmt.Printf("Revoked token %s.\n", args[0])
				return nil
			})
		},
	})
	return cmd
}
