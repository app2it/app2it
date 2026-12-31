package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/models"
)

func newPreviewCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Branch previews: list | url [branch] [--next] | rm <branch>",
		Long: `Every pushed branch other than the default one is deployed to a private
preview at https://<project>--<branch>.<domain>. Previews use the production
database. A preview is removed when its branch is deleted, after 7 days without
a push, or with "app2it preview rm".

Previews and the release awaiting "app2it promote" (--next) are private: open
them with a signed link from "app2it preview url", valid 24 hours by default.`,
	}
	addProjectFlag(cmd, &project)

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the project's branch previews",
		Args:    cobra.NoArgs,
		RunE:    func(*cobra.Command, []string) error { return previewList(project) },
	}
	var next bool
	var ttl time.Duration
	var path string
	url := &cobra.Command{
		Use:   "url [branch]",
		Short: "Print a signed link to a preview (or the release awaiting promote with --next)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			req := models.PreviewLinkRequest{Next: next, Path: path, TTLSeconds: int64(ttl / time.Second)}
			if len(args) == 1 {
				req.Branch = args[0]
			} else if !next {
				req.Branch = currentBranch()
			}
			if req.Branch == "" && !next {
				return fmt.Errorf("name a branch, or use --next for the release awaiting promote")
			}
			return previewURL(project, req)
		},
	}
	url.Flags().BoolVar(&next, "next", false, "link to the release awaiting `app2it promote`")
	url.Flags().DurationVar(&ttl, "ttl", 24*time.Hour, "how long the link works (at most 168h)")
	url.Flags().StringVar(&path, "path", "/", "page to open")
	rm := &cobra.Command{
		Use:   "rm <branch>",
		Short: "Remove a branch's preview now",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return previewRemove(project, args[0]) },
	}
	for _, c := range []*cobra.Command{list, url, rm} {
		addProjectFlag(c, &project)
		cmd.AddCommand(c)
	}
	return cmd
}

func previewList(project string) error {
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
	previews, err := api.ListPreviews(ctx, slug)
	if err != nil {
		return err
	}
	if len(previews) == 0 {
		fmt.Printf("No previews for %s. Push a branch to create one: git push app2it <branch>\n", slug)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BRANCH\tHOST\tCOMMIT\tLAST PUSH\tDATABASE\tSTATE")
	for _, p := range previews {
		state := "ready"
		switch {
		case p.RemoveRequested:
			state = "removing"
		case p.DeploymentID == "":
			state = "deploying"
		}
		commit := p.CommitSHA
		if len(commit) > 7 {
			commit = commit[:7]
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Branch, p.Host, commit, ago(p.LastPushAt), cmp.Or(p.Database, "-"), state)
	}
	tw.Flush()
	fmt.Println("\nOpen one with: app2it preview url <branch>")
	return nil
}

func previewURL(project string, req models.PreviewLinkRequest) error {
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
	link, err := api.PreviewLink(ctx, slug, req)
	if err != nil {
		return err
	}
	fmt.Println(link.URL)
	fmt.Fprintf(os.Stderr, "Anyone with this link can open it until %s.\n", link.Expires.Local().Format("Jan 2 15:04 MST"))
	return nil
}

func previewRemove(project, branch string) error {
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
	if err := api.RemovePreview(ctx, slug, branch); err != nil {
		return err
	}
	fmt.Printf("Removing the preview of %s; it stops serving within a minute.\n", branch)
	return nil
}

func newPromoteCmd() *cobra.Command {
	var project string
	var wait, detach bool
	cmd := &cobra.Command{
		Use:   "promote",
		Short: "Move live traffic to the release waiting at the next host",
		Long: `Moves live traffic to the exact revision served at <project>--next (from
"app2it deploy --no-traffic" or a deploy with verify-first on). Nothing is
rebuilt. If the release fails its first live request, the previous one is
restored.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			interactive := isTerminal(os.Stdout)
			if !cmd.Flags().Changed("wait") {
				wait = interactive
			}
			if detach {
				wait = false
			}
			slug, err := resolveProject(project)
			if err != nil {
				return err
			}
			api, err := loggedIn()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			dep, err := api.Promote(ctx, slug)
			if err != nil {
				return err
			}
			fmt.Printf("Promote %s queued for %s: moving %s live\n", dep.ID, slug, dep.SourceDeploymentID)
			if !wait {
				return nil
			}
			return watch(api, slug, dep.ID, interactive)
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the promote to finish (default: on in a terminal)")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the promote is queued")
	return cmd
}

func newVerifyFirstCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:       "verify-first [on|off]",
		Short:     "Show or set whether deploys wait at the next host for `app2it promote`",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off"},
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 && args[0] != "on" && args[0] != "off" {
				return fmt.Errorf("expected on or off, not %q", args[0])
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
			var p *models.Project
			if len(args) == 0 {
				info, err := api.GetProject(ctx, slug)
				if err != nil {
					return err
				}
				p = &info.Project
			} else if p, err = api.SetVerifyFirst(ctx, slug, args[0] == "on"); err != nil {
				return err
			}
			if p.VerifyFirst {
				fmt.Printf("Verify-first is on for %s: every deploy waits at %s--next until `app2it promote`.\n", slug, slug)
			} else {
				fmt.Printf("Verify-first is off for %s: deploys go live when they are ready.\n", slug)
			}
			return nil
		},
	}
	addProjectFlag(cmd, &project)
	return cmd
}

// currentBranch is the checked-out branch, or "" outside a git checkout.
func currentBranch() string {
	out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	if b := strings.TrimSpace(string(out)); b != "HEAD" {
		return b
	}
	return ""
}
