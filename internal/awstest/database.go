// Package awstest contains private, opt-in real-AWS verification handlers.
package awstest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/appit-platform/appit/pkg/dbprov"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/jackc/pgx/v5"
)

type DatabaseRequest struct {
	Action        string `json:"action"`
	ProjectID     string `json:"project_id"`
	ConnectionURL string `json:"connection_url,omitempty"`
}

// DatabaseHandler uses the real Aurora master secret inside the test VPC.
// Its response is returned only through IAM-authenticated Lambda invocation.
func DatabaseHandler(ctx context.Context, event json.RawMessage) (any, error) {
	var req DatabaseRequest
	if err := json.Unmarshal(event, &req); err != nil {
		return nil, err
	}
	admin, err := dbprov.NewSecretsManagerAdmin(ctx, os.Getenv("AWS_REGION"), "", dbprov.SecretsManagerAdmin{
		SecretID: os.Getenv("AURORA_MASTER_SECRET_ARN"), Host: os.Getenv("TENANT_DB_HOST"), Port: 5432, SSLMode: "require"})
	if err != nil {
		return nil, err
	}
	p := &dbprov.Provisioner{Admin: admin, Host: os.Getenv("TENANT_DB_HOST"), Port: 5432, SSLMode: "require", ConnectionLimit: 7}
	return VerifyDatabase(ctx, p, req)
}

// VerifyDatabase is also exercised against real local Postgres. IDs are
// chosen by the caller, so cleanup can always find partially created tenants.
func VerifyDatabase(ctx context.Context, p *dbprov.Provisioner, req DatabaseRequest) (any, error) {
	if !strings.HasPrefix(req.ProjectID, "prj_smoke") {
		return nil, errors.New("runner requires a prj_smoke test id")
	}
	switch req.Action {
	case "create":
		a, err := p.Create(ctx, req.ProjectID)
		if err != nil {
			return nil, err
		}
		b, err := p.Create(ctx, req.ProjectID+"b")
		if err != nil {
			return nil, err
		}
		conn, err := pgx.Connect(ctx, a.ConnectionURL)
		if err != nil {
			return nil, err
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "CREATE TABLE notes (body text); INSERT INTO notes VALUES ('persisted')"); err != nil {
			return nil, err
		}
		cfg, err := pgx.ParseConfig(b.ConnectionURL)
		if err != nil {
			return nil, err
		}
		cfg.Database = a.DBName
		if other, err := pgx.ConnectConfig(ctx, cfg); err == nil {
			other.Close(ctx)
			return nil, errors.New("cross-tenant connection succeeded")
		} else if !strings.Contains(err.Error(), "permission denied") {
			return nil, fmt.Errorf("unexpected isolation error: %w", err)
		}
		var super, createdb, createrole bool
		var limit int
		if err := conn.QueryRow(ctx, "SELECT rolsuper,rolcreatedb,rolcreaterole,rolconnlimit FROM pg_roles WHERE rolname=current_user").Scan(&super, &createdb, &createrole, &limit); err != nil {
			return nil, err
		}
		if super || createdb || createrole || limit != 7 {
			return nil, errors.New("incorrect tenant role privileges")
		}
		return struct {
			A        *models.DatabaseResource `json:"a"`
			B        *models.DatabaseResource `json:"b"`
			Isolated bool                     `json:"isolated"`
		}{a, b, true}, nil
	case "metadata":
		if err := VerifyMetadata(ctx, p.Admin, "appit_meta"+strings.TrimPrefix(req.ProjectID, "prj")); err != nil {
			return nil, err
		}
		leftovers, err := smokeLeftovers(ctx, p.Admin)
		if err != nil {
			return nil, err
		}
		return map[string]any{"metadata": true, "leftovers": leftovers}, nil
	case "check":
		marker, err := ReadTenant(ctx, req.ConnectionURL)
		return map[string]string{"marker": marker}, err
	case "destroy":
		if err := p.Destroy(ctx, req.ProjectID); err != nil {
			return nil, err
		}
		if err := p.Destroy(ctx, req.ProjectID+"b"); err != nil {
			return nil, err
		}
		return map[string]bool{"destroyed": true}, nil
	default:
		return nil, errors.New("unknown database test action")
	}
}

func ReadTenant(ctx context.Context, connectionURL string) (string, error) {
	conn, err := pgx.Connect(ctx, connectionURL)
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	var marker string
	err = conn.QueryRow(ctx, "SELECT body FROM notes").Scan(&marker)
	return marker, err
}

// VerifyMetadata checks dbprov.EnsureMetadata on a throwaway database the
// admin created and migrated (like the cluster's appit_control_plane): the
// role takes ownership, can read and migrate, and password rotation works.
// The temporary database and role are always removed.
func VerifyMetadata(ctx context.Context, src dbprov.AdminSource, name string) (err error) {
	adminURL, err := src.AdminURL(ctx)
	if err != nil {
		return err
	}
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer admin.Close(context.Background())
	ident := pgx.Identifier{name}.Sanitize()
	defer func() {
		cleanup := context.Background()
		_, _ = admin.Exec(cleanup, "GRANT "+ident+" TO CURRENT_USER")
		_, dbErr := admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)")
		_, roleErr := admin.Exec(cleanup, "DROP ROLE IF EXISTS "+ident)
		if err == nil {
			err = errors.Join(dbErr, roleErr)
		}
	}()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		return err
	}
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return err
	}
	cfg.Database = name
	seed, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	_, err = seed.Exec(ctx, "CREATE TABLE schema_migrations (version int PRIMARY KEY); INSERT INTO schema_migrations VALUES (1)")
	seed.Close(ctx)
	if err != nil {
		return err
	}

	login := func(password string) string {
		u, _ := url.Parse(adminURL)
		u.User = url.UserPassword(name, password)
		u.Path = "/" + name
		return u.String()
	}
	first, second := rand.Text()+rand.Text(), rand.Text()+rand.Text()
	if err := dbprov.EnsureMetadata(ctx, src, login(first), 5); err != nil {
		return fmt.Errorf("ensure metadata: %w", err)
	}
	conn, err := pgx.Connect(ctx, login(first))
	if err != nil {
		return fmt.Errorf("metadata login: %w", err)
	}
	var version int
	err = conn.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version)
	if err == nil {
		_, err = conn.Exec(ctx, "ALTER TABLE schema_migrations ADD COLUMN applied_at timestamptz; CREATE TABLE later (id int)")
	}
	conn.Close(ctx)
	if err != nil || version != 1 {
		return fmt.Errorf("metadata role cannot use transferred database: %v", err)
	}
	if err := dbprov.EnsureMetadata(ctx, src, login(second), 5); err != nil {
		return fmt.Errorf("rotate metadata password: %w", err)
	}
	if old, err := pgx.Connect(ctx, login(first)); err == nil {
		old.Close(ctx)
		return errors.New("old metadata password still works after rotation")
	}
	conn, err = pgx.Connect(ctx, login(second))
	if err != nil {
		return fmt.Errorf("login after rotation: %w", err)
	}
	conn.Close(ctx)
	return nil
}

// smokeLeftovers counts runner roles and databases left by earlier runs.
func smokeLeftovers(ctx context.Context, src dbprov.AdminSource) (int, error) {
	adminURL, err := src.AdminURL(ctx)
	if err != nil {
		return 0, err
	}
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return 0, err
	}
	defer conn.Close(context.Background())
	var n int
	err = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_roles WHERE rolname LIKE 'appit\_meta\_smoke%')
		+ (SELECT count(*) FROM pg_database WHERE datname LIKE 'appit\_meta\_smoke%')`).Scan(&n)
	return n, err
}
