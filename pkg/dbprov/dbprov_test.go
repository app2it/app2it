package dbprov

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/internal/testutil"
)

var ctx = context.Background()

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopPostgres()
	testutil.StopFloci()
	os.Exit(code)
}

// newProvisioner targets the shared test Postgres server.
func newProvisioner(t *testing.T) (*Provisioner, string) {
	t.Helper()
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(adminURL)
	port, _ := strconv.Atoi(u.Port())
	return &Provisioner{Admin: StaticAdmin(adminURL), Host: u.Hostname(), Port: port, SSLMode: "disable", ConnectionLimit: 7}, adminURL
}

// adminConn opens an admin connection that stays open for the test's
// cleanups and is closed after them.
func adminConn(t *testing.T, adminURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func testProjectID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "prj_" + hex.EncodeToString(b)
}

// create provisions a tenant database and removes it when the test ends.
func create(t *testing.T, p *Provisioner) (string, string) {
	t.Helper()
	id := testProjectID()
	res, err := p.Create(ctx, id)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), id) })
	return id, res.ConnectionURL
}

func TestCreateProvisionsUsableDatabase(t *testing.T) {
	p, adminURL := newProvisioner(t)
	id := testProjectID()
	res, err := p.Create(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), id) })

	name := "app2it_" + id
	if res.DBName != name || res.DBUser != name || res.Engine != "postgres" || res.ProjectID != id || res.ID == "" {
		t.Errorf("resource = %+v", res)
	}
	if !strings.HasPrefix(res.ConnectionURL, "postgres://"+name+":") || !strings.HasSuffix(res.ConnectionURL, "/"+name+"?sslmode=disable") {
		t.Errorf("connection URL = %s", res.ConnectionURL)
	}

	// The app can log in with DATABASE_URL and use its database.
	conn, err := pgx.Connect(ctx, res.ConnectionURL)
	if err != nil {
		t.Fatalf("tenant login: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE TABLE notes (id serial primary key, body text); INSERT INTO notes (body) VALUES ('hi')"); err != nil {
		t.Fatalf("tenant cannot use its database: %v", err)
	}

	// Role attributes, connection limit, and a stored SCRAM verifier.
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var super, createdb, createrole bool
	var connLimit int
	var stored string
	err = admin.QueryRow(ctx, `SELECT rolsuper, rolcreatedb, rolcreaterole, rolconnlimit, rolpassword FROM pg_authid WHERE rolname = $1`, name).
		Scan(&super, &createdb, &createrole, &connLimit, &stored)
	if err != nil {
		t.Fatal(err)
	}
	if super || createdb || createrole || connLimit != 7 {
		t.Errorf("role attributes: super=%v createdb=%v createrole=%v connlimit=%d", super, createdb, createrole, connLimit)
	}
	if !strings.HasPrefix(stored, "SCRAM-SHA-256$4096:") {
		t.Errorf("stored password is not a SCRAM verifier: %q", stored)
	}
	// The admin is not left as a member of the tenant role.
	var member bool
	if err := admin.QueryRow(ctx, `SELECT pg_has_role(current_user, $1, 'MEMBER') AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)`, name).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if member {
		t.Error("admin is still a member of the tenant role")
	}
}

func TestTenantsAreIsolated(t *testing.T) {
	p, _ := newProvisioner(t)
	idA, urlA := create(t, p)
	_, urlB := create(t, p)

	// Tenant B's credentials cannot open tenant A's database.
	cfg, err := pgx.ParseConfig(urlB)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = "app2it_" + idA
	if conn, err := pgx.ConnectConfig(ctx, cfg); err == nil {
		conn.Close(ctx)
		t.Fatal("tenant B connected to tenant A's database")
	} else if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Inside its own database, a tenant cannot create objects it doesn't own
	// elsewhere, and PUBLIC has no access to the public schema.
	connA, err := pgx.Connect(ctx, urlA)
	if err != nil {
		t.Fatal(err)
	}
	defer connA.Close(ctx)
	var publicUsage bool
	if err := connA.QueryRow(ctx, `SELECT has_schema_privilege('public', 'public', 'USAGE')`).Scan(&publicUsage); err == nil && publicUsage {
		t.Error("PUBLIC still has USAGE on schema public")
	}
	if _, err := connA.Exec(ctx, "CREATE DATABASE sneaky"); err == nil {
		t.Error("tenant was able to create a database")
	}
}

func TestCreateTwiceAndRollback(t *testing.T) {
	p, adminURL := newProvisioner(t)
	id, _ := create(t, p)
	if _, err := p.Create(ctx, id); !errors.Is(err, ErrExists) {
		t.Fatalf("second create err = %v, want ErrExists", err)
	}

	// If the database name is taken, the role created first is rolled back.
	id2 := testProjectID()
	admin := adminConn(t, adminURL)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{"app2it_" + id2}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{"app2it_" + id2}.Sanitize())
	})

	if _, err := p.Create(ctx, id2); !errors.Is(err, ErrExists) {
		t.Fatalf("create with taken database name err = %v", err)
	}
	var roleExists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, "app2it_"+id2).Scan(&roleExists); err != nil {
		t.Fatal(err)
	}
	if roleExists {
		t.Fatal("role was not rolled back after the database could not be created")
	}
	// The rollback must not touch the pre-existing database it didn't create.
	var dbExists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, "app2it_"+id2).Scan(&dbExists); err != nil {
		t.Fatal(err)
	}
	if !dbExists {
		t.Fatal("rollback dropped a database it did not create")
	}
}

func TestDestroyTerminatesConnections(t *testing.T) {
	p, adminURL := newProvisioner(t)
	id := testProjectID()
	res, err := p.Create(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, res.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	if err := p.Destroy(ctx, id); err != nil {
		t.Fatalf("destroy with an open connection: %v", err)
	}
	if err := p.Destroy(ctx, id); err != nil {
		t.Fatalf("destroy is not idempotent: %v", err)
	}
	admin, _ := pgx.Connect(ctx, adminURL)
	defer admin.Close(ctx)
	var dbExists, roleExists bool
	_ = admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, "app2it_"+id).Scan(&dbExists, &roleExists)
	if dbExists || roleExists {
		t.Fatalf("after destroy: database=%v role=%v", dbExists, roleExists)
	}
}

func TestName(t *testing.T) {
	if n, err := Name("", "prj_1f2e3d4c5b6a7980"); err != nil || n != "app2it_prj_1f2e3d4c5b6a7980" {
		t.Fatalf("Name = %q, %v", n, err)
	}
	if n, err := Name("early", "prj_1"); err != nil || n != "early_prj_1" {
		t.Fatalf("Name with an installation prefix = %q, %v", n, err)
	}
	for _, bad := range []string{"prj-1", `x"; DROP`, strings.Repeat("a", 60)} {
		if _, err := Name("", bad); err == nil {
			t.Errorf("Name(%q) should fail", bad)
		}
	}
}

func TestPreviewName(t *testing.T) {
	a, err := PreviewName("", "prj_1f2e3d4c5b6a7980", "feature/login")
	b, _ := PreviewName("", "prj_1f2e3d4c5b6a7980", "feature/search")
	if err != nil || !strings.HasPrefix(a, "app2it_prj_1f2e3d4c5b6a7980_pv_") || a == b {
		t.Fatalf("names = %q, %q, %v", a, b, err)
	}
}

// A preview and production can't open each other's database.
func TestPreviewDatabaseIsSeparate(t *testing.T) {
	p, adminURL := newProvisioner(t)
	id, productionURL := create(t, p)
	res, err := p.CreatePreview(ctx, id, "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.DestroyPreview(context.Background(), id, "feature/login") })
	if _, err := p.CreatePreview(ctx, id, "feature/login"); !errors.Is(err, ErrExists) {
		t.Fatalf("second create = %v", err)
	}
	into := func(from, to string) string {
		u, _ := url.Parse(from)
		v, _ := url.Parse(to)
		u.Path = v.Path
		return u.String()
	}
	for name, u := range map[string]string{"preview into production": into(res.ConnectionURL, productionURL), "production into preview": into(productionURL, res.ConnectionURL)} {
		if conn, err := pgx.Connect(ctx, u); err == nil {
			conn.Close(ctx)
			t.Errorf("%s: connected", name)
		}
	}
	conn, err := pgx.Connect(ctx, res.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE TABLE only_here (id int)"); err != nil {
		t.Fatal(err)
	}
	var limit int
	if err := adminConn(t, adminURL).QueryRow(ctx, "SELECT rolconnlimit FROM pg_roles WHERE rolname = $1", res.DBUser).Scan(&limit); err != nil || limit != PreviewConnectionLimit {
		t.Fatalf("connection limit = %d, %v", limit, err)
	}
	// Dropping it, even while in use, leaves production alone.
	for range 2 {
		if err := p.DestroyPreview(ctx, id, "feature/login"); err != nil {
			t.Fatal(err)
		}
	}
	if conn, err := pgx.Connect(ctx, productionURL); err != nil {
		t.Fatalf("production after the preview went: %v", err)
	} else {
		conn.Close(ctx)
	}
}

// TestNonSuperuserAdmin provisions as an admin with only CREATEROLE and
// CREATEDB, like Aurora's master user (rds_superuser, not a superuser).
func TestNonSuperuserAdmin(t *testing.T) {
	p, superURL := newProvisioner(t)
	super := adminConn(t, superURL)

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	adminName := "app2it_test_admin_" + hex.EncodeToString(b)
	ident := pgx.Identifier{adminName}.Sanitize()
	if _, err := super.Exec(ctx, "CREATE ROLE "+ident+" LOGIN CREATEROLE CREATEDB PASSWORD 'adminpw'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := super.Exec(context.Background(), "DROP ROLE IF EXISTS "+ident); err != nil {
			t.Errorf("drop test admin: %v", err)
		}
	})

	u, _ := url.Parse(superURL)
	u.User = url.UserPassword(adminName, "adminpw")
	p.Admin = StaticAdmin(u.String())

	id := testProjectID()
	res, err := p.Create(ctx, id)
	if err != nil {
		t.Fatalf("create as non-superuser admin: %v", err)
	}
	conn, err := pgx.Connect(ctx, res.ConnectionURL)
	if err != nil {
		t.Fatalf("tenant login: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE t (id int)"); err != nil {
		t.Fatalf("tenant cannot create tables: %v", err)
	}
	conn.Close(ctx)

	// The admin keeps no membership in the tenant role (it can't read tenant data).
	var member bool
	if err := super.QueryRow(ctx, `SELECT pg_has_role($1, $2, 'USAGE')`, adminName, "app2it_"+id).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if member {
		t.Error("non-superuser admin is still a member of the tenant role")
	}
	if err := p.Destroy(ctx, id); err != nil {
		t.Fatalf("destroy as non-superuser admin: %v", err)
	}
	if _, err := p.CreatePreview(ctx, id, "b"); err != nil {
		t.Fatalf("create a preview database as non-superuser admin: %v", err)
	}
	if err := p.DestroyPreview(ctx, id, "b"); err != nil {
		t.Fatalf("destroy a preview database as non-superuser admin: %v", err)
	}
}

func TestStats(t *testing.T) {
	p, _ := newProvisioner(t)
	id := testProjectID()
	res, err := p.Create(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), id) })
	conn, err := pgx.Connect(ctx, res.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE TABLE big (id int, body text); INSERT INTO big SELECT g, repeat('x', 500) FROM generate_series(1, 2000) g;
		CREATE TABLE small (id int); ANALYZE`); err != nil {
		t.Fatal(err)
	}
	s, err := p.Stats(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if s.SizeBytes < 1<<20 || s.Tables != 2 || s.Connections < 1 || s.ConnectionLimit != 7 || len(s.Largest) != 2 ||
		s.Largest[0].Name != "public.big" || s.Largest[0].Rows != 2000 {
		t.Fatalf("stats = %+v", s)
	}
}
