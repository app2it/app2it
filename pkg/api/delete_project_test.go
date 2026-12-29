package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestDeleteProject(t *testing.T) {
	ctx := context.Background()
	f, _ := newDBFixture(t)
	owner := withToken(f.h, f.owner)
	if rec := do(owner, http.MethodPost, "/api/projects/demo/database", ""); rec.Code != http.StatusCreated {
		t.Fatal(rec.Body)
	}

	// Strangers can't, and confirmation is required.
	if rec := do(withToken(f.h, f.other), http.MethodDelete, "/api/projects/demo?confirm=demo", ""); rec.Code < 400 {
		t.Fatalf("non-member delete: %d", rec.Code)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo", ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "confirm=demo") {
		t.Fatalf("unconfirmed delete: %d %s", rec.Code, rec.Body)
	}
	// The database goes first, as its own step.
	if rec := do(owner, http.MethodDelete, "/api/projects/demo?confirm=demo", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "app2it db destroy") {
		t.Fatalf("delete with a database: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/database?confirm=demo", ""); rec.Code >= 300 {
		t.Fatalf("db destroy: %d %s", rec.Code, rec.Body)
	}

	rec := do(owner, http.MethodDelete, "/api/projects/demo?confirm=demo", `{"reason":"retired"}`)
	var tomb models.Project
	if err := json.Unmarshal(rec.Body.Bytes(), &tomb); rec.Code != http.StatusAccepted || err != nil || tomb.DeletedAt == nil || tomb.DeletedSlug != "demo" {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodGet, "/api/projects/demo", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted project still visible: %d", rec.Code)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo?confirm=demo", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d", rec.Code)
	}
	// The name can be used again once cleanup has finished.
	if rec := do(owner, http.MethodPost, "/api/projects", `{"name":"Demo","slug":"demo"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "still being cleaned up") {
		t.Fatalf("reuse slug during cleanup: %d %s", rec.Code, rec.Body)
	}
	if err := f.st.PurgeProjectData(ctx, tomb.ID); err != nil {
		t.Fatal(err)
	}
	if rec := do(owner, http.MethodPost, "/api/projects", `{"name":"Demo","slug":"demo"}`); rec.Code != http.StatusCreated {
		t.Fatalf("reuse slug: %d %s", rec.Code, rec.Body)
	}
	events, _ := f.st.ListAuditEvents(ctx, 0, 100)
	var del *models.AuditEvent
	for _, e := range events {
		if e.Action == models.AuditProjectDelete {
			del = e
		}
	}
	if del == nil || del.Detail["slug"] != "demo" || del.Detail["reason"] != "retired" || del.ActorID != f.userID("owner@example.com") {
		t.Fatalf("audit = %+v", del)
	}
}
