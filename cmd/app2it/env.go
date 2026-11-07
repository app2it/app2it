package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newEnvCmd() *cobra.Command {
	var project string
	env := &cobra.Command{
		Use:   "env",
		Short: "Manage environment variables: env list | set [--secret] KEY=VALUE... | unset KEY...",
		Long: `Manage the project's environment variables. Changes apply on the next deploy;
run "app2it deploy" to redeploy now.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	env.PersistentFlags().StringVar(&project, "project", client.Getenv("APP2IT_PROJECT"), "project slug (default: from the \"app2it\" git remote)")

	env.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List variables (secret values are hidden)",
		Args:    cobra.NoArgs,
		RunE:    func(*cobra.Command, []string) error { return envList(project) },
	})
	var secret bool
	set := &cobra.Command{
		Use:   "set [--secret] KEY=VALUE...",
		Short: "Set variables; --secret KEY prompts for the value (keeps it out of shell history)",
		Args:  atLeastOne("give at least one KEY=VALUE"),
		RunE:  func(_ *cobra.Command, args []string) error { return envSet(project, secret, args) },
	}
	set.Flags().BoolVar(&secret, "secret", false, "store as secret: write-only, never shown again")
	env.AddCommand(set)
	env.AddCommand(&cobra.Command{
		Use:     "unset KEY...",
		Aliases: []string{"rm"},
		Short:   "Remove variables",
		Args:    atLeastOne("give at least one KEY"),
		RunE:    func(_ *cobra.Command, args []string) error { return envUnset(project, args) },
	})
	return env
}

// atLeastOne requires positional arguments, explaining what is missing.
func atLeastOne(message string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) == 0 {
			return errors.New(message)
		}
		return nil
	}
}

func envList(project string) error {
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
	vars, err := api.ListEnv(ctx, slug)
	if err != nil {
		return err
	}
	if len(vars) == 0 {
		fmt.Printf("No variables set for %s. Add one with: app2it env set KEY=VALUE\n", slug)
		return nil
	}
	printEnv(vars)
	return nil
}

func printEnv(vars []models.EnvVarView) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tVALUE")
	for _, v := range vars {
		value := v.Value
		if v.Secret {
			value = "(secret)"
		}
		fmt.Fprintf(tw, "%s\t%s\n", v.Key, value)
	}
	tw.Flush()
}

func envSet(project string, secret bool, pairs []string) error {
	var inputs []models.EnvVarInput
	for _, pair := range pairs {
		key, value, hasValue := strings.Cut(pair, "=")
		if !hasValue {
			var err error
			if !secret {
				return fmt.Errorf("%q is missing =VALUE (use --secret KEY to be prompted for a secret)", pair)
			}
			if value, err = promptSecret(fmt.Sprintf("Value for %s: ", key)); err != nil {
				return err
			}
		}
		inputs = append(inputs, models.EnvVarInput{Key: key, Value: value, Secret: secret})
	}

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
	vars, err := api.SetEnv(ctx, slug, inputs)
	if err != nil {
		return err
	}
	keys := make([]string, len(inputs))
	for i, in := range inputs {
		keys[i] = in.Key
	}
	fmt.Printf("Set %s on %s.\n\n", strings.Join(keys, ", "), slug)
	printEnv(vars)
	fmt.Println("\nChanges apply on the next deploy. Run `app2it deploy` to redeploy now.")
	return nil
}

func envUnset(project string, keys []string) error {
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
	for _, key := range keys {
		if err := api.UnsetEnv(ctx, slug, key); err != nil {
			return err
		}
		fmt.Printf("Removed %s from %s.\n", key, slug)
	}
	fmt.Println("Changes apply on the next deploy. Run `app2it deploy` to redeploy now.")
	return nil
}
