package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/usage"
)

type usageMetrics struct{}

func (usageMetrics) Fetch(context.Context, string, time.Time, time.Time, time.Duration, []usage.Query) (map[string]usage.Series, error) {
	return map[string]usage.Series{}, nil
}

func liveProject(t *testing.T, f *apiFixture) {
	t.Helper()
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_live", ProjectID: "prj_1", CommitSHA: testSHA,
		Status: models.StatusBuilding, CreatedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateDeploymentSuccess(context.Background(), "dep_live", "arn:aws:lambda:us-east-1:123456789012:web-function/appit-prj_1/revision/rev-a", "https://demo.example"); err != nil {
		t.Fatal(err)
	}
}

func TestProjectUsageVisibilityAndCost(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithUsage(&usage.Service{Metrics: usageMetrics{}, Store: f.st}))

	rec := do(withToken(h, f.owner), http.MethodGet, "/api/projects/demo/usage?range=24h", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner usage = %d: %s", rec.Code, rec.Body)
	}
	var r usage.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Range != usage.Range24h || r.Traffic == nil || r.Cost == nil {
		t.Fatalf("owner report = %+v", r)
	}
	if rec = do(withToken(h, f.owner), http.MethodGet, "/api/projects/demo/usage?range=90d", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad range = %d", rec.Code)
	}
	if rec = do(withToken(h, f.other), http.MethodGet, "/api/projects/demo/usage", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member = %d, want 404", rec.Code)
	}
}

func TestProjectUsageViewerSeesNoCost(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	ctx := context.Background()
	other, _ := f.st.GetUserByEmail(ctx, "other@example.com")
	team := &models.Team{ID: "team_v", OrgID: models.DefaultOrgID, Slug: "viewers", Name: "Viewers"}
	_ = f.st.CreateTeam(ctx, team, &models.AuditEvent{ID: "aud_t", Action: "team.create"})
	_ = f.st.SetTeamMember(ctx, team.ID, other.ID, true, &models.AuditEvent{ID: "aud_m", Action: "team.member.add"})
	_ = f.st.SetProjectGrant(ctx, "prj_1", team.ID, "viewer", &models.AuditEvent{ID: "aud_g", Action: "access.grant"})
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithUsage(&usage.Service{Metrics: usageMetrics{}, Store: f.st}))
	rec := do(withToken(h, f.other), http.MethodGet, "/api/projects/demo/usage", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"cost"`) {
		t.Fatalf("viewer = %d %s", rec.Code, rec.Body)
	}
}

func TestProjectUsageWithoutMetricsIsNotConfigured(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/projects/demo/usage", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"traffic_error":"not configured"`) {
		t.Fatalf("no metrics = %d %s", rec.Code, rec.Body)
	}
}

func TestUsagePricesAdminOnlyValidatedAudited(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	rec := do(admin, http.MethodGet, "/api/admin/usage-prices", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom":false`) {
		t.Fatalf("get = %d %s", rec.Code, rec.Body)
	}
	if rec = do(withToken(f.h, f.owner), http.MethodPut, "/api/admin/usage-prices", `{"requests_per_million":1}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin put = %d", rec.Code)
	}
	if rec = do(admin, http.MethodPut, "/api/admin/usage-prices", `{"requests_per_million":-1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("negative = %d", rec.Code)
	}
	rec = do(admin, http.MethodPut, "/api/admin/usage-prices", `{"requests_per_million":0.5,"cpu_per_vcpu_second":0,"memory_per_gb_second":0,"source":"contract","as_of":"2026-12-01"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom":true`) || !strings.Contains(rec.Body.String(), `"source":"contract"`) {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	if rec = do(admin, http.MethodDelete, "/api/admin/usage-prices", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom":false`) {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body)
	}
	events, err := f.st.ListAuditEvents(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var set, reset bool
	for _, e := range events {
		set = set || e.Action == models.AuditUsagePrices
		reset = reset || e.Action == models.AuditUsagePricesReset
	}
	if !set || !reset {
		t.Fatalf("audit set=%v reset=%v", set, reset)
	}
}

func usageH(f *apiFixture) http.Handler {
	return NewHandler(f.st, &fakeResolver{}, "http://git.test", WithUsage(&usage.Service{Metrics: usageMetrics{}, Store: f.st}))
}

func TestProjectUsageCostByRole(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		role     string
		wantCost bool
	}{{"developer", false}, {"maintainer", false}} {
		f := newFixture(t, &fakeResolver{})
		liveProject(t, f)
		other, _ := f.st.GetUserByEmail(ctx, "other@example.com")
		team := &models.Team{ID: "team_r", OrgID: models.DefaultOrgID, Slug: "crew", Name: "Crew"}
		_ = f.st.CreateTeam(ctx, team, &models.AuditEvent{ID: "aud_t", Action: "team.create"})
		_ = f.st.SetTeamMember(ctx, team.ID, other.ID, true, &models.AuditEvent{ID: "aud_m", Action: "team.member.add"})
		_ = f.st.SetProjectGrant(ctx, "prj_1", team.ID, tc.role, &models.AuditEvent{ID: "aud_g", Action: "access.grant"})
		rec := do(withToken(usageH(f), f.other), http.MethodGet, "/api/projects/demo/usage", "")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"cost"`) != tc.wantCost {
			t.Errorf("%s: %d want cost=%v: %s", tc.role, rec.Code, tc.wantCost, rec.Body)
		}
	}
}

func TestProjectUsageCostForAdminAndOrgOwner(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	h := usageH(f)
	if rec := do(withToken(h, f.adminToken), http.MethodGet, "/api/projects/demo/usage", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cost"`) {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body)
	}
	other, _ := f.st.GetUserByEmail(context.Background(), "other@example.com")
	if err := f.st.SetOrgMember(context.Background(), models.DefaultOrgID, other.ID, models.OrgRoleOwner, &models.AuditEvent{ID: "aud_o", Action: "org.member.set"}); err != nil {
		t.Fatal(err)
	}
	if rec := do(withToken(h, f.other), http.MethodGet, "/api/projects/demo/usage", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cost"`) {
		t.Fatalf("org owner = %d %s", rec.Code, rec.Body)
	}
}

func TestProjectUsageScopedToken(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	h := usageH(f)
	owner := withToken(h, f.owner)
	res := decode[models.CreateTokenResponse](t, do(owner, http.MethodPost, "/api/tokens",
		`{"name":"ci","projects":["demo"],"role":"maintainer","expires_in":"720h"}`), http.StatusCreated)
	ci := withToken(h, res.Token)
	if rec := do(ci, http.MethodGet, "/api/projects/demo/usage", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"cost"`) {
		t.Fatalf("maintainer-scoped = %d %s", rec.Code, rec.Body)
	}
	if rec := do(ci, http.MethodGet, "/api/admin/usage-prices", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("scoped admin route = %d", rec.Code)
	}
}

func TestUsagePricesStrictInputAndAuditDetail(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)
	for name, body := range map[string]string{"unknown field": `{"requests_per_millon":1}`, "empty": ``, "bad json": `{`} {
		if rec := do(admin, http.MethodPut, "/api/admin/usage-prices", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rec.Code)
		}
	}
	if rec := do(admin, http.MethodPut, "/api/admin/usage-prices", `{"requests_per_million":0.5}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"cpu_per_vcpu_second":0.0000276944`) {
		t.Fatalf("partial put = %d %s", rec.Code, rec.Body)
	}
	events, _ := f.st.ListAuditEvents(context.Background(), 0, 100)
	for _, e := range events {
		if e.Action == models.AuditUsagePrices {
			if !strings.Contains(e.Detail["prices"], `"requests_per_million":0.5`) {
				t.Fatalf("detail = %v", e.Detail)
			}
			return
		}
	}
	t.Fatal("no usage.prices audit event")
}
