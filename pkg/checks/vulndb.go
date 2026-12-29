package checks

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// osvDownloads is OSV's public storage: one zip of advisories per ecosystem.
const osvDownloads = "https://osv-vulnerabilities.storage.googleapis.com"

const (
	refreshEvery  = 24 * time.Hour
	refreshRetry  = 15 * time.Minute
	firstDownload = 2 * time.Minute // how long a scan waits for the first copy
	downloadLimit = 20 * time.Minute
	maxDatabase   = 2 << 30
	minAdvisories = 1000 // fewer means a broken file, not a quiet year
)

var ecosystems = []string{"npm", "PyPI"}

// VulnerabilityDatabase keeps a local copy of the OSV advisories for the
// ecosystems app2it builds. Downloading it says nothing about any app.
type VulnerabilityDatabase struct {
	// Dir holds the copy, in the layout osv-scanner reads.
	Dir string
	// URL overrides OSV's public storage, and Client http.DefaultClient, for tests.
	URL    string
	Client *http.Client

	once  sync.Once
	first chan struct{} // closed after the first refresh attempt
	done  sync.Once
}

func (d *VulnerabilityDatabase) ready() chan struct{} {
	d.once.Do(func() { d.first = make(chan struct{}) })
	return d.first
}

func (d *VulnerabilityDatabase) path(ecosystem string) string {
	return filepath.Join(d.Dir, "osv-scalibr", ecosystem, "all.zip")
}

// Updated is when the copy was last known to be current. An error means there
// isn't a complete copy.
func (d *VulnerabilityDatabase) Updated() (time.Time, error) {
	var oldest time.Time
	for _, e := range ecosystems {
		info, err := os.Stat(d.path(e))
		if err != nil {
			return time.Time{}, errors.New("no copy of the vulnerability data yet")
		}
		if oldest.IsZero() || info.ModTime().Before(oldest) {
			oldest = info.ModTime()
		}
	}
	return oldest, nil
}

// Changed is when any part of the copy was last downloaded.
func (d *VulnerabilityDatabase) Changed() (time.Time, error) {
	if _, err := d.Updated(); err != nil {
		return time.Time{}, err
	}
	var newest time.Time
	for _, e := range ecosystems {
		if info, err := os.Stat(d.path(e)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest, nil
}

// wait holds a scan until there is a copy, or the first download has been
// tried. Without it, deploys just after an install or upgrade would fail.
func (d *VulnerabilityDatabase) wait(ctx context.Context) error {
	if _, err := d.Updated(); err == nil {
		return nil
	}
	select {
	case <-d.ready():
	case <-time.After(firstDownload):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Run refreshes the copy once a day until ctx is done, and sooner after a
// failure. A restart doesn't download a copy that is still fresh.
func (d *VulnerabilityDatabase) Run(ctx context.Context) {
	for {
		delay := time.Duration(0)
		if updated, err := d.Updated(); err == nil {
			delay = time.Until(updated.Add(refreshEvery))
		}
		if delay <= 0 {
			if err := d.Refresh(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[checks] ERROR: refresh the vulnerability data: %v", err)
				delay = refreshRetry
			} else {
				delay = refreshEvery
			}
		}
		d.done.Do(func() { close(d.ready()) })
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// Refresh downloads each ecosystem's advisories. One that fails keeps its
// last copy.
func (d *VulnerabilityDatabase) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, downloadLimit)
	defer cancel()
	var errs []error
	for _, e := range ecosystems {
		if err := d.download(ctx, e); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e, err))
		}
	}
	return errors.Join(errs...)
}

func (d *VulnerabilityDatabase) download(ctx context.Context, ecosystem string) error {
	base, client := d.URL, d.Client
	if base == "" {
		base = osvDownloads
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+ecosystem+"/all.zip", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the download answered %s", resp.Status)
	}
	target := d.path(ecosystem)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	// One name, so that a crash leaves at most one partial file behind.
	partial := target + ".new"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(partial)
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxDatabase+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n > maxDatabase {
		return errors.New("the download is larger than 2 GB")
	}
	archive, err := zip.OpenReader(partial)
	if err != nil {
		return fmt.Errorf("open the download: %w", err)
	}
	advisories := len(archive.File)
	archive.Close()
	if advisories < minAdvisories {
		return fmt.Errorf("the download has only %d advisories", advisories)
	}
	return os.Rename(partial, target) // a scan in progress keeps the old file open
}
