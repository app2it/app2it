package dbprov

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// metadataURL is a DATABASE_URL for role/database name on the test server.
func metadataURL(adminURL, name, password string) string {
	u, _ := url.Parse(adminURL)
	u.User = url.UserPassword(name, password)
	u.Path = "/" + name
	return u.String()
}

func randomSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// nonSuperuserAdmin creates an Aurora-like admin (CREATEROLE, CREATEDB,
// not a superuser) and returns its URL.
func nonSuperuserAdmin(t *testing.T, super *pgx.Conn, superURL string) string {
	t.Helper()
	name := "app2it_test_admin_" + randomSuffix()
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := super.Exec(ctx, "CREATE ROLE "+ident+" LOGIN CREATEROLE CREATEDB PASSWORD 'adminpw'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := super.Exec(context.Background(), "DROP ROLE IF EXISTS "+ident); err != nil {
			t.Errorf("drop test admin: %v", err)
		}
	})
	u, _ := url.Parse(superURL)
	u.User = url.UserPassword(name, "adminpw")
	return u.String()
}

func dropMetadata(t *testing.T, super *pgx.Conn, name string) {
	t.Cleanup(func() {
		ident := pgx.Identifier{name}.Sanitize()
		if _, err := super.Exec(context.Background(), "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)"); err != nil {
			t.Errorf("drop metadata database: %v", err)
		}
		if _, err := super.Exec(context.Background(), "DROP ROLE IF EXISTS "+ident); err != nil {
			t.Errorf("drop metadata role: %v", err)
		}
	})
}

func TestEnsureMetadataTransfersExistingDatabase(t *testing.T) {
	_, superURL := newProvisioner(t)
	super := adminConn(t, superURL)
	adminURL := nonSuperuserAdmin(t, super, superURL)
	name := "app2it_meta_" + randomSuffix()
	dropMetadata(t, super, name)

	// Like the Aurora cluster: the admin created the database and migrated
	// tables into it before a dedicated role existed.
	admin := adminConn(t, adminURL)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgx.ParseConfig(adminURL)
	cfg.Database = name
	inDB, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inDB.Exec(ctx, "CREATE TABLE projects (id serial PRIMARY KEY, slug text); INSERT INTO projects (slug) VALUES ('kept'); CREATE VIEW slugs AS SELECT slug FROM projects"); err != nil {
		t.Fatal(err)
	}
	inDB.Close(ctx)

	password := strings.Repeat("p", 40)
	dsn := metadataURL(superURL, name, password)
	if err := EnsureMetadata(ctx, StaticAdmin(adminURL), dsn, 9); err != nil {
		t.Fatalf("ensure metadata: %v", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("metadata role login: %v", err)
	}
	defer conn.Close(ctx)
	var slug string
	if err := conn.QueryRow(ctx, "SELECT slug FROM slugs").Scan(&slug); err != nil || slug != "kept" {
		t.Fatalf("existing data = %q, %v", slug, err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO projects (slug) VALUES ('new'); ALTER TABLE projects ADD COLUMN owner text; CREATE TABLE later (id int)"); err != nil {
		t.Fatalf("metadata role cannot migrate: %v", err)
	}
	var super_, createDB, createRole bool
	var limit int
	if err := super.QueryRow(ctx, "SELECT rolsuper, rolcreatedb, rolcreaterole, rolconnlimit FROM pg_roles WHERE rolname = $1", name).
		Scan(&super_, &createDB, &createRole, &limit); err != nil {
		t.Fatal(err)
	}
	if super_ || createDB || createRole || limit != 9 {
		t.Errorf("role attributes: super=%v createdb=%v createrole=%v limit=%d", super_, createDB, createRole, limit)
	}
	var member bool
	if err := super.QueryRow(ctx, "SELECT pg_has_role($1, $2, 'USAGE')", cfg.User, name).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if member {
		t.Error("admin is still a member of the metadata role")
	}

	// An Aurora-like admin can rerun it to rotate the password.
	rotated := metadataURL(superURL, name, strings.Repeat("r", 40))
	if err := EnsureMetadata(ctx, StaticAdmin(adminURL), rotated, 9); err != nil {
		t.Fatalf("rotate as non-superuser admin: %v", err)
	}
	if c, err := pgx.Connect(ctx, rotated); err != nil {
		t.Fatalf("login after rotation: %v", err)
	} else {
		c.Close(ctx)
	}

	// Other logins (e.g. tenant roles) cannot connect to the metadata database.
	p, _ := newProvisioner(t)
	_, tenantURL := create(t, p)
	tc, _ := pgx.ParseConfig(tenantURL)
	tc.Database = name
	if c, err := pgx.ConnectConfig(ctx, tc); err == nil {
		c.Close(ctx)
		t.Error("tenant role connected to the metadata database")
	}
}

func TestEnsureMetadataCreatesAndRotates(t *testing.T) {
	_, superURL := newProvisioner(t)
	super := adminConn(t, superURL)
	name := "app2it_meta_" + randomSuffix()
	dropMetadata(t, super, name)

	first := metadataURL(superURL, name, strings.Repeat("a", 32))
	if err := EnsureMetadata(ctx, StaticAdmin(superURL), first, 0); err != nil {
		t.Fatalf("create: %v", err)
	}
	conn, err := pgx.Connect(ctx, first)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE t (id int)"); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)

	second := metadataURL(superURL, name, strings.Repeat("b", 32))
	if err := EnsureMetadata(ctx, StaticAdmin(superURL), second, 0); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if c, err := pgx.Connect(ctx, first); err == nil {
		c.Close(ctx)
		t.Error("old password still works after rotation")
	}
	conn, err = pgx.Connect(ctx, second)
	if err != nil {
		t.Fatalf("login with rotated password: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "INSERT INTO t VALUES (1)"); err != nil {
		t.Fatalf("data after rotation: %v", err)
	}
}

func TestEnsureMetadataRejectsUnsafeURLs(t *testing.T) {
	admin := StaticAdmin("postgres://app2it_admin:pw@db.invalid:5432/postgres")
	long := strings.Repeat("x", 32)
	for name, dsn := range map[string]string{
		"short password": "postgres://app2it_meta:short@db.invalid/app2it_meta",
		"tenant role":    "postgres://app2it_prj_abc:" + long + "@db.invalid/app2it_meta",
		"tenant db":      "postgres://app2it_meta:" + long + "@db.invalid/app2it_prj_abc",
		"bad ident":      "postgres://App2it-Meta:" + long + "@db.invalid/app2it_meta",
		"admin role":     "postgres://app2it_admin:" + long + "@db.invalid/app2it_meta",
	} {
		if err := EnsureMetadata(ctx, admin, dsn, 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
