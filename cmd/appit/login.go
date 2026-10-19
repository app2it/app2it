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

	"github.com/appit-platform/appit/pkg/client"
)

func newLoginCmd() *cobra.Command {
	var token, apiURL string
	var useSSO, noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in: --sso through your identity provider, or save an API token (--token, or paste when prompted)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if useSSO {
				return runSSOLogin(apiURL, !noBrowser)
			}
			return runLogin(&token, apiURL)
		},
	}
	cmd.Flags().StringVar(&token, "token", "", "API token (prompted for when omitted)")
	cmd.Flags().BoolVar(&useSSO, "sso", false, "sign in through your organization's single sign-on in a browser")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "with --sso: print the link instead of opening a browser")
	cmd.Flags().StringVar(&apiURL, "api-url", "", "control plane URL (default: APPIT_API_URL, saved value, or "+client.DefaultAPIURL+")")
	return cmd
}

// runLogin implements `appit login [--token <token>] [--api-url <url>]`.
func runLogin(token *string, apiURL string) error {
	api, err := client.Resolve(apiURL)
	if err != nil {
		return err
	}
	api.Token = strings.TrimSpace(*token)
	if api.Token == "" {
		if api.Token, err = promptSecret("Paste your appit API token: "); err != nil {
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

	path, err := client.DefaultCredentialsPath()
	if err != nil {
		return err
	}
	if err := client.SaveCredentials(path, client.Credentials{APIURL: api.BaseURL, Token: api.Token}); err != nil {
		return err
	}
	fmt.Printf("Logged in to %s as %s\n", api.BaseURL, user.Email)
	return nil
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
