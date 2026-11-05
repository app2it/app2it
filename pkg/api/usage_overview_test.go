package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/usage"
)

func TestAdminUsageOverview(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithUsage(&usage.Service{Metrics: usageMetrics{}, Store: f.st}))

	rec := do(withToken(h, f.adminToken), http.MethodGet, "/api/admin/usage?range=7d", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body)
	}
	var ov usage.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Range != usage.Range7d || ov.Totals.ProjectsTotal < 1 || len(ov.ByOrg) < 1 {
		t.Fatalf("overview = %+v", ov)
	}
	if rec = do(withToken(h, f.owner), http.MethodGet, "/api/admin/usage", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin = %d", rec.Code)
	}
	if rec = do(withToken(h, f.adminToken), http.MethodGet, "/api/admin/usage?range=1y", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad range = %d", rec.Code)
	}
}

func TestOrgUsageOverview(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	ctx := context.Background()
	h := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithUsage(&usage.Service{Metrics: usageMetrics{}, Store: f.st}))
	org, err := f.st.GetOrgByID(ctx, models.DefaultOrgID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/orgs/" + org.Slug + "/usage?range=24h"

	if rec := do(withToken(h, f.adminToken), http.MethodGet, path, ""); rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body)
	}
	other, _ := f.st.GetUserByEmail(ctx, "other@example.com")
	if err := f.st.SetOrgMember(ctx, org.ID, other.ID, models.OrgRoleMember, &models.AuditEvent{ID: "aud_m", Action: "org.member.add"}); err != nil {
		t.Fatal(err)
	}
	if rec := do(withToken(h, f.other), http.MethodGet, path, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("member = %d, want 403", rec.Code)
	}
	if err := f.st.SetOrgMember(ctx, org.ID, other.ID, models.OrgRoleOwner, &models.AuditEvent{ID: "aud_o", Action: "org.member.update"}); err != nil {
		t.Fatal(err)
	}
	rec := do(withToken(h, f.other), http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("org owner = %d %s", rec.Code, rec.Body)
	}
	var ov usage.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.ByOrg) != 0 {
		t.Fatalf("org view must not include the by-organization breakdown: %+v", ov.ByOrg)
	}
	if rec := do(withToken(h, f.other), http.MethodGet, "/api/orgs/nope/usage", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown org = %d", rec.Code)
	}
	if rec := do(withToken(h, f.other), http.MethodGet, path[:len(path)-len("24h")]+"1y", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad range = %d", rec.Code)
	}

	// A second organization with its own project must stay out of this view.
	org2 := &models.Organization{ID: "org_two", Slug: "two", Name: "Second Org Name"}
	if err := f.st.CreateOrg(ctx, org2, &models.AuditEvent{ID: "aud_c2", Action: "org.create"}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateProject(ctx, &models.Project{ID: "prj_2", Slug: "other-org-app", OrgID: org2.ID, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	all, err := f.st.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, p := range all {
		if p.OrgID == org.ID {
			want++
		}
	}
	if want == len(all) || want == 0 {
		t.Fatalf("setup: %d of %d projects in the default org", want, len(all))
	}
	rec = do(withToken(h, f.other), http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("org owner = %d %s", rec.Code, rec.Body)
	}
	ov = usage.Overview{}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Totals.ProjectsTotal != want || len(ov.Projects) != want {
		t.Fatalf("projects total = %d rows = %d, want %d", ov.Totals.ProjectsTotal, len(ov.Projects), want)
	}
	for _, r := range ov.Projects {
		if r.OrgID == org2.ID || r.OrgName == org2.Name || r.Slug == "other-org-app" {
			t.Fatalf("row from another organization: %+v", r)
		}
	}
	if rec := do(withToken(h, f.other), http.MethodGet, "/api/orgs/two/usage", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member of second org = %d, want 404", rec.Code)
	}
}
