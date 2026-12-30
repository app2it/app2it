package dbprov

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// tenantName matches a tenant's role or database name under any prefix.
var tenantName = regexp.MustCompile(`^[a-z][a-z0-9]*_prj_`)

// DefaultMetadataConnections is how many connections the metadata role may
// open. The smallest database allows 78 for the platform and every app, and
// store.MaxConnections keeps the control plane's pool within half of this, so
// a restart has room for the old and new process.
const DefaultMetadataConnections = 20

// EnsureMetadata makes the control plane's own metadata database usable by
// a dedicated least-privilege login (the user in databaseURL) instead of
// the cluster master. It is idempotent: it creates or updates the role,
// sets its password from databaseURL (sent only as a SCRAM verifier),
// creates the database if missing, and transfers ownership of the database,
// its public schema and any admin-owned relations in it (e.g. tables
// migrated earlier as the master user) to the role. Rerunning it rotates
// the password to whatever databaseURL now holds.
func EnsureMetadata(ctx context.Context, src AdminSource, databaseURL string, connectionLimit int) (err error) {
	target, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	role, dbname, password := target.User, target.Database, target.Password
	if !identPattern.MatchString(role) || !identPattern.MatchString(dbname) {
		return errors.New("DATABASE_URL user and database must be lowercase Postgres identifiers")
	}
	if tenantName.MatchString(role) || tenantName.MatchString(dbname) {
		return errors.New("DATABASE_URL must not use a tenant database or role name")
	}
	if len(password) < 32 {
		return errors.New("DATABASE_URL password must contain at least 32 characters")
	}
	if connectionLimit <= 0 {
		connectionLimit = DefaultMetadataConnections
	}
	verifier, err := scramVerifier(password)
	if err != nil {
		return err
	}

	adminURL, err := src.AdminURL(ctx)
	if err != nil {
		return fmt.Errorf("admin credentials: %w", err)
	}
	adminCfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return fmt.Errorf("parse admin URL: %w", err)
	}
	if adminCfg.User == role {
		return errors.New("DATABASE_URL must use a dedicated role, not the cluster admin")
	}
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		return fmt.Errorf("connect as admin: %w", err)
	}
	defer admin.Close(context.Background())

	ident := pgx.Identifier{role}.Sanitize()
	// Only a superuser may name SUPERUSER, REPLICATION or BYPASSRLS in ALTER
	// ROLE, even to clear them, so an existing role is altered without them
	// and checked afterwards.
	attrs := fmt.Sprintf("LOGIN NOCREATEDB NOCREATEROLE NOINHERIT CONNECTION LIMIT %d PASSWORD %s",
		connectionLimit, quoteLiteral(verifier))
	var roleExists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&roleExists); err != nil {
		return fmt.Errorf("look up role %s: %w", role, err)
	}
	if roleExists {
		_, err = admin.Exec(ctx, "ALTER ROLE "+ident+" "+attrs)
	} else {
		_, err = admin.Exec(ctx, "CREATE ROLE "+ident+" NOSUPERUSER NOREPLICATION NOBYPASSRLS "+attrs)
	}
	if err != nil {
		return fmt.Errorf("configure role %s: %w", role, err)
	}
	var elevated bool
	if err := admin.QueryRow(ctx, "SELECT rolsuper OR rolreplication OR rolbypassrls FROM pg_roles WHERE rolname = $1", role).Scan(&elevated); err != nil {
		return fmt.Errorf("check role %s: %w", role, err)
	}
	if elevated {
		return fmt.Errorf("role %s has superuser, replication or bypassrls; remove them first", role)
	}

	// A non-superuser admin (Aurora's rds_superuser master) must be a member
	// of the role to hand objects to it. Drop the membership afterwards so
	// the admin keeps no standing access through it.
	if _, err := admin.Exec(ctx, "GRANT "+ident+" TO CURRENT_USER"); err != nil {
		return fmt.Errorf("grant %s to admin: %w", role, err)
	}
	defer func() {
		if _, rvErr := admin.Exec(context.Background(), "REVOKE "+ident+" FROM CURRENT_USER"); rvErr != nil && err == nil {
			err = fmt.Errorf("revoke %s from admin: %w", role, rvErr)
		}
	}()

	dbIdent := pgx.Identifier{dbname}.Sanitize()
	var dbExists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", dbname).Scan(&dbExists); err != nil {
		return fmt.Errorf("look up database %s: %w", dbname, err)
	}
	if dbExists {
		_, err = admin.Exec(ctx, "ALTER DATABASE "+dbIdent+" OWNER TO "+ident)
	} else {
		_, err = admin.Exec(ctx, "CREATE DATABASE "+dbIdent+" OWNER "+ident)
	}
	if err != nil {
		return fmt.Errorf("own database %s: %w", dbname, err)
	}

	adminCfg.Database = dbname
	inDB, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		return fmt.Errorf("connect to %s as admin: %w", dbname, err)
	}
	defer inDB.Close(context.Background())
	if err := transferPublicSchema(ctx, inDB, role); err != nil {
		return err
	}
	if _, err := admin.Exec(ctx, "REVOKE ALL ON DATABASE "+dbIdent+" FROM PUBLIC"); err != nil {
		return fmt.Errorf("restrict database %s: %w", dbname, err)
	}
	return nil
}

// transferPublicSchema gives the public schema and every admin-owned
// relation in it to role, and refuses relations owned by anyone else.
// Sequences owned by a table column move with their table.
func transferPublicSchema(ctx context.Context, conn *pgx.Conn, role string) error {
	ident := pgx.Identifier{role}.Sanitize()
	if _, err := conn.Exec(ctx, "ALTER SCHEMA public OWNER TO "+ident+"; REVOKE ALL ON SCHEMA public FROM PUBLIC"); err != nil {
		return fmt.Errorf("own public schema: %w", err)
	}
	rows, err := conn.Query(ctx, `
		SELECT c.relname, pg_get_userbyid(c.relowner)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
		  AND NOT EXISTS (SELECT 1 FROM pg_depend d
		                  WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('a', 'i'))
		ORDER BY c.relname`)
	if err != nil {
		return fmt.Errorf("list relations: %w", err)
	}
	type relation struct{ name, owner string }
	var rels []relation
	for rows.Next() {
		var r relation
		if err := rows.Scan(&r.name, &r.owner); err != nil {
			rows.Close()
			return err
		}
		rels = append(rels, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list relations: %w", err)
	}
	for _, r := range rels {
		if r.owner == role {
			continue
		}
		if r.owner != conn.Config().User {
			return fmt.Errorf("relation public.%s is owned by %s; transfer it manually", r.name, r.owner)
		}
		if _, err := conn.Exec(ctx, "ALTER TABLE "+pgx.Identifier{"public", r.name}.Sanitize()+" OWNER TO "+ident); err != nil {
			return fmt.Errorf("own relation %s: %w", r.name, err)
		}
	}
	return nil
}
