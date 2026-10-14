package builder_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/appit-platform/appit/internal/container"
	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

var appFiles = map[string]string{
	"package.json": `{"name":"app","version":"1.0.0","scripts":{"build":"node build.js","start":"node server.js"}}`,
	"build.js": `require('fs').mkdirSync('dist',{recursive:true}); require('fs').writeFileSync('dist/out.txt','built for '+process.env.APP_NAME);` +
		` require('fs').writeFileSync('dist/platform.txt', process.platform+' '+process.arch)`,
	"server.js": `require('http').createServer((q,s)=>s.end('ok')).listen(process.env.PORT || 3000)`,
}

// TestPushBuildsArtifact runs push -> queue -> build -> artifact with the real
// git server, control plane handler, npm, and an artifact store.
func TestPushBuildsArtifact(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	requireNpm := func(t *testing.T) {
		if _, err := exec.LookPath("npm"); err != nil {
			t.Skip("npm not installed")
		}
	}

	t.Run("local artifacts", func(t *testing.T) {
		requireNpm(t)
		dir := t.TempDir()
		key := runPipeline(t, &builder.LocalExecutor{CacheDir: t.TempDir()}, &builder.LocalArtifacts{Dir: dir})
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
		if err != nil {
			t.Fatal(err)
		}
		checkBundle(t, data)
	})

	t.Run("container executor", func(t *testing.T) {
		rt := container.Detect()
		if rt == "" {
			t.Skip("no container runtime available")
		}
		dir := t.TempDir()
		exe := &builder.ContainerExecutor{Runtime: rt, CacheDir: t.TempDir()}
		key := runPipeline(t, exe, &builder.LocalArtifacts{Dir: dir})
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
		if err != nil {
			t.Fatal(err)
		}
		if files := checkBundle(t, data); files["dist/platform.txt"] != "linux arm64" {
			t.Errorf("bundle built on %q, want linux arm64", files["dist/platform.txt"])
		}
	})

	t.Run("s3 on floci", func(t *testing.T) {
		requireNpm(t)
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
		const bucket = "appit-e2e-bundles"
		_, _ = client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})

		key := runPipeline(t, &builder.LocalExecutor{CacheDir: t.TempDir()}, builder.NewS3Artifacts(client, bucket))
		out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			t.Fatalf("get s3://%s/%s: %v", bucket, key, err)
		}
		data, _ := io.ReadAll(out.Body)
		out.Body.Close()
		checkBundle(t, data)
	})
}

// runPipeline pushes the app and returns the artifact key of its deployment.
func runPipeline(t *testing.T, exe builder.Executor, artifacts builder.ArtifactStore) string {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "demo", DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "APP_NAME", Value: "demo"}); err != nil {
		t.Fatal(err)
	}

	repos, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitMux := http.NewServeMux()
	cpMux := http.NewServeMux()
	cp := httptest.NewServer(cpMux)
	t.Cleanup(cp.Close)
	gitMux.Handle("/git/", gitengine.NewHandler(repos, gitengine.HandlerOptions{
		Hook: &gitengine.ControlPlane{BaseURL: cp.URL}, AutoCreate: true,
	}))
	gitMux.Handle("/internal/", gitengine.NewInternalHandler(repos, ""))
	gitServer := httptest.NewServer(gitMux)
	t.Cleanup(gitServer.Close)

	pool := &builder.Pool{
		Store:        st,
		Source:       &gitengine.Client{BaseURL: gitServer.URL},
		Executor:     exe,
		Artifacts:    artifacts,
		Timeout:      2 * time.Minute,
		PollInterval: time.Hour, // only the queue notification may wake the workers
		WorkDir:      t.TempDir(),
	}
	cpMux.Handle("/internal/", api.NewInternalHandler(st, "", api.WithOnQueued(pool.Notify)))
	poolCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { pool.Run(poolCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })

	work := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main")
	for name, body := range appFiles {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "app")
	if out := git("push", gitServer.URL+"/git/demo.git", "main"); !strings.Contains(out, "queued") {
		t.Fatalf("push did not queue a deployment:\n%s", out)
	}

	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		deps, _ := st.ListDeploymentsByProject(ctx, "prj_1")
		if len(deps) == 1 {
			d := deps[0]
			switch d.Status {
			case models.StatusBuilt:
				if d.S3ArtifactKey != "prj_1/"+d.ID+".zip" {
					t.Fatalf("artifact key = %q", d.S3ArtifactKey)
				}
				if !strings.Contains(d.BuildLog, "$ npm run build") {
					t.Errorf("build log:\n%s", d.BuildLog)
				}
				return d.S3ArtifactKey
			case models.StatusFailed:
				t.Fatalf("build failed: %s\n%s", d.ErrorMessage, d.BuildLog)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("deployment was not built in time")
	return ""
}

func checkBundle(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("artifact is not a zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		files[f.Name] = string(b)
	}
	if files["dist/out.txt"] != "built for demo" {
		t.Errorf("build output = %q (project env must reach the build)", files["dist/out.txt"])
	}
	if !strings.Contains(files[builder.ManifestPath], `"entry": "server.js"`) || files["server.js"] == "" {
		t.Errorf("bundle missing manifest or source: %v", keys(files))
	}
	return files
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
