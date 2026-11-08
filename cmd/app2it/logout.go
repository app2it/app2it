package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
)

func newLogoutCmd() *cobra.Command {
	var keep bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign out: revoke this machine's token and remove it",
		Long: `Sign out of your app2it instance on this machine.

The CLI revokes the token it saved, so it stops working everywhere, then
removes it from the macOS Keychain, the Secret Service or credentials.json. It
remembers the instance, so app2it login signs you in to it again.

--keep-token removes the token from this machine without revoking it.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return runLogout(keep) },
	}
	cmd.Flags().BoolVar(&keep, "keep-token", false, "remove the token from this machine without revoking it")
	return cmd
}

func runLogout(keep bool) error {
	if client.Getenv("APP2IT_TOKEN") != "" {
		fmt.Println("APP2IT_TOKEN is set in your environment, and this command doesn't change it. Unset it to stop using that token.")
	}
	api, err := client.Resolve("")
	switch {
	case errors.Is(err, client.ErrNoInstance):
		fmt.Println("You're not logged in.")
		return nil
	case err != nil:
		// The token can't be read, so it can't be revoked; still remove what's saved.
		fmt.Printf("Couldn't read your saved token (%v), so it wasn't revoked.\n", err)
	case api.Token == "" || client.Getenv("APP2IT_TOKEN") != "":
	case keep:
		fmt.Println("Kept the token valid, as asked.")
	default:
		fmt.Println(revokeOwnToken(api))
	}
	if err := client.ForgetLogin(); err != nil {
		return err
	}
	if api != nil {
		fmt.Printf("Logged out of %s on this machine.\n", api.BaseURL)
	}
	return nil
}

// revokeOwnToken finds this token among the user's tokens by its visible
// prefix and revokes it, but only when exactly one token matches.
func revokeOwnToken(api *client.Client) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tokens, err := api.ListTokens(ctx)
	if err != nil {
		return fmt.Sprintf("Couldn't list your tokens (%v), so this one wasn't revoked; it may already have expired.", err)
	}
	var match []string
	for _, t := range tokens {
		if t.Prefix != "" && strings.HasPrefix(api.Token, t.Prefix) {
			match = append(match, t.ID)
		}
	}
	if len(match) != 1 {
		return "Couldn't tell which of your tokens this is, so it wasn't revoked. Revoke it with app2it tokens revoke <id>."
	}
	if err := api.RevokeToken(ctx, match[0]); err != nil {
		return fmt.Sprintf("Couldn't revoke the token (%v). Revoke it with app2it tokens revoke %s.", err, match[0])
	}
	return "Revoked the token."
}

// savedIn says where a login's token went.
func savedIn(where string) string {
	if where == "file" {
		return "Token saved in credentials.json, readable only by you."
	}
	return "Token saved in " + where + "."
}
