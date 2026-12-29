package dbprov

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/models"
)

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pg_dump")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

var fakeDB = &models.DatabaseResource{ConnectionURL: `postgres://role:p%3Aw%5Cd@db.example:5433/name?sslmode=require`}

// dump runs d and returns what it wrote and whether it started writing.
func dump(ctx context.Context, d *Dumper, db *models.DatabaseResource) (out *bytes.Buffer, started bool, flushes int, err error) {
	out = &bytes.Buffer{}
	err = d.Dump(ctx, db, func() io.Writer { started = true; return out }, func() error { flushes++; return nil })
	return out, started, flushes, err
}

func unzip(b *bytes.Buffer) (string, error) {
	gz, err := gzip.NewReader(b)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(gz)
	return string(data), err
}

func TestDumpKeepsThePasswordOutOfArgumentsAndVerifiesTheServer(t *testing.T) {
	out, _, _, err := dump(context.Background(), &Dumper{Path: script(t, `echo "args: $*"; env | sort; printf "pass: "; cat "$PGPASSFILE"; ls -l "$PGPASSFILE"; grep BEGIN "$PGSSLROOTCERT" >/dev/null && echo ca`)}, fakeDB)
	if err != nil {
		t.Fatal(err)
	}
	text, err := unzip(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"args: --no-password --no-owner --no-privileges\n", "PGHOST=db.example\n", "PGPORT=5433\n", "PGUSER=role\n", "PGDATABASE=name\n",
		"PGSSLMODE=verify-full\n", `pass: *:*:*:*:p\:w\\d` + "\n", "-rw-------", "\nca\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "PASSWORD") {
		t.Error("the password is in the environment")
	}
}

func TestDumpFailures(t *testing.T) {
	// Before any output: an ordinary error, nothing sent.
	_, started, _, err := dump(ctx, &Dumper{Path: script(t, "echo 'connection refused' >&2; exit 1")}, fakeDB)
	if err == nil || started || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("failed start: started=%v err=%v", started, err)
	}
	// Part-way: what was sent must not read as a whole file.
	out, started, _, err := dump(ctx, &Dumper{Path: script(t, "echo 'CREATE TABLE a();'; sleep 0.3; exit 1"), Quiet: 100 * time.Millisecond}, fakeDB)
	if err == nil || !started {
		t.Fatalf("partial dump: started=%v err=%v", started, err)
	}
	if text, err := unzip(out); err == nil || !strings.Contains(text, "CREATE TABLE") {
		t.Fatalf("a partial dump read as complete: %q, %v", text, err)
	}
	if _, _, _, err := dump(ctx, &Dumper{Path: "/nonexistent/pg_dump"}, fakeDB); !errors.Is(err, ErrNoDumpProgram) {
		t.Fatalf("missing program: %v", err)
	}
	begin := time.Now()
	if _, _, _, err := dump(ctx, &Dumper{Path: script(t, "exec sleep 30"), Timeout: 200 * time.Millisecond}, fakeDB); !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > 10*time.Second {
		t.Fatalf("timeout: %v after %s", err, time.Since(begin))
	}
	// A reader that leaves stops pg_dump.
	begin = time.Now()
	d := &Dumper{Path: script(t, "while :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; done")}
	if err := d.Dump(ctx, fakeDB, func() io.Writer { return failingWriter{} }, func() error { return nil }); err == nil || time.Since(begin) > 10*time.Second {
		t.Fatalf("reader left: %v after %s", err, time.Since(begin))
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("gone") }

// A silent pg_dump still sends something, so a load balancer keeps the connection.
func TestDumpKeepsAQuietConnectionOpen(t *testing.T) {
	out, _, flushes, err := dump(context.Background(), &Dumper{Path: script(t, "sleep 0.5; echo done"), Quiet: 50 * time.Millisecond}, fakeDB)
	if err != nil || flushes < 4 {
		t.Fatalf("flushes = %d, err = %v", flushes, err)
	}
	if text, err := unzip(out); err != nil || text != "done\n" {
		t.Fatalf("text = %q, %v", text, err)
	}
}

func TestDumpRunsOneAtATime(t *testing.T) {
	d := &Dumper{Path: script(t, "echo x; sleep 0.5")}
	begun, done := make(chan bool, 1), make(chan error, 1)
	go func() {
		done <- d.Dump(context.Background(), fakeDB, func() io.Writer { begun <- true; return io.Discard }, func() error { return nil })
	}()
	<-begun
	if _, _, _, err := dump(context.Background(), d, fakeDB); !errors.Is(err, ErrDumpBusy) {
		t.Fatalf("second export: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := dump(context.Background(), d, fakeDB); err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
}

// TestDumpRestores exports a real database and restores it into another.
func TestDumpRestores(t *testing.T) {
	testutil.RequirePgDump(t)
	p, _ := newProvisioner(t)
	psql, err := exec.LookPath("psql")
	if err != nil {
		t.Skip("psql is not installed")
	}
	tenant := func() *models.DatabaseResource {
		id := testProjectID()
		db, err := p.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Destroy(context.Background(), id) })
		return db
	}
	source, target := tenant(), tenant()
	conn, err := pgx.Connect(ctx, source.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE TABLE people (id serial PRIMARY KEY, name text NOT NULL, extra jsonb);
		CREATE INDEX people_name ON people (name);
		INSERT INTO people (name, extra) SELECT 'naïve \ "' || i || E'\n', jsonb_build_object('i', i) FROM generate_series(1, 5000) i;
		CREATE VIEW short AS SELECT name FROM people LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	out, _, _, err := dump(ctx, &Dumper{}, source)
	if err != nil {
		t.Fatal(err)
	}
	sql, err := unzip(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sql, "OWNER TO") {
		t.Error("the export names the old role")
	}
	restore := exec.Command(psql, "-q", "-v", "ON_ERROR_STOP=1", target.ConnectionURL)
	restore.Stdin = strings.NewReader(sql)
	if out, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("restore: %v\n%s", err, out)
	}
	sum := func(url string) (n int, hash string) {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		if err := c.QueryRow(ctx, `SELECT count(*), md5(string_agg(p::text, '|' ORDER BY id)) FROM people p`).Scan(&n, &hash); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, "SELECT * FROM short"); err != nil {
			t.Fatal(err)
		}
		return n, hash
	}
	n1, h1 := sum(source.ConnectionURL)
	if n2, h2 := sum(target.ConnectionURL); n1 != 5000 || n1 != n2 || h1 != h2 {
		t.Fatalf("restored %d rows (%s), want %d (%s)", n2, h2, n1, h1)
	}
}
