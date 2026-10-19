package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

func newRootDirCmd() *cobra.Command {
	var project string
	var clear bool
	cmd := &cobra.Command{
		Use:   "root-dir [path]",
		Short: "Show or set the repository subdirectory the project builds from (monorepos)",
		Long: `Builds the project from a subdirectory of its repository, such as apps/web,
so several projects can share one repository. The directory must be
self-contained: its own package.json and lockfile (workspace packages from
elsewhere in the repository are not available). A push that changes nothing
under the directory does not redeploy. --clear builds from the root again.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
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
			dir := ""
			switch {
			case len(args) == 1 || clear:
				if len(args) == 1 {
					dir = args[0]
				}
				p, err := api.SetRootDir(ctx, slug, dir)
				if err != nil {
					return err
				}
				dir = p.RootDir
			default:
				info, err := api.GetProject(ctx, slug)
				if err != nil {
					return err
				}
				dir = info.RootDir
			}
			if dir == "" {
				fmt.Printf("%s builds from the repository root.\n", slug)
			} else {
				fmt.Printf("%s builds from %s/. The next deploy uses it.\n", slug, dir)
			}
			return nil
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVar(&clear, "clear", false, "build from the repository root")
	return cmd
}
