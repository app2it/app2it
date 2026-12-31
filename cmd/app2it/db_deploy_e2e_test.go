package main

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	appbuilder "github.com/app2it/app2it/pkg/builder"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/gitengine"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/secrets"
	"github.com/app2it/app2it/pkg/store"
	"github.com/jackc/pgx/v5"
)

// The release boundary consumes the actual DATABASE_URL and authenticates as
// the tenant. AWS itself is exercised separately by the opt-in deployer test.
type databaseRelease struct{ requests chan deployer.Request }

func (r *databaseRelease) Deploy(ctx context.Context, req deployer.Request, log io.Writer) (*deployer.Result, error) {
	conn, err := pgx.Connect(ctx, req.Env["DATABASE_URL"])
	if err != nil {
		return nil, fmt.Errorf("release tenant login: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS releases (deployment text PRIMARY KEY)"); err != nil {
		return nil, fmt.Errorf("create release table: %w", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO releases VALUES ($1)", req.DeploymentID); err != nil {
		return nil, fmt.Errorf("record release: %w", err)
	}
	r.requests <- req
	fmt.Fprintln(log, "# tenant connection succeeded")
	return &deployer.Result{RevisionARN: "arn:test:" + req.DeploymentID, URL: "https://database-app.test"}, nil
}

// CLI -> authenticated git push -> real archive/build -> persistent metadata
// and tenant database -> release, repeated across commits and manual deploys.
func TestDatabaseDeployEndToEnd(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	inner, err := store.NewPostgres(ctx, testControlPlaneDatabase(t, adminURL))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inner.Close() })
	key, _, err := secrets.LoadLocalKey("", filepath.Join(t.TempDir(), "secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewEncrypted(inner, secrets.New(key))
	_, token, err := auth.CreateUser(ctx, st, "owner@example.com", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	_, otherToken, err := auth.CreateUser(ctx, st, "other@example.com", "Other", false)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	prov := &dbprov.Provisioner{Admin: dbprov.StaticAdmin(adminURL), Host: cfg.Host, Port: int(cfg.Port), SSLMode: "disable", ConnectionLimit: 7}
	repos, err := gitengine.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cpMux := http.NewServeMux()
	cp := httptest.NewServer(cpMux)
	t.Cleanup(cp.Close)
	const internalToken = "database-deploy-internal"
	controlPlane := &gitengine.ControlPlane{BaseURL: cp.URL, Token: internalToken}
	gitMux := http.NewServeMux()
	gitMux.Handle("/git/", gitengine.NewHandler(repos, gitengine.HandlerOptions{Hook: controlPlane, Authorizer: controlPlane, AutoCreate: true}))
	gitMux.Handle("/internal/", gitengine.NewInternalHandler(repos, internalToken))
	gitServer := httptest.NewServer(gitMux)
	t.Cleanup(gitServer.Close)
	source := &gitengine.Client{BaseURL: gitServer.URL, Token: internalToken}
	rel := &databaseRelease{requests: make(chan deployer.Request, 4)}
	pool := &appbuilder.Pool{Store: st, Source: source, Executor: &appbuilder.LocalExecutor{}, Artifacts: &appbuilder.LocalArtifacts{Dir: t.TempDir()},
		Databases: prov, Releaser: rel, Concurrency: 2, Timeout: time.Minute, PollInterval: 10 * time.Millisecond}
	opts := []api.Option{api.WithDatabases(prov), api.WithDatabaseDumper(&dbprov.Dumper{}), api.WithOnQueued(pool.Notify)}
	cpMux.Handle("/internal/", api.NewInternalHandler(st, internalToken, opts...))
	cpMux.Handle("/api/", api.NewHandler(st, source, gitServer.URL, opts...))
	poolCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { pool.Run(poolCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	bin := buildCLI(t)
	dev := newBuilder(t, bin, cp.URL)
	dev.run("", "app2it", "login", "--token", token)
	repo := dev.newRepo("database-deploy")
	files := map[string]string{
		"package.json":      `{"name":"database-deploy","version":"1.0.0","scripts":{"build":"node build.js","start":"node server.js"}}`,
		"package-lock.json": `{"name":"database-deploy","version":"1.0.0","lockfileVersion":3,"packages":{"":{"name":"database-deploy","version":"1.0.0"}}}`,
		"build.js":          `if (process.env.DATABASE_URL !== undefined) throw Error('managed DATABASE_URL reached the build'); if(process.env.BUILD_SECRET !== 'secret'+'-value') throw Error('build secret missing'); if(process.env.APP_SECRET !== undefined) throw Error('app secret reached the build'); console.log('token is', process.env.BUILD_SECRET);`,
		"server.js":         `require('http').createServer((req,res)=>res.end('ok')).listen(process.env.PORT)`,
		"app2it.toml":       "[database]\nenabled = true\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dev.run(repo, "git", "add", ".")
	dev.run(repo, "git", "commit", "-qm", "Enable database")
	dev.run(repo, "app2it", "init")
	dev.run(repo, "app2it", "env", "set", "--secret", "--for", "build", "BUILD_SECRET=secret-value")
	dev.run(repo, "app2it", "env", "set", "--secret", "APP_SECRET=for-the-app")
	project, err := st.GetProjectBySlug(ctx, "database-deploy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop()
		<-done
		if err := prov.Destroy(context.Background(), project.ID); err != nil {
			t.Errorf("cleanup tenant: %v", err)
		}
	})
	wait := func(count int) *models.Deployment {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			deps, err := st.ListDeploymentsByProject(ctx, project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(deps) == count {
				d := deps[0]
				if d.Status == models.StatusReady {
					return d
				}
				if d.Status == models.StatusFailed {
					t.Fatalf("deploy failed: %s\n%s", d.ErrorMessage, d.BuildLog)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("deployment did not finish")
		return nil
	}
	dev.run(repo, "git", "push", "app2it", "main")
	first := wait(1)
	firstRequest := <-rel.requests
	connectionURL := strings.TrimSpace(dev.run(repo, "app2it", "db", "info", "--url"))
	if firstRequest.Env["DATABASE_URL"] != connectionURL || firstRequest.Env["APP_SECRET"] != "for-the-app" {
		t.Fatal("release did not receive project and database environment")
	}
	if _, leaked := firstRequest.Env["BUILD_SECRET"]; leaked {
		t.Fatal("the running app got a build-only secret")
	}
	if !strings.Contains(first.BuildLog, "token is [BUILD_SECRET]") || strings.Contains(first.BuildLog, "secret-value") {
		t.Fatalf("the build log shows the secret:\n%s", first.BuildLog)
	}
	if !strings.Contains(first.BuildLog, "provisioned database") || !strings.Contains(first.BuildLog, "tenant connection succeeded") || strings.Contains(first.BuildLog, connectionURL) {
		t.Fatalf("first deployment log: %s", first.BuildLog)
	}
	raw, err := inner.GetDatabaseResourceByProject(ctx, project.ID)
	if err != nil || !secrets.IsEncrypted(raw.ConnectionURL) {
		t.Fatalf("database credentials not encrypted: %v", err)
	}
	dev.run(repo, "app2it", "db", "create")
	// Turning the manifest off must preserve the database and release injection.
	if err := os.WriteFile(filepath.Join(repo, "app2it.toml"), []byte("[database]\nenabled = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dev.run(repo, "git", "add", ".")
	dev.run(repo, "git", "commit", "-qm", "Keep existing database")
	dev.run(repo, "git", "push", "app2it", "main")
	second := wait(2)
	secondRequest := <-rel.requests
	if secondRequest.Env["DATABASE_URL"] != connectionURL || strings.Contains(second.BuildLog, "provisioned database") {
		t.Fatal("second deploy reprovisioned or lost database credentials")
	}
	dev.run(repo, "app2it", "deploy")
	third := wait(3)
	if req := <-rel.requests; req.Env["DATABASE_URL"] != connectionURL {
		t.Fatal("manual deploy lost database credentials")
	}
	conn, err := pgx.Connect(ctx, connectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM releases").Scan(&count); err != nil || count != 3 {
		t.Fatalf("data across deploys: count=%d, err=%v", count, err)
	}
	if first.CommitSHA == second.CommitSHA || second.CommitSHA != third.CommitSHA {
		t.Fatal("commit selection did not follow pushes and manual deploy")
	}
	if out := dev.run(repo, "app2it", "deployments"); strings.Count(out, "READY") != 3 {
		t.Fatalf("CLI deployments: %s", out)
	}
	if out := dev.run(repo, "app2it", "logs", third.ID); !strings.Contains(out, "tenant connection succeeded") {
		t.Fatalf("CLI logs: %s", out)
	}
	other := newBuilder(t, bin, cp.URL)
	other.run("", "app2it", "login", "--token", otherToken)
	t.Run("export", func(t *testing.T) { testExport(t, dev, other, connectionURL, third.CommitSHA) })
	for _, args := range [][]string{{"db", "info", "--url"}, {"db", "create"}, {"db", "destroy", "--confirm", "database-deploy"}} {
		args = append(args, "--project", "database-deploy")
		if out, err := other.try("", "app2it", args...); err == nil || !strings.Contains(out, "not found") || strings.Contains(out, connectionURL) {
			t.Fatalf("non-owner database access: err=%v, output=%s", err, out)
		}
	}
	if out, err := dev.try(repo, "app2it", "env", "set", "DATABASE_URL=postgres://external/db"); err == nil || !strings.Contains(out, "DATABASE_URL") {
		t.Fatalf("managed URL conflict: err=%v, output=%s", err, out)
	}
	dev.run(repo, "app2it", "db", "destroy", "--confirm", "database-deploy")
	if _, err := st.GetDatabaseResourceByProject(ctx, project.ID); err != store.ErrNotFound {
		t.Fatalf("database metadata remains: %v", err)
	}
}

// testExport takes the whole project out and opens each part without app2it.
func testExport(t *testing.T, dev, other *builder, connectionURL, commit string) {
	testutil.RequirePgDump(t)
	dir := t.TempDir()
	if out, err := other.try(dir, "app2it", "projects", "export", "database-deploy"); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("a stranger's export: %v, %s", err, out)
	}
	target := filepath.Join(dir, "copy")
	out := dev.run(dir, "app2it", "projects", "export", "database-deploy", "--output", target)
	if !strings.Contains(out, "real data") {
		t.Errorf("no warning about the data: %s", out)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		if info, err := e.Info(); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s is readable by others: %v, %v", e.Name(), info.Mode(), err)
		}
	}
	if got := strings.Join(names, " "); got != "README.md code.bundle database.sql.gz project.json" {
		t.Fatalf("exported files: %s", got)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v", info.Mode())
	}

	dev.run(dir, "git", "clone", "-q", filepath.Join(target, "code.bundle"), "code")
	if head := strings.TrimSpace(dev.run(filepath.Join(dir, "code"), "git", "rev-parse", "HEAD")); head != commit {
		t.Errorf("the bundle's HEAD is %s, want %s", head, commit)
	}
	f, err := os.Open(filepath.Join(target, "database.sql.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	sql, err := io.ReadAll(gz)
	if err != nil || !strings.Contains(string(sql), "CREATE TABLE public.releases") {
		t.Fatalf("database export: %v\n%s", err, sql)
	}
	settings, err := os.ReadFile(filepath.Join(target, "project.json"))
	if err != nil {
		t.Fatal(err)
	}
	password := pgPassword(t, connectionURL)
	for _, secret := range []string{"secret-value", password, "postgres://"} {
		if strings.Contains(string(settings), secret) || strings.Contains(string(sql), secret) || strings.Contains(out, secret) {
			t.Errorf("the export contains the secret %q", secret)
		}
	}
	if !strings.Contains(string(settings), `"key": "BUILD_SECRET"`) || strings.Count(string(settings), `"status": "READY"`) != 3 {
		t.Errorf("project.json: %s", settings)
	}

	// It never writes into an existing folder, and leaves it alone.
	if out, err := dev.try(dir, "app2it", "projects", "export", "database-deploy", "--output", target); err == nil || !strings.Contains(out, "already exists") {
		t.Errorf("second export: %v, %s", err, out)
	}
	if left, _ := os.ReadDir(target); len(left) != 4 {
		t.Errorf("the refused export changed the folder: %v", left)
	}
}

func pgPassword(t *testing.T, connectionURL string) string {
	t.Helper()
	cfg, err := pgx.ParseConfig(connectionURL)
	if err != nil || cfg.Password == "" {
		t.Fatalf("connection URL: %v", err)
	}
	return cfg.Password
}
