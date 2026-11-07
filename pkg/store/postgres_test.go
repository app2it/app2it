package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/models"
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
	s, _ := newPostgresURL(t)
	return s
}

// newPostgresURL returns a store on a fresh database and that database's URL.
func newPostgresURL(t *testing.T) (*store.Postgres, string) {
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
	return s, u.String()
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

// TestPostgresAuditLogIsAppendOnly: the database itself refuses to change or
// remove audit events, even for the table's owner.
func TestPostgresAuditLogIsAppendOnly(t *testing.T) {
	s, dbURL := newPostgresURL(t)
	defer s.Close()
	ctx := context.Background()
	ev := &models.AuditEvent{ID: "aud_1", ActorID: "usr_a", Action: models.AuditUserCreate, TargetType: "user", TargetID: "usr_b"}
	if err := s.AppendAuditEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, sql := range []string{
		`UPDATE audit_events SET actor_email = 'someone-else@example.com'`,
		`DELETE FROM audit_events`,
		`TRUNCATE audit_events`,
	} {
		if _, err := conn.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: err = %v", sql, err)
		}
	}
	events, err := s.ListAuditEvents(ctx, 0, 10)
	if err != nil || len(events) != 1 || events[0].Hash != ev.Hash {
		t.Fatalf("audit log changed: %+v, %v", events, err)
	}
}

// TestPostgresBuilderRoleMigration: grants and scoped tokens saved under the
// role's old name keep their access (D96). Rows are written with the old value
// after migrating, then migration 024 runs again as it did on upgrade.
func TestPostgresBuilderRoleMigration(t *testing.T) {
	s, dbURL := newPostgresURL(t)
	defer s.Close()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	if err := s.CreateUser(ctx, &models.User{ID: "usr_a", Email: "a@example.com", Name: "A"}); err != nil {
		t.Fatal(err)
	}
	ev := func(id string) *models.AuditEvent {
		return &models.AuditEvent{ID: id, Action: models.AuditAccessGrant, TargetType: "project", TargetID: "prj_a"}
	}
	if err := s.CreateOrg(ctx, &models.Organization{ID: "org_a", Slug: "a", Name: "A"}, ev("aud_org")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTeam(ctx, &models.Team{ID: "team_a", OrgID: "org_a", Slug: "a", Name: "A"}, ev("aud_team")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_a", Slug: "a", Name: "A", OrgID: "org_a", OwnerID: "usr_a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectGrant(ctx, "prj_a", "team_a", "developer", ev("aud_grant")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_a", UserID: "usr_a", Name: "ci", TokenHash: "h", ScopeRole: "developer"}); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("migrations/024_builder_role.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(migration)); err != nil {
		t.Fatalf("migration: %v", err)
	}
	var grant, scope string
	if err := conn.QueryRow(ctx, `SELECT role FROM project_grants WHERE project_id = 'prj_a'`).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT scope_role FROM api_tokens WHERE id = 'tok_a'`).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	if grant != "builder" || scope != "builder" {
		t.Errorf("grant = %q, scope = %q", grant, scope)
	}
	if role, ok := models.ParseGrantRole(grant); !ok || role != models.RoleBuilder {
		t.Errorf("stored role doesn't parse: %v, %v", role, ok)
	}
}
