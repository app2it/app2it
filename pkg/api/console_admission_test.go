package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

type stubJobs struct{}

func (stubJobs) RunNow(context.Context, string, string) (*models.JobRun, error) { return nil, nil }

// TestConsoleAdmissionRefusesViewerAndKeepsQuotasAdminOnly calls the real
// handlers. Platform quotas (D78-D81) are visible to platform admins only.
// Activity and status come from the store and the process options.
func TestConsoleAdmissionRefusesViewerAndKeepsQuotasAdminOnly(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	other, err := f.st.GetUserByEmail(ctx, "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	team := &models.Team{ID: "team_view", OrgID: models.DefaultOrgID, Slug: "viewers", Name: "Viewers"}
	if err := f.st.CreateTeam(ctx, team, &models.AuditEvent{ID: "aud_team", Action: "team.create"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetTeamMember(ctx, team.ID, other.ID, true, &models.AuditEvent{ID: "aud_member", Action: "team.member.add"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetProjectGrant(ctx, "prj_1", team.ID, "viewer", &models.AuditEvent{ID: "aud_grant", Action: "access.grant"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateDeployment(ctx, &models.Deployment{
		ID: "dep_queued", ProjectID: "prj_1", CommitSHA: testSHA, Status: models.StatusQueued, BuildLog: "queued secret log",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateDeployment(ctx, &models.Deployment{
		ID: "dep_failed", ProjectID: "prj_1", CommitSHA: testSHA, Status: models.StatusFailed, BuildLog: "failed secret log",
		CreatedAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	otherH := withToken(f.h, f.other)
	rec := do(otherH, http.MethodPost, "/api/projects/demo/deployments", `{"ref":"main"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer deploy status = %d, want 403: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "viewer") {
		t.Fatalf("viewer refusal = %s", rec.Body)
	}

	adminH := withToken(f.h, f.adminToken)
	ownerH := withToken(f.h, f.owner)
	if rec = do(adminH, http.MethodGet, "/api/admin/quotas", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin quotas status = %d: %s", rec.Code, rec.Body)
	}
	if rec = do(ownerH, http.MethodGet, "/api/admin/quotas", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin quotas status = %d, want 403: %s", rec.Code, rec.Body)
	}

	rec = do(ownerH, http.MethodGet, "/api/admin/activity", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("owner activity status = %d, want 403: %s", rec.Code, rec.Body)
	}
	rec = do(adminH, http.MethodGet, "/api/admin/activity", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin activity status = %d: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "secret log") {
		t.Fatalf("activity included a build log: %s", rec.Body)
	}
	var activity adminActivity
	if err := json.Unmarshal(rec.Body.Bytes(), &activity); err != nil {
		t.Fatal(err)
	}
	if len(activity.Queue) != 1 || activity.Queue[0].ID != "dep_queued" || activity.Queue[0].ProjectSlug != "demo" || activity.Queue[0].BuildLog != "" {
		t.Fatalf("queue = %+v", activity.Queue)
	}
	if len(activity.Failures) != 1 || activity.Failures[0].ID != "dep_failed" || activity.Failures[0].ProjectSlug != "demo" {
		t.Fatalf("failures = %+v", activity.Failures)
	}

	rec = do(ownerH, http.MethodGet, "/api/admin/status", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("owner status = %d, want 403: %s", rec.Code, rec.Body)
	}
	rec = do(adminH, http.MethodGet, "/api/admin/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status = %d: %s", rec.Code, rec.Body)
	}
	var status platformStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.CheckedAt.IsZero() || status.Databases || status.GitHub || status.PreviewLinks || status.Jobs || status.RuntimeHistory {
		t.Fatalf("unconfigured status = %+v", status)
	}

	rec = do(ownerH, http.MethodGet, "/api/capabilities", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d: %s", rec.Code, rec.Body)
	}
	var caps InstallationCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if caps.Databases || caps.GitHub || caps.PreviewLinks || caps.Jobs || caps.RuntimeHistory {
		t.Fatalf("capabilities = %+v", caps)
	}

	jobbed := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test", WithJobs(stubJobs{})), f.adminToken)
	rec = do(jobbed, http.MethodGet, "/api/admin/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("job status = %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Jobs || status.Databases || status.GitHub || status.PreviewLinks || status.RuntimeHistory {
		t.Fatalf("job runner status = %+v", status)
	}
}
