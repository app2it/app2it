package repobackup

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/gitengine"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git CLI not installed")
	}
	home := t.TempDir()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(home, "c"),
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pushCommit commits a file in work and pushes main to url, returning the SHA.
func pushCommit(t *testing.T, work, url, name string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(work, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", name)
	git(t, work, "commit", "-q", "-m", name)
	git(t, work, "push", "-q", url, "main")
	return git(t, work, "rev-parse", "HEAD")
}

// flakyStore fails the first failures Puts.
type flakyStore struct {
	Store
	mu       sync.Mutex
	failures int
	puts     int
}

func (f *flakyStore) Put(ctx context.Context, key string, r io.Reader) error {
	f.mu.Lock()
	f.puts++
	fail := f.failures > 0
	if fail {
		f.failures--
	}
	f.mu.Unlock()
	if fail {
		return errors.New("transient")
	}
	return f.Store.Put(ctx, key, r)
}

// TestPushBackupAndRestore pushes through the Git server, lets the service
// back up after a transient failure, then restores onto an empty disk.
func TestPushBackupAndRestore(t *testing.T) {
	mgr, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &flakyStore{Store: FileStore{Dir: t.TempDir()}, failures: 1}
	svc := &Service{Repos: mgr, Store: store, RetryDelay: 50 * time.Millisecond}
	srv := httptest.NewServer(gitengine.NewHandler(mgr, gitengine.HandlerOptions{AutoCreate: true, AfterPush: svc.Notify}))
	t.Cleanup(srv.Close)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx, 10*time.Second); close(done) }()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	url := srv.URL + "/git/demo.git"
	pushCommit(t, work, url, "one")
	head := pushCommit(t, work, url, "two")

	deadline := time.Now().Add(10 * time.Second)
	for {
		keys, _ := store.List(context.Background(), "repos/")
		store.mu.Lock()
		puts := store.puts
		store.mu.Unlock()
		if len(keys) == 1 && puts >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backup not written: keys=%v puts=%d", keys, puts)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Shutdown flushes a backup scheduled just before it.
	svc.Notify("demo")
	stop()
	<-done

	fresh, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	restoreSvc := &Service{Repos: fresh, Store: store.Store}
	restored, err := restoreSvc.RestoreMissing(context.Background())
	if err != nil || len(restored) != 1 || restored[0] != "demo" {
		t.Fatalf("restored %v, %v", restored, err)
	}
	if again, err := restoreSvc.RestoreMissing(context.Background()); err != nil || len(again) != 0 {
		t.Errorf("second restore = %v, %v", again, err)
	}
	commit, err := fresh.ResolveCommit("demo", "main")
	if err != nil || commit.SHA != head {
		t.Fatalf("restored main = %+v, %v; want %s", commit, err, head)
	}
	if local, err := restoreSvc.Local(); err != nil || len(local) != 1 {
		t.Errorf("local = %v, %v", local, err)
	}

	// Deleting a project removes its repository and backup through the git
	// server; a later start must not bring it back (D62).
	internal := httptest.NewServer(gitengine.NewInternalHandler(fresh, "tok", gitengine.WithRepoDeleted(restoreSvc.Delete)))
	t.Cleanup(internal.Close)
	client := &gitengine.Client{BaseURL: internal.URL, Token: "tok"}
	for i := 0; i < 2; i++ { // deleting twice is fine
		if err := client.DeleteRepo(context.Background(), "demo"); err != nil {
			t.Fatal(err)
		}
	}
	if fresh.Exists("demo") {
		t.Fatal("repository survived deletion")
	}
	if keys, _ := store.Store.List(context.Background(), "repos/"); len(keys) != 0 {
		t.Fatalf("backup survived deletion: %v", keys)
	}
	if again, err := restoreSvc.RestoreMissing(context.Background()); err != nil || len(again) != 0 {
		t.Fatalf("a deleted repository was restored: %v, %v", again, err)
	}
	if err := client.DeleteRepo(context.Background(), "../etc"); err == nil {
		t.Fatal("invalid slug accepted")
	}
	if err := (&gitengine.Client{BaseURL: internal.URL}).DeleteRepo(context.Background(), "demo"); err == nil {
		t.Fatal("delete without the internal token succeeded")
	}
}

func TestRestoreMissingFailsLoudly(t *testing.T) {
	mgr, _ := gitengine.NewManager(t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repos", "demo.tar.gz"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Service{Repos: mgr, Store: FileStore{Dir: dir}}).RestoreMissing(context.Background()); err == nil {
		t.Error("corrupt backup restored without error")
	}
}

func TestS3StoreOnFloci(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	ctx := context.Background()
	client, err := builder.NewS3Client(ctx, "us-east-1", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	bucket := "repo-backups-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal(err)
	}
	store := NewS3Store(client, bucket)
	if _, err := store.Get(ctx, "repos/missing.tar.gz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing key: %v", err)
	}
	if err := store.Put(ctx, "repos/demo.tar.gz", strings.NewReader("snapshot")); err != nil {
		t.Fatal(err)
	}
	keys, err := store.List(ctx, "repos/")
	if err != nil || len(keys) != 1 || keys[0] != "repos/demo.tar.gz" {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	body, err := store.Get(ctx, keys[0])
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if b, _ := io.ReadAll(body); string(b) != "snapshot" {
		t.Errorf("body = %q", b)
	}
	for i := 0; i < 2; i++ { // a missing key is not an error
		if err := store.Delete(ctx, "repos/demo.tar.gz"); err != nil {
			t.Fatal(err)
		}
	}
	if keys, _ := store.List(ctx, "repos/"); len(keys) != 0 {
		t.Fatalf("keys after delete = %v", keys)
	}
}
