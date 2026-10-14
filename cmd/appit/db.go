package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

const dbUsage = `Usage:
  appit db create                    Provision this project's Postgres database
  appit db info [--url]              Show database details (--url prints DATABASE_URL, including the password)
  appit db destroy --confirm <slug>  Permanently delete the database and all its data

All commands take --project <slug> (default: from the "appit" git remote).
DATABASE_URL is set for your app on the next deploy. You can also enable a
database in appit.toml with:  [database] enabled = true`

// runDB implements `appit db create|info|destroy`.
func runDB(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, dbUsage)
		return fmt.Errorf("missing db command")
	}
	switch args[0] {
	case "create":
		return dbCreate(args[1:])
	case "info":
		return dbInfo(args[1:])
	case "destroy":
		return dbDestroy(args[1:])
	case "help", "-h", "--help":
		fmt.Println(dbUsage)
		return nil
	default:
		fmt.Fprintln(os.Stderr, dbUsage)
		return fmt.Errorf("unknown db command %q", args[0])
	}
}

func printDB(info *models.DatabaseInfo) {
	fmt.Printf("  Engine:   %s\n  Host:     %s:%d\n  Database: %s\n  User:     %s\n", info.Engine, info.Host, info.Port, info.DBName, info.DBUser)
	if !info.CreatedAt.IsZero() {
		fmt.Printf("  Created:  %s\n", info.CreatedAt.Local().Format(time.RFC1123))
	}
}

func dbCreate(args []string) error {
	fs := flag.NewFlagSet("db create", flag.ContinueOnError)
	project := projectFlag(fs)
	if _, err := parseInterspersed(fs, args); err != nil {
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	info, err := api.CreateDatabase(ctx, slug)
	if err != nil {
		return err
	}
	fmt.Printf("Database ready for %s:\n", slug)
	printDB(info)
	fmt.Println("\nDATABASE_URL is set for your app on the next deploy. Run `appit deploy` to redeploy now.")
	return nil
}

func dbInfo(args []string) error {
	fs := flag.NewFlagSet("db info", flag.ContinueOnError)
	project := projectFlag(fs)
	showURL := fs.Bool("url", false, "print DATABASE_URL, including the password")
	if _, err := parseInterspersed(fs, args); err != nil {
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
	info, err := api.GetDatabase(ctx, slug, *showURL)
	if err != nil {
		return err
	}
	if *showURL {
		fmt.Println(info.ConnectionURL)
		return nil
	}
	fmt.Printf("Database for %s:\n", slug)
	printDB(info)
	return nil
}

func dbDestroy(args []string) error {
	fs := flag.NewFlagSet("db destroy", flag.ContinueOnError)
	project := projectFlag(fs)
	confirm := fs.String("confirm", "", "the project slug, to confirm permanent deletion")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	slug, err := resolveProject(*project)
	if err != nil {
		return err
	}
	if *confirm != slug {
		return fmt.Errorf("this permanently deletes the database of %s and all its data; rerun with --confirm %s", slug, slug)
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := api.DestroyDatabase(ctx, slug, *confirm); err != nil {
		return err
	}
	fmt.Printf("Deleted the database of %s. DATABASE_URL is removed on the next deploy.\n", slug)
	return nil
}
