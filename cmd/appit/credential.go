package main

import (
	"bufio"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/appit-platform/appit/pkg/client"
)

func newGitCredentialCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "git-credential get|store|erase",
		Short:  "Git credential helper (configured by appit init)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE:   func(_ *cobra.Command, args []string) error { return runGitCredential(args) },
	}
}

// runGitCredential implements the git credential helper protocol
// (`appit git-credential get|store|erase`), configured by `appit init`. For
// "get" it answers with the saved appit token as the password. "store" and
// "erase" are no-ops: the token lives in the appit credentials file.
func runGitCredential(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: appit git-credential get|store|erase")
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
		fmt.Fprintln(os.Stderr, "appit: not logged in; run `appit login`")
		return nil
	}
	fmt.Printf("username=appit\npassword=%s\n", api.Token)
	return nil
}
