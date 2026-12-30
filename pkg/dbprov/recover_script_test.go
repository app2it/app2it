package dbprov

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/internal/testutil"
)

const recoverScript = "../../scripts/recover-app-database.py"

// recoverSetup is an app's database after an accident, and a second server
// that plays the copy restored to just before it.
type recoverSetup struct {
	db, urlFile, dir string
	copyHost         string
	app, copied      *pgx.Conn
	appURL, copyURL  string
}

func newRecoverSetup(t *testing.T) *recoverSetup {
	t.Helper()
	testutil.RequirePgDump(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	p, _ := newProvisioner(t)
	_, appURL := create(t, p)
	rt := testutil.ContainerRuntime()
	if rt == "" {
		t.Skip("no container runtime for a second Postgres")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	second, err := testutil.RunContainer(ctx, rt, testutil.PostgresImage, 5432, map[string]string{"POSTGRES_PASSWORD": "app2it"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Stop() })

	u, err := url.Parse(appURL)
	if err != nil {
		t.Fatal(err)
	}
	s := &recoverSetup{db: strings.TrimPrefix(u.Path, "/"), appURL: appURL, copyHost: second.Addr}
	password, _ := u.User.Password()
	var admin *pgx.Conn
	for admin == nil {
		if admin, err = pgx.Connect(ctx, "postgres://postgres:app2it@"+second.Addr+"/postgres?sslmode=disable"); err != nil {
			if ctx.Err() != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	defer admin.Close(context.Background())
	ident := pgx.Identifier{s.db}.Sanitize()
	mustExec(t, admin, "CREATE ROLE "+ident+" LOGIN PASSWORD "+quoteLiteral(password))
	mustExec(t, admin, "CREATE DATABASE "+ident+" OWNER "+ident)
	tenant, err := pgx.Connect(ctx, "postgres://postgres:app2it@"+second.Addr+"/"+s.db+"?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer tenant.Close(context.Background())
	mustExec(t, tenant, "REVOKE ALL ON SCHEMA public FROM PUBLIC; ALTER SCHEMA public OWNER TO "+ident)
	u.Host = second.Addr
	s.copyURL = u.String()
	s.app, s.copied = connectURL(t, s.appURL), connectURL(t, s.copyURL)

	good := `
		CREATE EXTENSION pg_trgm;
		CREATE TYPE state AS ENUM ('open', 'paid');
		CREATE SCHEMA billing;
		CREATE TABLE customers (id bigserial PRIMARY KEY, name text NOT NULL UNIQUE);
		CREATE TABLE orders (id bigserial PRIMARY KEY, customer_id bigint NOT NULL REFERENCES customers (id), state state NOT NULL, total numeric NOT NULL);
		CREATE INDEX ON customers USING gin (name gin_trgm_ops);
		CREATE TABLE billing.invoices (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), order_id bigint NOT NULL REFERENCES orders (id));
		CREATE VIEW paid AS SELECT * FROM orders WHERE state = 'paid';
		CREATE MATERIALIZED VIEW totals AS SELECT sum(total) FROM orders;
		INSERT INTO customers (name) SELECT 'customer ' || g FROM generate_series(1, 50) g;
		INSERT INTO orders (customer_id, state, total) SELECT 1 + g % 50, CASE WHEN g % 3 = 0 THEN 'paid' ELSE 'open' END::state, g FROM generate_series(1, 2000) g;
		INSERT INTO billing.invoices (id, order_id) SELECT md5(id::text)::uuid, id FROM orders WHERE state = 'paid';
		SELECT lo_from_bytea(4242, 'a large object'); -- pg_dump writes a COMMIT after these`
	mustExec(t, s.app, good)
	mustExec(t, s.copied, good)
	mustExec(t, s.app, `
		UPDATE orders SET total = 0;
		DELETE FROM billing.invoices;
		ALTER TABLE customers ADD COLUMN bad text;
		CREATE TABLE added_later (x int);
		INSERT INTO added_later VALUES (1);
		CREATE VIEW added_view AS SELECT o.id, c.bad FROM orders o JOIN customers c ON c.id = o.customer_id;`)

	tmp := t.TempDir()
	s.urlFile, s.dir = filepath.Join(tmp, "url"), filepath.Join(tmp, "saved")
	if err := os.WriteFile(s.urlFile, []byte(appURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

func connectURL(t *testing.T, u string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func mustExec(t *testing.T, conn *pgx.Conn, sql string) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

func (s *recoverSetup) run(t *testing.T, command string, args ...string) (string, error) {
	t.Helper()
	args = append([]string{recoverScript, command, "--url-file", s.urlFile, "--dir", s.dir}, args...)
	out, err := exec.Command("python3", args...).CombinedOutput()
	u, _ := url.Parse(s.appURL)
	if password, _ := u.User.Password(); strings.Contains(string(out), password) {
		t.Fatal("the output has the password")
	}
	return string(out), err
}

var sequenceValue = regexp.MustCompile(`(setval\(.*, )\d+(, \w+\))`)

// contents is the whole database as SQL, without its sequences' positions.
func contents(t *testing.T, u string) string {
	t.Helper()
	out, err := exec.Command("pg_dump", "--restrict-key=test", "--no-owner", "-d", u).Output()
	if err != nil {
		t.Fatal(err)
	}
	return sequenceValue.ReplaceAllString(string(out), "${1}N$2")
}

func dumpSQL(t *testing.T, dump string) string {
	t.Helper()
	out, err := exec.Command("pg_restore", "--file=-", dump).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func wantSame(t *testing.T, what, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(g), len(w)) {
		if g[i] != w[i] {
			t.Fatalf("%s: line %d is %q, want %q", what, i+1, g[i], w[i])
		}
	}
	t.Fatalf("%s: %d lines, want %d", what, len(g), len(w))
}

func TestRecoverScript(t *testing.T) {
	s := newRecoverSetup(t)
	other, _ := newProvisioner(t)
	_, otherURL := create(t, other)
	mustExec(t, connectURL(t, otherURL), "CREATE TABLE theirs AS SELECT generate_series(1, 100) AS x")
	damaged, otherBefore, copyBefore := contents(t, s.appURL), contents(t, otherURL), contents(t, s.copyURL)

	refuse := func(name, want, command string, args ...string) {
		t.Helper()
		out, err := s.run(t, command, args...)
		if err == nil || !strings.Contains(out, want) {
			t.Fatalf("%s: err %v, output:\n%s", name, err, out)
		}
		wantSame(t, name, contents(t, s.appURL), damaged)
	}
	u, _ := url.Parse(s.appURL)
	refuse("own server as the copy", "not a copy", "recover", "--copy-host", u.Host, "--confirm", s.db)
	refuse("wrong name", "--confirm must be", "recover", "--copy-host", s.copyHost, "--confirm", "app2it_other")
	refuse("nothing to undo", "nothing to undo", "undo", "--confirm", s.db)

	out, err := s.run(t, "recover", "--copy-host", s.copyHost)
	if err != nil || !strings.Contains(out, "nothing was changed") || !strings.Contains(out, "added_later") {
		t.Fatalf("rehearsal: %v\n%s", err, out)
	}
	wantSame(t, "after the rehearsal", contents(t, s.appURL), damaged)
	wantSame(t, "the copy after the rehearsal", contents(t, s.copyURL), copyBefore)
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("the rehearsal left its folder: %v", err)
	}

	if out, err = s.run(t, "recover", "--copy-host", s.copyHost, "--confirm", s.db); err != nil {
		t.Fatalf("recover: %v\n%s", err, out)
	}
	wantSame(t, "recovered", contents(t, s.appURL), copyBefore)
	wantSame(t, "the copy", contents(t, s.copyURL), copyBefore)
	mustExec(t, s.app, "INSERT INTO customers (name) VALUES ('after the recovery')")
	recovered := contents(t, s.appURL)
	for path, want := range map[string]os.FileMode{s.dir: 0o700, filepath.Join(s.dir, "before.dump"): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: %v, %v", path, info, err)
		}
	}
	if out, err = s.run(t, "recover", "--copy-host", s.copyHost, "--confirm", s.db); err == nil || !strings.Contains(out, "exists already") {
		t.Fatalf("recover over a saved folder: %v\n%s", err, out)
	}

	if out, err = s.run(t, "undo"); err == nil || !strings.Contains(out, "--confirm "+s.db) {
		t.Fatalf("undo without --confirm: %v\n%s", err, out)
	}
	wantSame(t, "after an unconfirmed undo", contents(t, s.appURL), recovered)
	if out, err = s.run(t, "undo", "--confirm", s.db); err != nil {
		t.Fatalf("undo: %v\n%s", err, out)
	}
	wantSame(t, "undone", contents(t, s.appURL), damaged)
	if !strings.Contains(dumpSQL(t, filepath.Join(s.dir, "before-undo.dump")), "after the recovery") {
		t.Fatal("undo didn't save what it replaced")
	}
	refuse("undo twice", "undone already", "undo", "--confirm", s.db)
	wantSame(t, "another app's database", contents(t, otherURL), otherBefore)
}

// A failure at any point leaves the app's data alone, and a second try works.
func TestRecoverScriptFailures(t *testing.T) {
	s := newRecoverSetup(t)
	damaged, good := contents(t, s.appURL), contents(t, s.copyURL)
	failed := func(name, want string) {
		t.Helper()
		out, err := s.run(t, "recover", "--copy-host", s.copyHost, "--confirm", s.db)
		if err == nil || !strings.Contains(out, want) {
			t.Fatalf("%s: err %v, output:\n%s", name, err, out)
		}
		wantSame(t, name, contents(t, s.appURL), damaged)
		wantSame(t, name+": the copy", contents(t, s.copyURL), good)
		if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
			t.Fatalf("%s left its folder: %v", name, err)
		}
	}
	path := os.Getenv("PATH")
	// fake puts a program in front of the real one, which body can call as $real.
	fake := func(program, body string) {
		t.Helper()
		t.Setenv("PATH", path)
		real, err := exec.LookPath(program)
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, program), fmt.Appendf(nil, "#!/bin/bash\nreal=%q\n%s\n", real, body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+":"+path)
	}
	fake("pg_dump", `case "$*" in *before.dump.part) echo half > before.dump.part; exit 1;; esac; exec "$real" "$@"`)
	failed("the last save fails", "could not be saved")
	// append adds a line to the SQL made from a dump, the nth time it is made.
	appendSQL := func(dump, line string, nth int) {
		t.Helper()
		count := filepath.Join(t.TempDir(), "count")
		fake("pg_restore", fmt.Sprintf(`"$real" "$@" || exit
for a; do case $a in --file=*%s.sql) echo >> %q; [ $(wc -l < %q) -eq %d ] && echo %q >> "${a#--file=}";; esac; done; exit 0`, dump, count, count, nth, line))
	}
	appendSQL("recovered.dump", "SELECT no_such_function();", 2)
	failed("the load fails at its end", "the recovery failed and nothing was changed")
	appendSQL("recovered.dump", "SELECT no_such_function();", 1)
	failed("the recovery wouldn't work", "couldn't be loaded.")
	appendSQL("rehearsal.dump", "SELECT no_such_function();", 1)
	failed("the undo wouldn't work", "couldn't be undone")
	t.Setenv("PATH", path)
	if out, err := s.run(t, "recover", "--copy-host", s.copyHost, "--confirm", s.db); err != nil {
		t.Fatalf("second try: %v\n%s", err, out)
	}
	wantSame(t, "second try", contents(t, s.appURL), good)
}

// Every row the app was told is saved is either in before.dump or still in the
// database, even when it writes throughout the recovery.
func TestRecoverScriptKeepsConcurrentWrites(t *testing.T) {
	s := newRecoverSetup(t)
	writer := connectURL(t, s.appURL)
	stop, done := make(chan struct{}), make(chan []string)
	started := make(chan struct{})
	go func() {
		var saved []string
		for i := 0; ; i++ {
			select {
			case <-stop:
				done <- saved
				return
			default:
			}
			name := fmt.Sprintf("written-%d-end", i)
			if _, err := writer.Exec(context.Background(), "INSERT INTO customers (name) VALUES ($1)", pgx.QueryExecModeSimpleProtocol, name); err == nil {
				saved = append(saved, name)
			}
			if i == 20 {
				close(started)
			}
		}
	}()
	<-started
	out, err := s.run(t, "recover", "--copy-host", s.copyHost, "--confirm", s.db)
	time.Sleep(200 * time.Millisecond)
	close(stop)
	saved := <-done
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	before := dumpSQL(t, filepath.Join(s.dir, "before.dump"))
	after, inBefore, inAfter := contents(t, s.appURL), 0, 0
	for _, name := range saved {
		b, a := strings.Contains(before, name), strings.Contains(after, name)
		if !b && !a {
			t.Fatalf("%s was saved by the app and then lost", name)
		}
		if b {
			inBefore++
		}
		if a {
			inAfter++
		}
	}
	if inBefore == 0 || inAfter == 0 {
		t.Fatalf("writes before %d and after %d: the test didn't write throughout", inBefore, inAfter)
	}
}
