package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) {
	// Tests must never write to the real Keychain or Secret Service of the
	// machine running them, so every CLI here keeps its token in a file.
	os.Setenv("APP2IT_TOKEN_STORE", "file")
	code := m.Run()
	testutil.StopPostgres()
	testutil.StopKeycloak()
	os.Exit(code)
}

// Each control plane gets its own real metadata database and migrations.
func testControlPlaneDatabase(t *testing.T, adminURL string) string {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := "app2it_test_" + hex.EncodeToString(suffix)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			t.Errorf("cleanup metadata connection: %v", err)
			return
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("cleanup metadata database: %v", err)
		}
	})
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// Exercise the installed CLI against the control-plane binary and real
// Postgres, including startup configuration and the encrypting store wiring.
func TestDatabaseBinariesEndToEnd(t *testing.T) {
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	metadataURL := testControlPlaneDatabase(t, adminURL)
	cli := buildCLI(t)
	dir := t.TempDir()
	cp := filepath.Join(dir, "control-plane")
	if out, err := exec.Command("go", "build", "-o", cp, "../control-plane").CombinedOutput(); err != nil {
		t.Fatalf("build control plane: %v\n%s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	apiURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	token := "app2it_" + strings.Repeat("a", 52)
	logPath := filepath.Join(dir, "control-plane.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(cp)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "APP2IT_TOKEN_STORE=file",
		fmt.Sprintf("HTTP_PORT=%d", port), "STORE_DRIVER=postgres", "DATABASE_URL=" + metadataURL, "BUILD_EXECUTOR=local",
		"APP2IT_BOOTSTRAP_ADMIN_EMAIL=db-test@example.com", "APP2IT_BOOTSTRAP_ADMIN_TOKEN=" + token,
		"TENANT_DB_ADMIN_URL=" + adminURL, "TENANT_DB_CONNECTION_LIMIT=7"}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("control plane shutdown: %v", err)
			}
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Error("control plane did not shut down gracefully")
		}
		if t.Failed() {
			data, _ := os.ReadFile(logPath)
			t.Logf("control plane:\n%s", data)
		}
	})
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := client.Get(apiURL + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("control plane did not become healthy")
		}
		time.Sleep(100 * time.Millisecond)
	}
	dev := newBuilder(t, cli, apiURL)
	dev.run("", "app2it", "login", "--token", token)
	createdUser := dev.run("", "app2it", "admin", "create-user", "--email", "builder@example.com", "--name", "Builder")
	var userToken string
	for _, field := range strings.Fields(createdUser) {
		if strings.HasPrefix(field, "app2it_") {
			userToken = field
		}
	}
	if userToken == "" || !strings.Contains(createdUser, "Created user builder@example.com") {
		t.Fatalf("admin create-user output: %s", createdUser)
	}
	other := newBuilder(t, cli, apiURL)
	other.run("", "app2it", "login", "--token", userToken)
	if out, err := other.try("", "app2it", "admin", "create-user", "--email", "forbidden@example.com"); err == nil || !strings.Contains(out, "admin access required") {
		t.Fatalf("non-admin user creation: err=%v, output=%s", err, out)
	}
	repo := dev.newRepo("database-app")
	dev.run(repo, "app2it", "init")
	if out, err := dev.try(repo, "app2it", "db", "info"); err == nil || !strings.Contains(out, "has no database") {
		t.Fatalf("info before create: err=%v, output=%s", err, out)
	}
	dev.run(repo, "app2it", "env", "set", "DATABASE_URL=postgres://external/db")
	if out, err := dev.try(repo, "app2it", "db", "create"); err == nil || !strings.Contains(out, "already sets DATABASE_URL") {
		t.Fatalf("external database conflict: err=%v, output=%s", err, out)
	}
	dev.run(repo, "app2it", "env", "unset", "DATABASE_URL")
	out := dev.run(repo, "app2it", "db", "create")
	if !strings.Contains(out, "Database ready for database-app") || strings.Contains(out, "postgres://") {
		t.Fatalf("create output: %s", out)
	}
	// Cleanup also runs after failed assertions, through the public CLI.
	t.Cleanup(func() {
		if out, err := dev.try(repo, "app2it", "db", "destroy", "--confirm", "database-app"); err != nil && !strings.Contains(out, "has no database") {
			t.Errorf("cleanup tenant database: %v\n%s", err, out)
		}
	})
	connectionURL := strings.TrimSpace(dev.run(repo, "app2it", "db", "info", "--url"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, connectionURL)
	if err != nil {
		t.Fatalf("tenant login: %v", err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "CREATE TABLE notes (body text); INSERT INTO notes VALUES ('persisted')"); err != nil {
		t.Fatal(err)
	}
	dev.run(repo, "app2it", "db", "create")
	if got := strings.TrimSpace(dev.run(repo, "app2it", "db", "info", "--url")); got != connectionURL {
		t.Fatal("repeated create changed database credentials")
	}
	var body string
	if err := conn.QueryRow(ctx, "SELECT body FROM notes").Scan(&body); err != nil || body != "persisted" {
		t.Fatalf("repeated create lost data: %q, %v", body, err)
	}
	info := dev.run("", "app2it", "db", "info", "--project", "database-app")
	parsed, err := pgx.ParseConfig(connectionURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(info, parsed.Database) || strings.Contains(info, parsed.Password) || strings.Contains(info, "postgres://") {
		t.Fatalf("database info omitted details or leaked credentials: %s", info)
	}
	if out, err := dev.try(repo, "app2it", "env", "set", "DATABASE_URL=postgres://external/db"); err == nil || !strings.Contains(out, "DATABASE_URL") {
		t.Fatalf("managed database conflict: err=%v, output=%s", err, out)
	}
	for _, args := range [][]string{{"db", "destroy"}, {"db", "destroy", "--confirm", "wrong"}} {
		if _, err := dev.try(repo, "app2it", args...); err == nil {
			t.Fatal("destroy accepted missing or wrong confirmation")
		}
	}
	dev.run(repo, "app2it", "db", "info", "--url")
	dev.run(repo, "app2it", "db", "destroy", "--confirm", "database-app")
	if out, err := dev.try(repo, "app2it", "db", "info"); err == nil || !strings.Contains(out, "has no database") {
		t.Fatalf("info after destroy: err=%v, output=%s", err, out)
	}
	if other, err := pgx.Connect(ctx, connectionURL); err == nil {
		other.Close(ctx)
		t.Fatal("destroyed database still accepts connections")
	}
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname=$1)", parsed.User).Scan(&exists); err != nil || exists {
		t.Fatalf("tenant role remains after destroy: exists=%v, err=%v", exists, err)
	}
	dev.run(repo, "app2it", "env", "set", "DATABASE_URL=postgres://external/db")
}
