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
		Short: "Manage environment variables: env list | set [--secret] [--for build|app|both] KEY=VALUE... | unset KEY...",
		Long: `Manage the project's environment variables. Changes apply on the next deploy;
run "app2it deploy" to redeploy now.

--for says where a variable goes: "build", "app" (the running app) or "both".
A new secret goes only to the app, and a new plain variable to both.`,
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
	var target string
	set := &cobra.Command{
		Use:   "set [--secret] [--for build|app|both] KEY=VALUE...",
		Short: "Set variables; --secret KEY prompts for the value (keeps it out of shell history)",
		Example: `  app2it env set API_BASE=https://example.com
  app2it env set --secret STRIPE_KEY              # asks for the value; only the app gets it
  app2it env set --secret --for build NPM_TOKEN   # only the build gets it
  app2it env set --for both STRIPE_KEY            # keeps the value, changes where it goes`,
		Args: atLeastOne("give at least one KEY=VALUE"),
		RunE: func(_ *cobra.Command, args []string) error { return envSet(project, secret, target, args) },
	}
	set.Flags().BoolVar(&secret, "secret", false, "store as secret: write-only, never shown again")
	set.Flags().StringVar(&target, "for", "", "where it goes: build, app or both (default: app for a new secret, both for a new plain variable)")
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
	fmt.Fprintln(tw, "KEY\tVALUE\tFOR")
	for _, v := range vars {
		value := v.Value
		if v.Secret {
			value = "(secret)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", v.Key, value, v.For)
	}
	tw.Flush()
}

func envSet(project string, secret bool, target string, pairs []string) error {
	switch target {
	case "", models.EnvForBuild, models.EnvForApp, models.EnvForBoth:
	default:
		return fmt.Errorf("--for %s isn't one of build, app or both", target)
	}
	var inputs []models.EnvVarInput
	for _, pair := range pairs {
		key, value, hasValue := strings.Cut(pair, "=")
		if !hasValue {
			if !secret && target != "" {
				inputs = append(inputs, models.EnvVarInput{Key: key, For: target, KeepValue: true})
				continue
			}
			var err error
			if !secret {
				return fmt.Errorf("%q is missing =VALUE (use --secret KEY to be prompted for a secret)", pair)
			}
			if value, err = promptSecret(fmt.Sprintf("Value for %s: ", key)); err != nil {
				return err
			}
		}
		inputs = append(inputs, models.EnvVarInput{Key: key, Value: value, Secret: secret, For: target})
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
	for _, in := range inputs {
		for _, v := range vars {
			if v.Key == in.Key && in.Secret && v.For != models.EnvForApp && len(in.Value) < models.MinHiddenSecret {
				fmt.Printf("\nWarning: %s is shorter than %d characters, so app2it can't hide it in build logs.\n", v.Key, models.MinHiddenSecret)
			}
		}
	}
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
