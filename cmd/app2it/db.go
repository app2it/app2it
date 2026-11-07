package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newDBCmd() *cobra.Command {
	var project string
	db := &cobra.Command{
		Use:   "db",
		Short: "Manage the project's Postgres database: db create | info [--url] | destroy --confirm <slug>",
		Long: `Manage the project's Postgres database. DATABASE_URL is set for your app on
the next deploy. You can also enable a database in app2it.toml with:
  [database]
  enabled = true`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	db.PersistentFlags().StringVar(&project, "project", client.Getenv("APP2IT_PROJECT"), "project slug (default: from the \"app2it\" git remote)")

	db.AddCommand(&cobra.Command{
		Use:   "create",
		Short: "Provision this project's Postgres database",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return dbCreate(project) },
	})
	var showURL bool
	info := &cobra.Command{
		Use:   "info",
		Short: "Show database details (--url prints DATABASE_URL, including the password)",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return dbInfo(project, showURL) },
	}
	info.Flags().BoolVar(&showURL, "url", false, "print DATABASE_URL, including the password")
	db.AddCommand(info)
	var confirm string
	destroy := &cobra.Command{
		Use:   "destroy --confirm <slug>",
		Short: "Permanently delete the database and all its data",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return dbDestroy(project, confirm) },
	}
	destroy.Flags().StringVar(&confirm, "confirm", "", "the project slug, to confirm permanent deletion")
	db.AddCommand(destroy)
	return db
}

func printDB(info *models.DatabaseInfo) {
	fmt.Printf("  Engine:   %s\n  Host:     %s:%d\n  Database: %s\n  User:     %s\n", info.Engine, info.Host, info.Port, info.DBName, info.DBUser)
	if !info.CreatedAt.IsZero() {
		fmt.Printf("  Created:  %s\n", info.CreatedAt.Local().Format(time.RFC1123))
	}
	if s := info.Stats; s != nil {
		limit := "no limit"
		if s.ConnectionLimit >= 0 {
			limit = fmt.Sprintf("limit %d", s.ConnectionLimit)
		}
		fmt.Printf("  Size:     %s in %d tables\n  Connections: %d open (%s)\n", humanBytes(s.SizeBytes), s.Tables, s.Connections, limit)
		for _, t := range s.Largest {
			fmt.Printf("    %-32s %10s  ~%d rows\n", t.Name, humanBytes(t.SizeBytes), t.Rows)
		}
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func dbCreate(project string) error {
	slug, err := resolveProject(project)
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
	fmt.Println("\nDATABASE_URL is set for your app on the next deploy. Run `app2it deploy` to redeploy now.")
	return nil
}

func dbInfo(project string, showURL bool) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := api.GetDatabase(ctx, slug, showURL)
	if err != nil {
		return err
	}
	if showURL {
		fmt.Println(info.ConnectionURL)
		return nil
	}
	fmt.Printf("Database for %s:\n", slug)
	printDB(info)
	return nil
}

func dbDestroy(project, confirm string) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	if confirm != slug {
		return fmt.Errorf("this permanently deletes the database of %s and all its data; rerun with --confirm %s", slug, slug)
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := api.DestroyDatabase(ctx, slug, confirm); err != nil {
		return err
	}
	fmt.Printf("Deleted the database of %s. DATABASE_URL is removed on the next deploy.\n", slug)
	return nil
}
