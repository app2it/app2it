package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/appit-platform/appit/pkg/client"
	"github.com/appit-platform/appit/pkg/models"
)

func newAdminCmd() *cobra.Command {
	admin := &cobra.Command{
		Use:   "admin",
		Short: "Admin tasks: create-user --email <email> [--name] [--admin]",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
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
	admin.AddCommand(createUser)
	return admin
}

// runCreateUser implements `appit admin create-user`.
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
	fmt.Println("They can sign in with: appit login --api-url " + api.BaseURL)
	return nil
}
