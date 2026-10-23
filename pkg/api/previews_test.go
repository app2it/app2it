package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

type fakeLinks struct{ labels []string }

func (f *fakeLinks) SignedURL(_ context.Context, label, path string, ttl time.Duration) (string, error) {
	f.labels = append(f.labels, label)
	return fmt.Sprintf("https://%s.example.test/_appit/auth?ttl=%d&next=%s", label, int(ttl.Seconds()), path), nil
}
func (f *fakeLinks) HostURL(label string) string { return "https://" + label + ".example.test" }

func TestPreviewEndpoints(t *testing.T) {
	ctx := context.Background()
	links := &fakeLinks{}
	f := newFixture(t, &fakeResolver{})
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithPreviewLinks(links))
	h := withToken(f.h, f.owner)
	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "feature/x", time.Now()); err != nil {
		t.Fatal(err)
	}

	rec := do(h, http.MethodGet, "/api/projects/demo/previews", "")
	var list []models.PreviewInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &list); rec.Code != http.StatusOK || err != nil || len(list) != 1 ||
		list[0].Branch != "feature/x" || list[0].Host != "https://demo--feature-x.example.test" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, http.MethodPost, "/api/projects/demo/previews/link", `{"branch":"feature/x","path":"/cart","ttl_seconds":3600}`)
	var link models.PreviewLink
	if err := json.Unmarshal(rec.Body.Bytes(), &link); rec.Code != http.StatusOK || err != nil ||
		link.URL != "https://demo--feature-x.example.test/_appit/auth?ttl=3600&next=/cart" || time.Until(link.Expires) > time.Hour {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/previews/link", `{"next":true}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "demo--next") {
		t.Fatalf("next link: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"branch":"nope"}`:                      http.StatusNotFound,
		`{}`:                                     http.StatusBadRequest,
		`{"branch":"feature/x","ttl_seconds":1}`: http.StatusBadRequest,
		`{"next":true,"ttl_seconds":700000}`:     http.StatusBadRequest,
	} {
		if rec := do(h, http.MethodPost, "/api/projects/demo/previews/link", body); rec.Code != want {
			t.Errorf("%s: %d, want %d", body, rec.Code, want)
		}
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects/demo/previews/link", `{"next":true}`); rec.Code < 400 {
		t.Errorf("a non-member got a link: %d", rec.Code)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	links2 := 0
	for _, e := range events {
		if e.Action == models.AuditPreviewLink {
			links2++
		}
	}
	if links2 != 2 {
		t.Errorf("audited links = %d, want 2", links2)
	}

	if rec := do(h, http.MethodDelete, "/api/projects/demo/previews?branch=feature/x", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if pv, _ := f.st.GetPreview(ctx, "prj_1", "feature/x"); !pv.RemoveRequested {
		t.Fatal("removal not requested")
	}
	if rec := do(h, http.MethodDelete, "/api/projects/demo/previews?branch=nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("remove unknown: %d", rec.Code)
	}

	// Without routing there are no private links.
	plain := withToken(NewHandler(f.st, &fakeResolver{}, "http://git.test"), f.owner)
	if rec := do(plain, http.MethodPost, "/api/projects/demo/previews/link", `{"next":true}`); rec.Code != http.StatusNotImplemented {
		t.Fatalf("link without routing: %d", rec.Code)
	}
}

func TestNoTrafficDeployAndPromote(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	h := withToken(f.h, f.owner)

	if rec := do(h, http.MethodPost, "/api/projects/demo/promote", ""); rec.Code != http.StatusConflict {
		t.Fatalf("promote with nothing waiting: %d", rec.Code)
	}
	rec := do(h, http.MethodPost, "/api/projects/demo/deployments", `{"no_traffic":true}`)
	var dep models.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &dep); rec.Code != http.StatusAccepted || err != nil || dep.Target != models.TargetNext {
		t.Fatalf("no-traffic deploy: %d %s", rec.Code, rec.Body)
	}

	// Verify-first makes every explicit deploy wait too.
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"verify_first":true}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"verify_first":true`) {
		t.Fatalf("verify-first on: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodPost, "/api/projects/demo/deployments", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &dep); err != nil || dep.Target != models.TargetNext {
		t.Fatalf("verify-first deploy: %s", rec.Body)
	}

	live := release("dep_live", 0, models.StatusReady, "")
	live.RevisionID = "rev-1"
	next := release("dep_next", 1, models.StatusReady, "")
	next.Target, next.RevisionID = models.TargetNext, "rev-2"
	for _, d := range []*models.Deployment{live, next} {
		if err := f.st.CreateDeployment(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	rec = do(h, http.MethodPost, "/api/projects/demo/promote", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &dep); rec.Code != http.StatusAccepted || err != nil ||
		dep.Trigger != models.TriggerPromote || dep.Target != models.TargetLive || dep.SourceDeploymentID != "dep_next" {
		t.Fatalf("promote: %d %s", rec.Code, rec.Body)
	}
	// Once that revision is live, there is nothing left to promote.
	promoted := release("dep_promoted", 2, models.StatusReady, "dep_next")
	promoted.Trigger, promoted.RevisionID = models.TriggerPromote, "rev-2"
	if err := f.st.CreateDeployment(ctx, promoted); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, http.MethodPost, "/api/projects/demo/promote", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already live") {
		t.Fatalf("second promote: %d %s", rec.Code, rec.Body)
	}
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects/demo/promote", ""); rec.Code < 400 {
		t.Fatalf("non-member promote: %d", rec.Code)
	}

	// Rollback considers live releases only: from the promoted release it
	// goes back to dep_live, never to the next deployment itself.
	deps, _ := f.st.ListDeploymentsByProject(ctx, "prj_1")
	if target, err := rollbackTarget(deps, ""); err != nil || target.ID != "dep_live" {
		t.Fatalf("rollback target = %v, %v", target, err)
	}
	if _, err := rollbackTarget(deps, "dep_next"); err == nil || !strings.Contains(err.Error(), "already live") {
		t.Fatalf("rollback to the promoted next release: %v", err)
	}
}

func TestPreviewLinkRefusedWhenProtected(t *testing.T) {
	ctx := context.Background()
	links := &fakeLinks{}
	f := newFixture(t, &fakeResolver{})
	f.h = NewHandler(f.st, &fakeResolver{}, "http://git.test", WithPreviewLinks(links))
	if err := f.st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	rec := do(withToken(f.h, f.owner), http.MethodPost, "/api/projects/demo/previews/link", `{"next":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "appit sign-in") || len(links.labels) != 0 {
		t.Fatalf("link on a protected project: %d %s (signed %v)", rec.Code, rec.Body, links.labels)
	}
}
