package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/store/storetest"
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
	name := "app2it_test_" + hex.EncodeToString(b)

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
// role's old name keep their access. Rows are written with the old value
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

// TestPostgresPurgeCoversEveryProjectTable: a new table with a project's rows
// must be purged with the project, or listed here with a reason.
func TestPostgresPurgeCoversEveryProjectTable(t *testing.T) {
	s, dbURL := newPostgresURL(t)
	defer s.Close()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT table_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND column_name = 'project_id' ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(tables) == 0 {
		t.Fatalf("tables = %v, %v", tables, err)
	}
	for _, table := range store.ProjectTables {
		if !slices.Contains(tables, table) {
			t.Errorf("PurgeProjectData names %s, which has no project rows", table)
		}
	}
	for _, table := range tables {
		// A project with a database can't be deleted, and logs stay.
		kept := []string{"database_resources", "deployments", "job_runs", "task_runs", "app_visits"}
		if !slices.Contains(kept, table) && !slices.Contains(store.ProjectTables, table) {
			t.Errorf("PurgeProjectData leaves rows in %s", table)
		}
	}
}

// TestPostgresNameHeldDuringDeletion: a project created while a deletion of the
// same name is still committing is refused too.
func TestPostgresNameHeldDuringDeletion(t *testing.T) {
	s, dbURL := newPostgresURL(t)
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_a", Slug: "shop", Name: "A"}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET slug = 'shop--deleted-a', deleted_slug = 'shop', deleted_at = now() WHERE id = 'prj_a'`); err != nil {
		t.Fatal(err)
	}
	created := make(chan error, 1)
	go func() { created <- s.CreateProject(ctx, &models.Project{ID: "prj_b", Slug: "shop", Name: "B"}) }()
	select {
	case err := <-created:
		t.Fatalf("created before the deletion committed: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-created; !errors.Is(err, store.ErrNameInCleanup) {
		t.Fatalf("err = %v, want ErrNameInCleanup", err)
	}
}

// TestPostgresAccessPurgeMigration: migration 027 removes what earlier versions
// left of cleaned-up projects, and nothing else.
func TestPostgresAccessPurgeMigration(t *testing.T) {
	s, dbURL := newPostgresURL(t)
	defer s.Close()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, id := range []string{"prj_live", "prj_pending", "prj_gone"} {
		if err := s.CreateProject(ctx, &models.Project{ID: id, Slug: strings.ReplaceAll(id, "_", "-"), Name: id}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAppProtection(ctx, id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("migrations/027_purge_app_access.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE projects SET deleted_at = now() WHERE id <> 'prj_live';
		UPDATE projects SET cleaned_at = now() WHERE id = 'prj_gone';`+string(migration)); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := conn.QueryRow(ctx, `SELECT string_agg(project_id, ',' ORDER BY project_id) FROM app_protection`).Scan(&left); err != nil || left != "prj_live,prj_pending" {
		t.Fatalf("left = %q, %v", left, err)
	}
}
