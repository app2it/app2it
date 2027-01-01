package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
)

func TestMaintenanceEndpoints(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	const path = "/api/projects/demo/maintenance"
	soon := time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339)
	for _, body := range []string{``, `{"reason":"  "}`, `{"reason":"x","back_at":"2020-01-01T00:00:00Z"}`, `{"reason":"x","back_at":"2999-01-01T00:00:00Z"}`} {
		if rec := do(owner, http.MethodPost, path, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, path, `{"reason":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("a non-member: %d", rec.Code)
	}
	rec := do(owner, http.MethodPost, path, `{"reason":" New\n prices ","back_at":"`+soon+`"}`)
	var p models.Project
	if err := json.Unmarshal(rec.Body.Bytes(), &p); rec.Code != http.StatusOK || err != nil || p.Maintenance == nil || p.Maintenance.Reason != "New prices" || p.Maintenance.BackAt == nil {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	// Deploys go on during maintenance.
	if rec := do(owner, http.MethodPost, "/api/projects/demo/deployments", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("deploy in maintenance: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodDelete, path, ""); rec.Code != http.StatusOK {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if got, _ := f.st.GetProjectByID(ctx, "prj_1"); got.Maintenance != nil {
		t.Fatalf("still in maintenance: %+v", got.Maintenance)
	}
}

func TestADisabledAppRefusesWork(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	liveProject(t, f)
	all := NewHandler(f.st, &fakeResolver{}, "http://git.test", WithTasks(&fakeTasks{st: f.st}))
	owner := withToken(all, f.owner)
	if rec := do(owner, http.MethodPost, "/api/projects/demo/disable", `{"reason":"leaks data"}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"deployments", "promote", "deployments/dep_live/override-checks", "tasks/backfill/run", "jobs/sync/run"} {
		h, body := owner, ""
		if strings.HasSuffix(path, "override-checks") {
			h, body = withToken(all, f.adminToken), `{"reason":"needed"}`
		}
		if rec := do(h, http.MethodPost, "/api/projects/demo/"+path, body); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is disabled (leaks data)") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	p, err := f.st.GetProjectByID(ctx, "prj_1")
	if err != nil {
		t.Fatal(err)
	}
	p.ManualDeploy = false
	before, _ := f.st.ListDeploymentsByProject(ctx, "prj_1")
	for _, branch := range []string{"main", "feature"} {
		status, res := handlePush(ctx, f.st, options{}, p, models.PushEvent{ProjectSlug: "demo", CommitSHA: testSHA, Branch: branch})
		if status != http.StatusOK || res.Status != models.PushIgnored || !strings.Contains(res.Message, "is disabled") {
			t.Errorf("push to %s: %d %+v", branch, status, res)
		}
	}
	if after, _ := f.st.ListDeploymentsByProject(ctx, "prj_1"); len(after) != len(before) {
		t.Fatalf("a disabled app got %d new deployments", len(after)-len(before))
	}
	if rec := do(owner, http.MethodPost, "/api/projects/demo/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodPost, "/api/projects/demo/deployments", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("deploy once enabled: %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyAnAdminUndoesAnAdminsDisable(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner, admin := withToken(f.h, f.owner), withToken(f.h, f.adminToken)
	if rec := do(admin, http.MethodPost, "/api/projects/demo/disable", `{"reason":"review"}`); rec.Code != http.StatusOK {
		t.Fatalf("admin disable: %d %s", rec.Code, rec.Body)
	}
	// Disabling it again mustn't take the admin's mark off.
	for path, body := range map[string]string{"enable": "", "disable": `{"reason":"mine"}`} {
		if rec := do(owner, http.MethodPost, "/api/projects/demo/"+path, body); rec.Code != http.StatusForbidden {
			t.Errorf("owner %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := do(admin, http.MethodPost, "/api/projects/demo/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin enable: %d %s", rec.Code, rec.Body)
	}
}

// bodyFunc is a request body that is read late.
type bodyFunc func([]byte) (int, error)

func (f bodyFunc) Read(p []byte) (int, error) { return f(p) }

func TestARequestHeldOpenDoesNotUndoAnAdminsDisable(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner, admin := withToken(f.h, f.owner), withToken(f.h, f.adminToken)
	rest := strings.NewReader(`{"reason":"mine"}`)
	first := true
	req := httptest.NewRequest(http.MethodPost, "/api/projects/demo/disable", bodyFunc(func(p []byte) (int, error) {
		if first { // the server has the headers and waits for the body
			first = false
			if rec := do(admin, http.MethodPost, "/api/projects/demo/disable", `{"reason":"review"}`); rec.Code != http.StatusOK {
				t.Errorf("admin disable: %d %s", rec.Code, rec.Body)
			}
		}
		return rest.Read(p)
	}))
	rec := httptest.NewRecorder()
	owner.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("owner's late disable: %d %s", rec.Code, rec.Body)
	}
	p, err := f.st.GetProjectByID(context.Background(), "prj_1")
	if err != nil || p.Disabled == nil || !p.Disabled.ByAdmin || p.Disabled.Reason != "review" {
		t.Fatalf("disabled = %+v, %v", p.Disabled, err)
	}
}

// Deleting it and making it again under the same name would bring it back.
func TestOnlyAnAdminDeletesWhatAnAdminDisabled(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner, admin := withToken(f.h, f.owner), withToken(f.h, f.adminToken)
	const path = "/api/projects/demo?confirm=demo"
	if rec := do(admin, http.MethodPost, "/api/projects/demo/disable", `{"reason":"review"}`); rec.Code != http.StatusOK {
		t.Fatalf("admin disable: %d %s", rec.Code, rec.Body)
	}
	res := decode[models.CreateTokenResponse](t, do(admin, http.MethodPost, "/api/tokens", `{"name":"ci","projects":["demo"]}`), http.StatusCreated)
	for name, h := range map[string]http.Handler{"owner": owner, "an admin's scoped token": withToken(f.h, res.Token)} {
		if rec := do(h, http.MethodDelete, path, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "only a platform admin") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := do(admin, http.MethodDelete, path, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
}

func TestAnOwnerDeletesWhatTheyDisabled(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	if rec := do(owner, http.MethodPost, "/api/projects/demo/disable", `{"reason":"retired"}`); rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo?confirm=demo", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
}
