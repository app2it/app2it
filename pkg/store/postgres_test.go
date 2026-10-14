package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/store"
	"github.com/appit-platform/appit/pkg/store/storetest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopPostgres()
	os.Exit(code)
}

// newPostgres returns a Postgres store backed by a freshly created database,
// dropped when the test ends, so every test also exercises the migrations.
func newPostgres(t *testing.T) *store.Postgres {
	t.Helper()
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	ctx := context.Background()

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "appit_test_" + hex.EncodeToString(b)

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), adminURL)
		if err != nil {
			return
		}
		defer conn.Close(context.Background())
		_, _ = conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	s, err := store.NewPostgres(ctx, u.String())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return s
}

func TestPostgres(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return newPostgres(t) })
}

func TestPostgresMigrationsAreIdempotent(t *testing.T) {
	s := newPostgres(t)
	defer s.Close()
	// NewPostgres already migrated; running again must be a no-op.
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}
