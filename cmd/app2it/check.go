package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	appbuilder "github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newCheckCmd() *cobra.Command {
	var root, project string
	var offline bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "See whether this app can deploy, without deploying it",
		Long: `Reads this folder's files and says what would stop a deploy, such as a start
command app2it can't run, a missing lockfile or a missing entry file. It runs
none of your code. If you are signed in and the folder is linked to a project,
it also looks at the project's settings.

It exits non-zero if the app can't deploy. A warning doesn't change that. The
build, the app's start and the deploy checks still happen when you deploy.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return runCheck(os.Stdout, root, project, offline) },
	}
	cmd.Flags().StringVar(&root, "root", "", "monorepos: the repository subdirectory the project builds from (default: the project's setting)")
	cmd.Flags().BoolVar(&offline, "offline", false, "look only at the files")
	addProjectFlag(cmd, &project)
	return cmd
}

func runCheck(out io.Writer, root, project string, offline bool) error {
	var remote projectFacts
	if !offline {
		remote = askProject(project)
	}
	if root == "" && remote.project != nil {
		root = remote.project.RootDir
	}
	found, err := inspectFolder(root)
	if err != nil {
		return err
	}
	if remote.project != nil {
		found.addProject(remote)
	}
	found.print(out)
	if remote.note != "" {
		fmt.Fprintln(out, remote.note)
	}
	if n := len(found.Problems); n > 0 {
		return fmt.Errorf("this app can't deploy yet: %s to fix", count(n, "problem"))
	}
	fmt.Fprintln(out, "No problems found. The build, the start and the deploy checks run when you deploy.")
	return nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// findings are a preflight with what Git and the project add to it.
type findings struct{ appbuilder.Preflight }

// inspectFolder reads the app as a push would send it: from the top of the Git
// repository, or root inside it.
func inspectFolder(root string) (*findings, error) {
	top := gitOutput("rev-parse", "--show-toplevel")
	inGit := top != ""
	if !inGit {
		top = "."
	}
	clean, err := models.CleanRootDir(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(top, filepath.FromSlash(clean))
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("there is no folder %s in this repository", root)
	}
	f := &findings{appbuilder.Inspect(dir)}
	if !inGit {
		f.Warnings = append(f.Warnings, "this folder isn't a Git repository: run git init and commit before app2it init")
		return f, nil
	}
	for _, name := range f.Files {
		if gitOutput("-C", dir, "ls-files", "--", name) == "" {
			f.Warnings = append(f.Warnings, name+" isn't in Git, so a deploy doesn't have it: commit it, and check .gitignore")
		}
	}
	if gitOutput("-C", dir, "status", "--porcelain", "--untracked-files=no", "--", ".") != "" {
		f.Warnings = append(f.Warnings, "some changes aren't committed: a deploy sends only what is committed")
	}
	return f, nil
}

// projectFacts is what the server says about the folder's project.
type projectFacts struct {
	project *models.ProjectInfo
	env     []models.EnvVarView // nil when it couldn't be read
	note    string              // why something wasn't checked
}

func askProject(flag string) projectFacts {
	slug, err := resolveProject(flag)
	if err != nil {
		return projectFacts{note: "Not linked to a project yet, so only the files were checked."}
	}
	api, err := loggedIn()
	if err != nil {
		return projectFacts{note: "Only the files were checked: " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := api.GetProject(ctx, slug)
	if err != nil {
		var refused *client.HTTPError
		if errors.As(err, &refused) {
			return projectFacts{note: fmt.Sprintf("Only the files were checked: project %s: %v", slug, err)}
		}
		return projectFacts{note: "Only the files were checked: app2it didn't answer."}
	}
	facts := projectFacts{project: p}
	if facts.env, err = api.ListEnv(ctx, slug); err != nil {
		facts.env, facts.note = nil, "The project's variables weren't checked: "+err.Error()
	} else if facts.env == nil {
		facts.env = []models.EnvVarView{}
	}
	return facts
}

func (f *findings) addProject(facts projectFacts) {
	p := facts.project
	if !p.AppProtected {
		f.Warnings = append(f.Warnings, p.Slug+" is public: anyone with the link can open it, without signing in")
	}
	if f.Plan == nil || facts.env == nil {
		return
	}
	target := map[string]string{}
	for _, v := range facts.env {
		target[v.Key] = v.For
	}
	for _, name := range f.Plan.Secrets {
		switch target[name] {
		case "build", "both":
		case "":
			f.Problems = append(f.Problems, fmt.Sprintf("the build needs %s, and it isn't set. Run: app2it env set --secret --for build %s", name, name))
		default:
			f.Problems = append(f.Problems, fmt.Sprintf("the build needs %s, which is set for the running app only. Run: app2it env set --for both %s", name, name))
		}
	}
}

func (f *findings) print(out io.Writer) {
	if p := f.Plan; p != nil {
		kind := map[string]string{"nodejs": "Node.js app", "python": "Python app", "static": "Static site", "binary": "Binary"}[p.Runtime]
		details := []string{kind}
		if p.Runtime == "nodejs" || p.Runtime == "python" {
			details = append(details, "entry "+p.Entry, "runtime "+p.LambdaRuntime)
		}
		if p.PackageManager != "" {
			details = append(details, "packages with "+p.PackageManager)
		}
		if p.Database {
			details = append(details, "database")
		}
		if n := len(p.Jobs); n > 0 {
			details = append(details, count(n, "job"))
		}
		if n := len(p.Tasks); n > 0 {
			details = append(details, count(n, "task"))
		}
		fmt.Fprintln(out, strings.Join(details, ", "))
		if p.Runtime == "python" {
			f.Warnings = append(f.Warnings, "Python apps deploy only if your administrator allows AWS's preview runtimes")
		}
	}
	for _, text := range f.Problems {
		fmt.Fprintf(out, "problem: %s\n", text)
	}
	for _, text := range f.Warnings {
		fmt.Fprintf(out, "warning: %s\n", text)
	}
}
