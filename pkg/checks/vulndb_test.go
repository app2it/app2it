package checks

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func advisories(t *testing.T, n int) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := range n {
		if _, err := z.Create(fmt.Sprintf("GHSA-%d.json", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestVulnerabilityDatabaseKeepsTheLastGoodCopy(t *testing.T) {
	var body atomic.Pointer[[]byte]
	var status atomic.Int32
	set := func(code int, b []byte) { status.Store(int32(code)); body.Store(&b) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write(*body.Load())
	}))
	t.Cleanup(srv.Close)
	d := &VulnerabilityDatabase{Dir: t.TempDir(), URL: srv.URL}
	if _, err := d.Updated(); err == nil {
		t.Fatal("an empty directory counted as a copy")
	}
	good := advisories(t, minAdvisories)
	set(200, good)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if at, err := d.Updated(); err != nil || time.Since(at) > time.Minute {
		t.Fatalf("updated = %v, %v", at, err)
	}
	for name, bad := range map[string][]byte{"cut short": good[:len(good)/2], "not a zip": []byte("<html>"), "nearly empty": advisories(t, 3)} {
		set(200, bad)
		if err := d.Refresh(context.Background()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	set(503, nil)
	if err := d.Refresh(context.Background()); err == nil {
		t.Error("503: accepted")
	}
	for _, e := range ecosystems {
		if got, err := os.ReadFile(d.path(e)); err != nil || !bytes.Equal(got, good) {
			t.Errorf("%s: the good copy was replaced (%v)", e, err)
		}
		if _, err := os.Stat(d.path(e) + ".new"); !os.IsNotExist(err) {
			t.Errorf("%s: a partial file was left", e)
		}
	}
}

func TestVulnerabilityDatabaseRun(t *testing.T) {
	var calls atomic.Int32
	good := advisories(t, minAdvisories)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write(good)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	run := func() *VulnerabilityDatabase {
		d := &VulnerabilityDatabase{Dir: dir, URL: srv.URL}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); d.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		select {
		case <-d.ready():
		case <-time.After(10 * time.Second):
			t.Fatal("no first refresh")
		}
		return d
	}
	// A scan that starts before the first copy waits for it.
	d := run()
	if err := d.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d downloads", n)
	}
	run() // a restart with a fresh copy
	if n := calls.Load(); n != 2 {
		t.Errorf("a restart downloaded again: %d", n)
	}
	old := time.Now().Add(-25 * time.Hour)
	for _, e := range ecosystems {
		if err := os.Chtimes(d.path(e), old, old); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if n := calls.Load(); n != 4 {
		t.Errorf("a day-old copy: %d downloads", n)
	}
}
