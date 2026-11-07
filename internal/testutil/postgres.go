package testutil

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestDatabaseEnv points Postgres tests at an existing server instead of a
// container. The URL must allow CREATE DATABASE.
const TestDatabaseEnv = "APP2IT_TEST_DATABASE_URL"

// PostgresImage is the image used for container-backed Postgres tests.
const PostgresImage = "docker.io/library/postgres:18-alpine"

var (
	pgOnce      sync.Once
	pgAdminURL  string
	pgContainer *Container
	pgErr       error
)

// PostgresAdminURL returns a superuser URL for a Postgres server shared by the
// whole test binary. It uses TestDatabaseEnv when set, otherwise starts a
// container with ContainerRuntime. It returns skip=true with a reason when
// neither is available, so callers can t.Skip.
func PostgresAdminURL() (url string, skip bool, err error) {
	pgOnce.Do(func() {
		if u := os.Getenv(TestDatabaseEnv); u != "" {
			pgAdminURL = u
			return
		}
		rt := ContainerRuntime()
		if rt == "" {
			pgErr = errNoRuntime
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		pgContainer, pgErr = RunContainer(ctx, rt, PostgresImage, 5432, map[string]string{
			"POSTGRES_PASSWORD": "appit",
		})
		if pgErr != nil {
			return
		}
		pgAdminURL = fmt.Sprintf("postgres://postgres:appit@%s/postgres?sslmode=disable", pgContainer.Addr)
		pgErr = waitForPostgres(ctx, pgAdminURL)
	})
	if pgErr == errNoRuntime {
		return "", true, fmt.Errorf("no container runtime available and %s not set", TestDatabaseEnv)
	}
	return pgAdminURL, false, pgErr
}

// StopPostgres stops the shared container, if one was started. Call it from
// TestMain after m.Run.
func StopPostgres() {
	if pgContainer != nil {
		if err := pgContainer.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "testutil:", err)
		}
	}
}

var errNoRuntime = fmt.Errorf("no container runtime")

func waitForPostgres(ctx context.Context, url string) error {
	var lastErr error
	for {
		conn, err := pgx.Connect(ctx, url)
		if err == nil {
			err = conn.Ping(ctx)
			conn.Close(ctx)
			if err == nil {
				return nil
			}
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("postgres did not become ready: %w", lastErr)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
