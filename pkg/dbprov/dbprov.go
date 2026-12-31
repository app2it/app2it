// Package dbprov provisions per-project Postgres databases on the shared
// Aurora cluster: each project gets its own login
// role and database, isolated from other tenants and capped by a
// connection limit.
package dbprov

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
)

// ErrExists means the project's role or database already exists.
var ErrExists = errors.New("tenant database already exists")

// AdminSource yields a connection URL for an administrative user on the
// cluster's maintenance database (e.g. postgres).
type AdminSource interface {
	AdminURL(ctx context.Context) (string, error)
}

// StaticAdmin is an AdminSource with a fixed URL (TENANT_DB_ADMIN_URL).
type StaticAdmin string

// AdminURL returns the URL.
func (s StaticAdmin) AdminURL(context.Context) (string, error) { return string(s), nil }

// Provisioner creates and removes tenant databases.
type Provisioner struct {
	Admin AdminSource
	// Host and Port are what apps connect to (the cluster endpoint).
	Host string
	Port int
	// SSLMode is the sslmode in DATABASE_URL: "require" in production.
	SSLMode string
	// ConnectionLimit caps each tenant role's concurrent connections.
	ConnectionLimit int
	// Prefix starts each tenant's role and database name (DefaultPrefix
	// when empty). An installation keeps its prefix for life: names already
	// created are never renamed.
	Prefix string
}

// DefaultPrefix starts tenant names on a new installation.
const DefaultPrefix = "app2it"

var identPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Name is the role and database name for a project, stable across slug
// renames: the prefix, "_" and the project ID.
func Name(prefix, projectID string) (string, error) {
	if prefix == "" {
		prefix = DefaultPrefix
	}
	name := prefix + "_" + strings.ToLower(projectID)
	if !identPattern.MatchString(name) {
		return "", fmt.Errorf("project ID %q does not make a valid database name", projectID)
	}
	return name, nil
}

// PreviewConnectionLimit caps a preview database's connections, below the
// project's own limit.
const PreviewConnectionLimit = 5

// PreviewName is the role and database name of a branch preview's own
// database: the project's name, "_pv_" and a hash of the branch.
func PreviewName(prefix, projectID, branch string) (string, error) {
	return Name(prefix, projectID+"_"+strings.Replace(models.PreviewEndpoint(branch), "-", "_", 1))
}

// Create provisions the project's role and database and returns the
// resource, including a DATABASE_URL with a newly generated password. The
// password is sent to Postgres only as a SCRAM-SHA-256 verifier. On failure,
// anything already created is removed.
func (p *Provisioner) Create(ctx context.Context, projectID string) (*models.DatabaseResource, error) {
	name, err := Name(p.Prefix, projectID)
	if err != nil {
		return nil, err
	}
	return p.create(ctx, projectID, name, p.connectionLimit())
}

// CreatePreview is Create for a branch preview's own database.
func (p *Provisioner) CreatePreview(ctx context.Context, projectID, branch string) (*models.DatabaseResource, error) {
	name, err := PreviewName(p.Prefix, projectID, branch)
	if err != nil {
		return nil, err
	}
	res, err := p.create(ctx, projectID, name, min(p.connectionLimit(), PreviewConnectionLimit))
	if err != nil {
		return nil, err
	}
	res.Branch = branch
	return res, nil
}

func (p *Provisioner) connectionLimit() int {
	if p.ConnectionLimit <= 0 {
		return 20
	}
	return p.ConnectionLimit
}

func (p *Provisioner) create(ctx context.Context, projectID, name string, limit int) (res *models.DatabaseResource, err error) {
	password, err := newPassword()
	if err != nil {
		return nil, err
	}
	verifier, err := scramVerifier(password)
	if err != nil {
		return nil, err
	}

	admin, adminURL, err := p.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer admin.Close(context.Background())

	ident := pgx.Identifier{name}.Sanitize()
	roleCreated, dbCreated := false, false
	defer func() {
		if err == nil || !roleCreated {
			return
		}
		// Roll back on a fresh context: ctx may be what failed. Only drop
		// what this call created: if CREATE DATABASE failed because the
		// name was taken, that database belongs to someone else.
		cleanup := context.Background()
		var rbErr error
		if dbCreated {
			rbErr = dropTenant(cleanup, admin, name)
		} else {
			_, rbErr = admin.Exec(cleanup, "DROP ROLE IF EXISTS "+ident)
		}
		if rbErr != nil {
			err = fmt.Errorf("%w (rollback also failed: %v)", err, rbErr)
		}
	}()

	_, err = admin.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %d PASSWORD %s`,
		ident, limit, quoteLiteral(verifier)))
	if isDuplicate(err) {
		return nil, ErrExists
	}
	if err != nil {
		return nil, fmt.Errorf("create role %s: %w", name, err)
	}
	roleCreated = true

	// A non-superuser admin (e.g. Aurora's rds_superuser master) must be a
	// member of a role to make it a database owner.
	if _, err = admin.Exec(ctx, "GRANT "+ident+" TO CURRENT_USER"); err != nil {
		return nil, fmt.Errorf("grant %s to admin: %w", name, err)
	}
	_, err = admin.Exec(ctx, "CREATE DATABASE "+ident+" OWNER "+ident)
	if isDuplicate(err) {
		return nil, ErrExists
	}
	if err != nil {
		return nil, fmt.Errorf("create database %s: %w", name, err)
	}
	dbCreated = true

	// Lock down the public schema while the admin is still a member of the
	// tenant role: once CONNECT is revoked from PUBLIC and membership is
	// dropped, a non-superuser admin can no longer open the database.
	tenantAdmin, err := p.connectTo(ctx, adminURL, name)
	if err != nil {
		return nil, err
	}
	_, err = tenantAdmin.Exec(ctx, "SET ROLE "+ident+"; REVOKE ALL ON SCHEMA public FROM PUBLIC; ALTER SCHEMA public OWNER TO "+ident+"; RESET ROLE")
	tenantAdmin.Close(context.Background())
	if err != nil {
		return nil, fmt.Errorf("lock down schema in %s: %w", name, err)
	}

	if _, err = admin.Exec(ctx, "REVOKE ALL ON DATABASE "+ident+" FROM PUBLIC"); err != nil {
		return nil, fmt.Errorf("restrict database %s: %w", name, err)
	}
	if _, err = admin.Exec(ctx, "REVOKE "+ident+" FROM CURRENT_USER"); err != nil {
		return nil, fmt.Errorf("revoke %s from admin: %w", name, err)
	}

	return &models.DatabaseResource{
		ID:            ids.New("db"),
		ProjectID:     projectID,
		Engine:        "postgres",
		Host:          p.Host,
		Port:          p.Port,
		DBName:        name,
		DBUser:        name,
		ConnectionURL: p.connectionURL(name, password),
	}, nil
}

// Destroy drops the project's database (terminating open connections) and
// role. It succeeds if they are already gone.
func (p *Provisioner) Destroy(ctx context.Context, projectID string) error {
	name, err := Name(p.Prefix, projectID)
	if err != nil {
		return err
	}
	return p.destroy(ctx, name)
}

// DestroyPreview is Destroy for a branch preview's own database.
func (p *Provisioner) DestroyPreview(ctx context.Context, projectID, branch string) error {
	name, err := PreviewName(p.Prefix, projectID, branch)
	if err != nil {
		return err
	}
	return p.destroy(ctx, name)
}

func (p *Provisioner) destroy(ctx context.Context, name string) error {
	admin, _, err := p.connect(ctx)
	if err != nil {
		return err
	}
	defer admin.Close(context.Background())
	return dropTenant(ctx, admin, name)
}

// dropTenant removes a tenant's database (terminating its connections) and
// role, succeeding if they are already gone. Only the owner may drop a
// database, so a non-superuser admin (Aurora's master) first rejoins the
// tenant role, which it can because it created it.
func dropTenant(ctx context.Context, admin *pgx.Conn, name string) error {
	ident := pgx.Identifier{name}.Sanitize()
	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", name).Scan(&exists); err != nil {
		return fmt.Errorf("look up role %s: %w", name, err)
	}
	if exists {
		if _, err := admin.Exec(ctx, "GRANT "+ident+" TO CURRENT_USER"); err != nil {
			return fmt.Errorf("grant %s to admin: %w", name, err)
		}
	}
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("drop database %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "DROP ROLE IF EXISTS "+ident); err != nil {
		return fmt.Errorf("drop role %s: %w", name, err)
	}
	return nil
}

func (p *Provisioner) connectionURL(name, password string) string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(name, password),
		Host:   p.Host + ":" + strconv.Itoa(p.Port),
		Path:   "/" + name,
	}
	if p.SSLMode != "" {
		u.RawQuery = "sslmode=" + url.QueryEscape(p.SSLMode)
	}
	return u.String()
}

// connect opens an admin connection to the maintenance database.
func (p *Provisioner) connect(ctx context.Context) (*pgx.Conn, string, error) {
	adminURL, err := p.Admin.AdminURL(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("admin credentials: %w", err)
	}
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return nil, "", fmt.Errorf("connect as admin: %w", err)
	}
	return conn, adminURL, nil
}

// connectTo opens an admin connection to database dbname.
func (p *Provisioner) connectTo(ctx context.Context, adminURL, dbname string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return nil, err
	}
	cfg.Database = dbname
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect to %s as admin: %w", dbname, err)
	}
	return conn, nil
}

func isDuplicate(err error) bool {
	var pgErr *pgconn.PgError
	// 42710 duplicate_object (role), 42P04 duplicate_database.
	return errors.As(err, &pgErr) && (pgErr.Code == "42710" || pgErr.Code == "42P04")
}

func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// newPassword returns 32 random bytes, URL-safe base64 encoded (43 chars).
func newPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// scramVerifier computes the SCRAM-SHA-256 verifier Postgres stores for a
// password (RFC 5802/7677), so CREATE ROLE never carries the plaintext.
func scramVerifier(password string) (string, error) {
	const iterations = 4096
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	enc := base64.StdEncoding
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, enc.EncodeToString(salt),
		enc.EncodeToString(storedKey[:]), enc.EncodeToString(serverKey)), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}
