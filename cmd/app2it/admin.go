package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newAdminCmd() *cobra.Command {
	admin := &cobra.Command{
		Use:   "admin",
		Short: "Platform admin tasks: users, access, project ownership, audit log",
		Long: `Platform admin tasks. Users are named by email address or ID.

Users are never removed: disable blocks API and Git access until enable, and
delete is a soft delete that keeps the record. Every change is written to an
append-only audit log (app2it admin audit).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	var email, name string
	var isAdmin bool
	createUser := &cobra.Command{
		Use:   "create-user --email <email>",
		Short: "Create a user and print their first API token",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runCreateUser(&email, &name, &isAdmin) },
	}
	createUser.Flags().StringVar(&email, "email", "", "email address (required)")
	createUser.Flags().StringVar(&name, "name", "", "display name")
	createUser.Flags().BoolVar(&isAdmin, "admin", false, "grant admin access")
	_ = createUser.MarkFlagRequired("email")
	admin.AddCommand(createUser, newAdminUsersCmd(), newAdminUserCmd(), newAdminQuotaCmd(),
		newAdminSetDisabledCmd(true), newAdminSetDisabledCmd(false), newAdminDeleteCmd(), newAdminEraseCmd(),
		newAdminResetTokensCmd(), newAdminTokensCmd(), newAdminLinkSSOCmd(), newAdminAppsCmd(), newAdminProjectsCmd(), newAdminTransferCmd(), newAdminAllowPublicCmd(), newAdminAuditCmd(), newAdminSCIMTokenCmd(), newAdminUsagePricesCmd())
	return admin
}

// runCreateUser implements `app2it admin create-user`.
func runCreateUser(email, name *string, admin *bool) error {

	api, err := client.Resolve("")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := api.CreateUser(ctx, models.CreateUserRequest{Email: *email, Name: *name, Admin: *admin})
	if err != nil {
		return err
	}

	fmt.Printf("Created user %s (%s)\n", res.User.Email, res.User.ID)
	fmt.Println("Their API token, shown only once:")
	fmt.Println()
	fmt.Println("  " + res.Token)
	fmt.Println()
	fmt.Println("They can sign in with: app2it login --api-url " + api.BaseURL)
	return nil
}
