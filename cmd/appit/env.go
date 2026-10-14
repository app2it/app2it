package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

const envUsage = `Usage:
  appit env list                         List variables (secret values are hidden)
  appit env set [--secret] KEY=VALUE...  Set variables
  appit env set --secret KEY             Prompt for a secret value (keeps it out of shell history)
  appit env unset KEY...                 Remove variables

All commands take --project <slug> (default: from the "appit" git remote).
Changes apply on the next deploy; run "appit deploy" to redeploy now.`

// runEnv implements `appit env list|set|unset`.
func runEnv(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, envUsage)
		return fmt.Errorf("missing env command")
	}
	switch args[0] {
	case "list", "ls":
		return envList(args[1:])
	case "set":
		return envSet(args[1:])
	case "unset", "rm":
		return envUnset(args[1:])
	case "help", "-h", "--help":
		fmt.Println(envUsage)
		return nil
	default:
		fmt.Fprintln(os.Stderr, envUsage)
		return fmt.Errorf("unknown env command %q", args[0])
	}
}

// parseInterspersed parses flags that may appear before or after positional
// arguments, returning the positional ones.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func envList(args []string) error {
	fs := flag.NewFlagSet("env list", flag.ContinueOnError)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vars, err := api.ListEnv(ctx, slug)
	if err != nil {
		return err
	}
	if len(vars) == 0 {
		fmt.Printf("No variables set for %s. Add one with: appit env set KEY=VALUE\n", slug)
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

func envSet(args []string) error {
	fs := flag.NewFlagSet("env set", flag.ContinueOnError)
	project := projectFlag(fs)
	secret := fs.Bool("secret", false, "store as secret: write-only, never shown again")
	pairs, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pairs) == 0 {
		fmt.Fprintln(os.Stderr, envUsage)
		return fmt.Errorf("give at least one KEY=VALUE")
	}

	var inputs []models.EnvVarInput
	for _, pair := range pairs {
		key, value, hasValue := strings.Cut(pair, "=")
		if !hasValue {
			if !*secret {
				return fmt.Errorf("%q is missing =VALUE (use --secret KEY to be prompted for a secret)", pair)
			}
			if value, err = promptSecret(fmt.Sprintf("Value for %s: ", key)); err != nil {
				return err
			}
		}
		inputs = append(inputs, models.EnvVarInput{Key: key, Value: value, Secret: *secret})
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
	fmt.Println("\nChanges apply on the next deploy. Run `appit deploy` to redeploy now.")
	return nil
}

func envUnset(args []string) error {
	fs := flag.NewFlagSet("env unset", flag.ContinueOnError)
	project := projectFlag(fs)
	keys, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		fmt.Fprintln(os.Stderr, envUsage)
		return fmt.Errorf("give at least one KEY")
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
	for _, key := range keys {
		if err := api.UnsetEnv(ctx, slug, key); err != nil {
			return err
		}
		fmt.Printf("Removed %s from %s.\n", key, slug)
	}
	fmt.Println("Changes apply on the next deploy. Run `appit deploy` to redeploy now.")
	return nil
}
