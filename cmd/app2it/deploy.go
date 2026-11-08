package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/app2it/app2it/pkg/models"
)

func newDeployCmd() *cobra.Command {
	var project string
	var wait, detach, noTraffic, overrideChecks bool
	var reason string
	cmd := &cobra.Command{
		Use:   "deploy [branch | commit-sha]",
		Short: "Deploy a pushed branch or commit",
		Long: `Deploys the given branch or commit (default: the project's default branch).
The commit must already be pushed. To undo a release without rebuilding, use
"app2it rollback".

With --no-traffic (or "app2it verify-first on"), the release is served only at
the private <project>--next host; try it with a link from
"app2it preview url --next", then move live traffic to it with "app2it promote".

In a terminal, deploy shows progress until the deployment is live (press q to
detach; it keeps running). Elsewhere it returns once the deployment is queued;
pass --wait to stream progress and exit non-zero if the deployment fails.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}
			interactive := isTerminal(os.Stdout)
			if !cmd.Flags().Changed("wait") {
				wait = interactive
			}
			if detach {
				wait = false
			}
			if overrideChecks {
				if ref == "" || reason == "" {
					return fmt.Errorf("--override-checks needs a deployment ID and --reason")
				}
				return runOverrideChecks(project, ref, reason)
			}
			return runDeploy(project, ref, noTraffic, wait, interactive)
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the deployment to finish (default: on in a terminal)")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the deployment is queued")
	cmd.Flags().BoolVar(&overrideChecks, "override-checks", false, "platform admins: run the deployment with this ID past its failed checks (needs --reason)")
	cmd.Flags().StringVar(&reason, "reason", "", "why the checks are being overridden; recorded in the audit log")
	cmd.Flags().BoolVar(&noTraffic, "no-traffic", false, "serve the release only at the private next host until `app2it promote`")
	return cmd
}

// runOverrideChecks implements `app2it deploy <id> --override-checks --reason`.
func runOverrideChecks(project, id, reason string) error {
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
	dep, err := api.OverrideChecks(ctx, slug, id, reason)
	if err != nil {
		return err
	}
	fmt.Printf("Queued %s past the failed checks of %s. This is recorded in the audit log.\n", dep.ID, id)
	return nil
}

// runDeploy implements `app2it deploy [--project <slug>] [ref]`.
func runDeploy(project, ref string, noTraffic, wait, interactive bool) error {
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}

	if looksLikeSHA(ref) && len(ref) < 40 {
		// The control plane needs a full SHA, so expand abbreviations locally.
		// If git can't, the ref is passed through as a branch name.
		out, err := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}").Output()
		if err == nil {
			ref = strings.TrimSpace(string(out))
		}
	}

	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dep, err := api.Deploy(ctx, slug, ref, noTraffic)
	if err != nil {
		return err
	}

	target := dep.CommitSHA[:7]
	if dep.Branch != "" {
		target = dep.Branch + "@" + target
	}
	fmt.Printf("Deployment %s queued for %s (%s)\n", dep.ID, slug, target)
	if dep.Target == models.TargetNext {
		fmt.Printf("It will wait at %s--next for review. Open it with `app2it preview url --next`, then run `app2it promote`.\n", slug)
		fmt.Println("Note: it uses the production database; keep migrations backward compatible.")
	}
	if !wait {
		return nil
	}
	return watch(api, slug, dep.ID, interactive)
}

// watch shows a deployment's progress until it finishes, returning an error
// if it fails. Interrupting stops watching; the deployment keeps running.
func watch(api deploymentAPI, slug, id string, interactive bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	events := make(chan progressEvent, 64)
	go watchDeployment(ctx, api, slug, id, events)

	detachHint := fmt.Sprintf("Stopped watching; %s keeps deploying. Follow it with: app2it logs -f %s", id, id)
	if !interactive {
		final, err := followPlain(events, os.Stdout)
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, detachHint)
			return nil
		}
		if err != nil {
			return err
		}
		return finish(final)
	}

	result, err := tea.NewProgram(newProgressModel(slug, id, events), tea.WithContext(ctx)).Run()
	m, _ := result.(progressModel)
	if m.detached || errors.Is(err, tea.ErrProgramKilled) || ctx.Err() != nil {
		fmt.Println(detachHint)
		return nil
	}
	if err != nil {
		return err
	}
	if m.err != nil {
		return m.err
	}
	if m.dep == nil {
		return fmt.Errorf("deployment %s ended without a status", id)
	}
	return finish(m.dep)
}

// finish prints the deployment's result and returns its error, if any.
func finish(d *models.Deployment) error {
	if err := deployOutcome(d); err != nil {
		fmt.Printf("Logs: app2it logs %s\n", d.ID)
		return err
	}
	if d.DeployedURL != "" {
		fmt.Printf("Live at %s\n", d.DeployedURL)
	} else {
		fmt.Println("Built (no deployer configured).")
	}
	return nil
}

// isTerminal reports whether f is an interactive terminal.
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// remoteURL reads the `app2it` remote, or the earlier `appit` one.
func remoteURL() string {
	out, err := exec.Command("git", "remote", "get-url", "app2it").Output()
	if err != nil {
		// A repository set up under the product's earlier name.
		if out, err = exec.Command("git", "remote", "get-url", "appit").Output(); err != nil {
			return ""
		}
	}
	return strings.TrimSuffix(strings.TrimSpace(string(out)), "/")
}

// instanceFromRemote is the API origin of the project's instance, from its
// remote's https://<api host>/git/<slug>.git address, or "" outside a project.
func instanceFromRemote() string {
	u, err := url.Parse(remoteURL())
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || !strings.HasPrefix(u.Path, "/git/") {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// slugFromRemote reads the project slug from the `app2it` remote URL, which
// has the form <host>/git/<slug>.git.
func slugFromRemote() string {
	u := remoteURL()
	if u == "" {
		return ""
	}
	i := strings.LastIndex(u, "/")
	return strings.TrimSuffix(u[i+1:], ".git")
}

func looksLikeSHA(s string) bool {
	if len(s) < 4 || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
