package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/appit-platform/appit/pkg/client"
	"github.com/appit-platform/appit/pkg/models"
)

// runAdmin implements `appit admin <subcommand>`.
func runAdmin(args []string) error {
	if len(args) == 0 || args[0] != "create-user" {
		fmt.Fprintln(os.Stderr, "Usage: appit admin create-user --email <email> [--name <name>] [--admin]")
		return fmt.Errorf("unknown admin command")
	}

	fs := flag.NewFlagSet("admin create-user", flag.ContinueOnError)
	email := fs.String("email", "", "email address (required)")
	name := fs.String("name", "", "display name")
	admin := fs.Bool("admin", false, "grant admin access")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *email == "" {
		fs.Usage()
		return fmt.Errorf("--email is required")
	}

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
