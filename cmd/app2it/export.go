package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

func newProjectExportCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "export <slug>",
		Short: "Save a project's code, database, settings and history to a folder",
		Long: `Saves a project to a new folder: its code with every branch and tag, its
database as SQL, and its settings and deployment history. Environment variables
are listed by name, without their values. Only the project's owner (or an admin)
can export it, and each export is recorded in the audit log.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runExport(ctx, args[0], output)
		},
	}
	cmd.Flags().StringVar(&output, "output", "", "the folder to create (default: <slug>-export-<date>)")
	return cmd
}

func runExport(ctx context.Context, slug, output string) (err error) {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	if output == "" {
		output = fmt.Sprintf("%s-export-%s", slug, time.Now().Format(time.DateOnly))
	}
	project, err := api.GetProject(ctx, slug)
	if err != nil {
		return err
	}
	export, err := api.ExportProject(ctx, slug)
	if err != nil {
		return err
	}
	// Private: the database holds the app's real data.
	if err := os.Mkdir(output, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists; choose another folder with --output", output)
		}
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(output) // this run made it; never leave half an export
			err = fmt.Errorf("export failed, so %s was removed: %w", output, err)
		}
	}()

	data, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(output, "project.json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	fmt.Println("Settings and history: project.json")
	hasCode, err := exportCode(ctx, project.GitURL, output)
	if err != nil {
		return fmt.Errorf("code: %w", err)
	}
	if hasCode {
		fmt.Println("Code: code.bundle")
	} else if len(export.Deployments) > 0 {
		return errors.New("code: this project has deployments but its repository was not found; ask your administrator")
	} else {
		fmt.Println("Code: none, nothing was pushed to this project")
	}
	if export.HasDatabase {
		size, err := exportDatabase(ctx, api, slug, filepath.Join(output, "database.sql.gz"))
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		fmt.Printf("Database: database.sql.gz (%s)\n", humanBytes(size))
	}
	if err := os.WriteFile(filepath.Join(output, "README.md"), []byte(exportReadme(export, hasCode)), 0o600); err != nil {
		return err
	}
	fmt.Printf("\nExported %s to %s\n", slug, output)
	if export.HasDatabase {
		fmt.Println("It holds the app's real data, so only your user account can open it. Keep it somewhere safe.")
	}
	return nil
}

// exportCode writes every branch and tag to code.bundle. It reports false if
// the project has no commits.
func exportCode(ctx context.Context, gitURL, dir string) (bool, error) {
	u, err := url.Parse(gitURL)
	if err != nil {
		return false, fmt.Errorf("parse git url: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("locate app2it binary: %w", err)
	}
	key := fmt.Sprintf("credential.%s://%s.helper=", u.Scheme, u.Host)
	// The empty helper clears inherited ones, as `app2it init` does.
	auth := []string{"-c", key, "-c", key + fmt.Sprintf("!'%s' git-credential", strings.ReplaceAll(exe, "'", `'\''`))}
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	mirror := filepath.Join(dir, ".mirror")
	defer os.RemoveAll(mirror)
	if out, err := git(append(auth, "clone", "--quiet", "--mirror", gitURL, mirror)...); err != nil {
		// The server makes the repository at the first push.
		if strings.Contains(out, "repository '") && strings.Contains(out, "' not found") {
			return false, nil
		}
		return false, fmt.Errorf("git clone: %w: %s", err, out)
	}
	refs, err := git("-C", mirror, "for-each-ref", "--count=1")
	if err != nil {
		return false, fmt.Errorf("git for-each-ref: %w: %s", err, refs)
	}
	if refs == "" {
		return false, nil
	}
	bundle, err := filepath.Abs(filepath.Join(dir, "code.bundle"))
	if err != nil {
		return false, err
	}
	if out, err := git("-C", mirror, "bundle", "create", "--quiet", bundle, "--all"); err != nil {
		return false, fmt.Errorf("git bundle: %w: %s", err, out)
	}
	if out, err := git("-C", mirror, "bundle", "verify", "--quiet", bundle); err != nil {
		return false, fmt.Errorf("git bundle verify: %w: %s", err, out)
	}
	return true, os.Chmod(bundle, 0o600)
}

// exportDatabase downloads the database and checks that it is complete: the
// server ends the gzip data properly only if pg_dump succeeded.
func exportDatabase(ctx context.Context, api *client.Client, slug, path string) (int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if err := api.ExportDatabase(ctx, slug, f); err != nil {
		return 0, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	gz, err := gzip.NewReader(f)
	if err == nil {
		_, err = io.Copy(io.Discard, gz)
	}
	if err != nil {
		return 0, fmt.Errorf("the download is incomplete; try again: %w", err)
	}
	return size, f.Close()
}

func exportReadme(e *models.ProjectExport, hasCode bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Export of %s\n\nMade by app2it on %s.\n\n", e.Slug, e.ExportedAt.Format("January 2, 2006 at 15:04 UTC"))
	b.WriteString("- `project.json`: settings, environment variable names, jobs, access and deployment history.\n")
	if hasCode {
		b.WriteString("- `code.bundle`: every branch and tag. Open it with `git clone code.bundle " + e.Slug + "`.\n")
	}
	if e.HasDatabase {
		b.WriteString("- `database.sql.gz`: tables and data. Restore it into an empty database, with `psql` 18 or later:\n" +
			"  `gunzip -c database.sql.gz | psql -v ON_ERROR_STOP=1 \"$DATABASE_URL\"`\n")
	}
	b.WriteString("\n**Not included:** the values of environment variables, build and app logs, release bundles and the audit log.\n")
	return b.String()
}
