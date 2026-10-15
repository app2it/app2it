package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/internal/config"
	"github.com/appit-platform/appit/internal/testutil"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopPostgres()
	os.Exit(code)
}

// TestInitMetadata runs the installer's init-metadata step: the metadata
// role is created from DATABASE_URL and migrations apply as that role.
func TestInitMetadata(t *testing.T) {
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "appit_meta_" + hex.EncodeToString(b)
	u, _ := url.Parse(adminURL)
	u.User = url.UserPassword(name, strings.Repeat("m", 40))
	u.Path = "/" + name

	admin, err := pgx.Connect(context.Background(), adminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ident := pgx.Identifier{name}.Sanitize()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)")
		_, _ = admin.Exec(context.Background(), "DROP ROLE IF EXISTS "+ident)
		admin.Close(context.Background())
	})

	cfg := &config.Config{StoreDriver: "postgres", DatabaseURL: u.String(), TenantDBAdminURL: adminURL, TenantDBConnectionLimit: 20}
	if err := initMetadata(cfg); err != nil {
		t.Fatalf("init metadata: %v", err)
	}
	conn, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var owner string
	if err := conn.QueryRow(context.Background(), "SELECT tableowner FROM pg_tables WHERE tablename = 'schema_migrations'").Scan(&owner); err != nil || owner != name {
		t.Fatalf("schema_migrations owner = %q, %v", owner, err)
	}
	// Rerunning (every install) is safe.
	if err := initMetadata(cfg); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if err := initMetadata(&config.Config{StoreDriver: "postgres", DatabaseURL: u.String()}); err == nil {
		t.Error("ran without admin credentials")
	}
}
