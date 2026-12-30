package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
)

func newLoginCmd() *cobra.Command {
	var token, apiURL string
	var useSSO, noBrowser bool
	cmd := &cobra.Command{
		Use:   "login [platform domain]",
		Short: "Sign in to your app2it instance, by single sign-on or with an API token",
		Long: `Sign in to your platform team's app2it instance and remember it.

Give the platform domain your apps use, such as apps.example.com; the CLI finds
the API at api.apps.example.com and confirms it's app2it. With no domain, it uses
the instance you logged in to before, or APP2IT_API_URL.

If the instance has single sign-on and you're at a terminal, login uses it,
unless you pass --token. Otherwise paste an API token when asked, pipe one in,
or pass --token.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 && apiURL != "" {
				return fmt.Errorf("give the instance either as a domain or with --api-url, not both")
			}
			target := apiURL
			if len(args) == 1 {
				target = args[0]
			}
			sso := useSSO
			if target == "" && !sso && strings.TrimSpace(token) == "" && stdinIsTerminal() {
				// Look the remembered instance up too, to learn whether it has single sign-on.
				current, err := client.CurrentInstance()
				if err != nil {
					return err
				}
				target = current
			}
			if target != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				inst, err := client.Discover(ctx, nil, target)
				cancel()
				if err != nil {
					return err
				}
				apiURL = inst.BaseURL
				if !sso && strings.TrimSpace(token) == "" && inst.SSOEnabled && stdinIsTerminal() {
					fmt.Printf("%s uses single sign-on; signing in with it. Pass --token to save an API token instead.\n", inst.BaseURL)
					sso = true
				}
			}
			if sso {
				return runSSOLogin(apiURL, !noBrowser)
			}
			return runLogin(&token, apiURL)
		},
	}
	cmd.Flags().StringVar(&token, "token", "", "API token (prompted for when omitted)")
	cmd.Flags().BoolVar(&useSSO, "sso", false, "sign in through your organization's single sign-on in a browser")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "with --sso: print the link instead of opening a browser")
	cmd.Flags().StringVar(&apiURL, "api-url", "", "API address, such as https://api.apps.example.com (default: APP2IT_API_URL, or the instance you logged in to)")
	return cmd
}

// runLogin implements `app2it login [--token <token>] [--api-url <url>]`.
func runLogin(token *string, apiURL string) error {
	api, err := client.Resolve(apiURL)
	if err != nil {
		return err
	}
	api.Token = strings.TrimSpace(*token)
	if api.Token == "" {
		if api.Token, err = promptSecret("Paste your app2it API token: "); err != nil {
			return err
		}
	}
	if api.Token == "" {
		return fmt.Errorf("no token provided")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	user, err := api.Me(ctx)
	if err != nil {
		return fmt.Errorf("token rejected by %s: %w", api.BaseURL, err)
	}

	where, err := client.SaveLogin(api.BaseURL, api.Token)
	if err != nil {
		return err
	}
	fmt.Printf("Logged in to %s as %s. %s\n", api.BaseURL, user.Email, savedIn(where))
	return nil
}

// stdinIsTerminal reports whether a person is typing at the prompt. A token
// piped in on stdin keeps working even when the instance has single sign-on.
var stdinIsTerminal = func() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// promptSecret reads one line from stdin, hiding input when it is a terminal.
func promptSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		if setEcho(false) == nil {
			defer func() {
				_ = setEcho(true)
				fmt.Fprintln(os.Stderr)
			}()
		}
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read token: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func setEcho(on bool) error {
	mode := "-echo"
	if on {
		mode = "echo"
	}
	cmd := exec.Command("stty", mode)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}
