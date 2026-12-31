package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
)

func newPublishCmd() *cobra.Command {
	var name string
	var opts client.PublishOptions
	cmd := &cobra.Command{
		Use:   "publish <file.html>",
		Short: "Put one HTML file online, or update it",
		Long: fmt.Sprintf(`Publishes a single HTML file of up to %d MB at its own address, without Git or
a build. Put its styles, scripts and images inside the file.

The page is named after the file, or after the folder for index.html, and its
address ends in "-pg": report.html is at report-pg.<your domain>. Publish again
with the same name to update it; "app2it rollback --project report-pg" puts the
previous version back.

A new page can be opened only by you, until you share it with "app2it protect
grant". With --public anyone with the link can open it; where every app must
use sign-in, add a --reason, and it becomes public when a platform admin
approves.`, pages.MaxBytes/1_000_000),
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runPublish(args[0], name, opts, os.Stdout)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the page's name, used in its address (default: from the file name)")
	cmd.Flags().StringVar(&opts.Org, "org", "", "organization slug for a new page (default: your default organization)")
	cmd.Flags().BoolVar(&opts.Public, "public", false, "let anyone with the link open a new page")
	cmd.Flags().StringVar(&opts.Reason, "reason", "", "why the page should be public, where sign-in is required")
	return cmd
}

func runPublish(file, name string, opts client.PublishOptions, out io.Writer) error {
	if opts.Reason != "" && !opts.Public {
		return errors.New("--reason is for --public")
	}
	html, err := readPage(file)
	if err != nil {
		return err
	}
	if name == "" {
		if name, err = pageName(file); err != nil {
			return err
		}
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	if files := pages.LocalFiles(html); len(files) > 0 {
		fmt.Fprintf(out, "Warning: this page uses files that aren't included: %s\nPut them inside the HTML file, or use full web addresses.\n\n", strings.Join(files, ", "))
	}
	ctx := context.Background()
	resp, err := api.Publish(ctx, name, html, opts)
	if err != nil {
		return err
	}
	for _, c := range resp.Deployment.Checks {
		if c.Result == models.CheckFailed || c.Result == models.CheckNotRun {
			fmt.Fprintf(out, "Warning (%s): %s\n", c.Check, c.Message)
		}
	}
	if !resp.Created {
		fmt.Fprintf(out, "Updated %s (version %d)\n", resp.URL, resp.Version)
		return nil
	}
	fmt.Fprintf(out, "Published %s\n", resp.URL)
	fmt.Fprintln(out, "Waiting up to a minute until the new address works everywhere. The page is saved, so you can press Ctrl+C.")
	if !waitForPage(ctx, resp.URL, time.Minute, 300*time.Millisecond) {
		fmt.Fprintln(out, "The address is still reaching all of CloudFront, so it can say \"Application not found\" for another minute.")
	}
	slug := resp.Project.Slug
	switch {
	case !resp.Project.AppProtected:
		fmt.Fprintln(out, "\nAnyone with the link can open it.")
	default:
		fmt.Fprintln(out, "\nOnly you can open it. To share it:")
		fmt.Fprintf(out, "  with a person or team:   app2it protect grant --project %s --user <email> | --team <slug>\n", slug)
		if resp.Project.PublicRequest != "" {
			fmt.Fprintln(out, "It becomes public when a platform admin approves your request.")
		} else {
			fmt.Fprintf(out, "  with anyone:             app2it protect off --project %s --reason <text>\n", slug)
		}
	}
	return nil
}

// readPage reads a page and refuses a wrong file before anything is uploaded.
// The server checks it again.
func readPage(file string) ([]byte, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a file; give one HTML file, such as index.html", file)
	}
	if over := pages.TooLarge(info.Size()); over != "" {
		return nil, fmt.Errorf("%s %s", file, over)
	}
	html, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if err := pages.Validate(html); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return html, nil
}

// pageName is the file's name without its extension, or its folder's name for index.html.
func pageName(file string) (string, error) {
	path, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if strings.EqualFold(base, "index") {
		base = filepath.Base(filepath.Dir(path))
	}
	name := models.DeriveSlug(base)
	if len(name) > models.MaxPageName {
		name = strings.TrimRight(name[:models.MaxPageName], "-")
	}
	if name == "" {
		return "", fmt.Errorf("%s doesn't give a usable name; choose one with --name", file)
	}
	return name, nil
}

// pageAnswers is how many good answers in a row show that a new address works.
// CloudFront's servers learn it one by one, so for a while some requests find
// the page and others get a 404.
const pageAnswers = 10

// waitForPage waits until a new address keeps leading to the page or to its
// sign-in. Each request opens a new connection, to reach other servers.
func waitForPage(ctx context.Context, url string, limit, every time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, ForceAttemptHTTP2: true}
	for good := 0; ; {
		if req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil); err == nil {
			// RoundTrip doesn't follow the redirect to sign-in.
			resp, err := transport.RoundTrip(req)
			if err == nil {
				resp.Body.Close()
			}
			if err == nil && resp.StatusCode != http.StatusNotFound && resp.StatusCode < 500 {
				good++
			} else {
				good = 0
			}
			if good == pageAnswers {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(every):
		}
	}
}
