package main

import (
	"bufio"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
)

func newGitCredentialCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "git-credential get|store|erase",
		Short:  "Git credential helper (configured by app2it init)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE:   func(_ *cobra.Command, args []string) error { return runGitCredential(args) },
	}
}

// runGitCredential implements the git credential helper protocol
// (`app2it git-credential get|store|erase`), configured by `app2it init`. For
// "get" it answers with the saved app2it token as the password. "store" and
// "erase" are no-ops: the token lives in the app2it credentials file.
func runGitCredential(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: app2it git-credential get|store|erase")
	}
	// Git sends the request attributes on stdin; drain them even when unused.
	_, _ = io.Copy(io.Discard, bufio.NewReader(os.Stdin))
	if args[0] != "get" {
		return nil
	}

	api, err := client.Resolve("")
	if err != nil {
		return err
	}
	if api.Token == "" {
		// Print nothing so git falls back to prompting, with a hint on stderr.
		fmt.Fprintln(os.Stderr, "app2it: not logged in; run `app2it login`")
		return nil
	}
	fmt.Printf("username=app2it\npassword=%s\n", api.Token)
	return nil
}
