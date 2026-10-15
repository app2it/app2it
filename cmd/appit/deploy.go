package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/appit-platform/appit/pkg/models"
)

func newDeployCmd() *cobra.Command {
	var project string
	var wait, detach bool
	cmd := &cobra.Command{
		Use:   "deploy [branch | commit-sha]",
		Short: "Deploy a pushed branch or commit (use a commit SHA to roll back)",
		Long: `Deploys the given branch or commit (default: the project's default branch).
Use a commit SHA to roll back. The commit must already be pushed.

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
			return runDeploy(project, ref, wait, interactive)
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the deployment to finish (default: on in a terminal)")
	cmd.Flags().BoolVar(&detach, "detach", false, "return once the deployment is queued")
	return cmd
}

// runDeploy implements `appit deploy [--project <slug>] [ref]`.
func runDeploy(project, ref string, wait, interactive bool) error {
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
	dep, err := api.Deploy(ctx, slug, ref)
	if err != nil {
		return err
	}

	target := dep.CommitSHA[:7]
	if dep.Branch != "" {
		target = dep.Branch + "@" + target
	}
	fmt.Printf("Deployment %s queued for %s (%s)\n", dep.ID, slug, target)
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

	detachHint := fmt.Sprintf("Stopped watching; %s keeps deploying. Follow it with: appit logs -f %s", id, id)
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
		fmt.Printf("Logs: appit logs %s\n", d.ID)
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

// slugFromRemote reads the project slug from the `appit` remote URL, which
// has the form <host>/git/<slug>.git.
func slugFromRemote() string {
	out, err := exec.Command("git", "remote", "get-url", "appit").Output()
	if err != nil {
		return ""
	}
	u := strings.TrimSuffix(strings.TrimSpace(string(out)), "/")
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
