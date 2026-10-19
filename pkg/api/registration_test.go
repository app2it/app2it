package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
)

func TestCreateProject(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)

	rec := do(owner, http.MethodPost, "/api/projects", `{"name":"My Shop!"}`)
	var info models.ProjectInfo
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &info) != nil {
		t.Fatalf("create: status %d: %s", rec.Code, rec.Body)
	}
	me, _ := f.st.GetUserByEmail(context.Background(), "owner@example.com")
	if info.Slug != "my-shop" || info.Name != "My Shop!" || info.OwnerID != me.ID || info.DefaultBranch != "main" {
		t.Errorf("unexpected project %+v", info.Project)
	}
	if info.GitURL != "http://git.test/git/my-shop.git" {
		t.Errorf("GitURL = %q", info.GitURL)
	}

	// Explicit slugs, conflicts, and validation.
	if rec := do(owner, http.MethodPost, "/api/projects", `{"name":"Shop","slug":"shop-2"}`); rec.Code != http.StatusCreated {
		t.Errorf("explicit slug: status %d: %s", rec.Code, rec.Body)
	}
	tests := []struct {
		body string
		want int
	}{
		{`{"name":"My Shop"}`, http.StatusConflict},                                      // derives my-shop again
		{`{"name":"Other","slug":"my-shop"}`, http.StatusConflict},                       // taken by this user
		{`{"name":"API"}`, http.StatusBadRequest},                                        // reserved
		{`{"name":"!!!"}`, http.StatusBadRequest},                                        // derives to nothing
		{`{"name":"x","slug":"Bad_Slug"}`, http.StatusBadRequest},                        // invalid
		{`{"name":"  "}`, http.StatusBadRequest},                                         // missing name
		{`{"name":"x","slug":"` + strings.Repeat("a", 64) + `"}`, http.StatusBadRequest}, // too long
	}
	for _, tt := range tests {
		if rec := do(owner, http.MethodPost, "/api/projects", tt.body); rec.Code != tt.want {
			t.Errorf("%s: status %d, want %d: %s", tt.body, rec.Code, tt.want, rec.Body)
		}
	}

	// Slugs are global: another user cannot take one either.
	if rec := do(withToken(f.h, f.other), http.MethodPost, "/api/projects", `{"name":"my shop"}`); rec.Code != http.StatusConflict {
		t.Errorf("other user, taken slug: status %d, want 409", rec.Code)
	}
}

func TestListAndGetProjects(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	do(withToken(f.h, f.owner), http.MethodPost, "/api/projects", `{"name":"second"}`)
	do(withToken(f.h, f.other), http.MethodPost, "/api/projects", `{"name":"theirs"}`)

	rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/projects", "")
	var list []models.ProjectInfo
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
		t.Fatalf("list: status %d: %s", rec.Code, rec.Body)
	}
	if len(list) != 2 || list[0].Slug != "demo" || list[1].Slug != "second" || list[1].GitURL == "" {
		t.Fatalf("expected only the owner's projects, got %+v", list)
	}

	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/projects/demo", ""); rec.Code != http.StatusOK {
		t.Errorf("get own project: status %d", rec.Code)
	}
	if rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/projects/theirs", ""); rec.Code != http.StatusNotFound {
		t.Errorf("get another user's project: status %d, want 404", rec.Code)
	}
}

func TestInternalAuthorize(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	h := NewInternalHandler(f.st, "")
	_, adminTok, _ := auth.CreateUser(context.Background(), f.st, "root@example.com", "", true)

	authorize := func(token, slug, action string) (int, models.AuthorizeResponse) {
		body, _ := json.Marshal(models.AuthorizeRequest{Token: token, Slug: slug, Action: action})
		rec := do(h, http.MethodPost, "/internal/authorize", string(body))
		var res models.AuthorizeResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}

	if code, res := authorize(f.owner, "demo", models.GitWrite); code != http.StatusOK || res.Email != "owner@example.com" {
		t.Fatalf("owner write: %d %+v", code, res)
	}
	if code, _ := authorize(f.owner, "demo", models.GitRead); code != http.StatusOK {
		t.Fatalf("owner read: %d", code)
	}
	if code, res := authorize(adminTok, "demo", models.GitWrite); code != http.StatusOK || res.Email != "root@example.com" {
		t.Fatalf("admin write: %d %+v", code, res)
	}

	tests := []struct {
		name, token, slug, action string
		want                      int
	}{
		{"non-owner", f.other, "demo", models.GitRead, http.StatusNotFound},
		{"unknown project", f.owner, "ghost", models.GitWrite, http.StatusNotFound},
		{"bad token", "appit_nope", "demo", models.GitRead, http.StatusUnauthorized},
		{"bad token, unknown project", "appit_nope", "ghost", models.GitRead, http.StatusUnauthorized},
		{"empty token", "", "demo", models.GitRead, http.StatusUnauthorized},
		{"bad action", f.owner, "demo", "admin", http.StatusBadRequest},
	}
	for _, tt := range tests {
		if code, _ := authorize(tt.token, tt.slug, tt.action); code != tt.want {
			t.Errorf("%s: status %d, want %d", tt.name, code, tt.want)
		}
	}

	// Disabling the owner blocks Git at once; enabling restores it.
	owner, _ := f.st.GetUserByEmail(context.Background(), "owner@example.com")
	ev := func(id, action string) *models.AuditEvent {
		return &models.AuditEvent{ID: id, ActorID: "usr_x", Action: action, TargetType: "user", TargetID: owner.ID}
	}
	if err := f.st.SetUserDisabled(context.Background(), owner.ID, true, ev("aud_1", models.AuditUserDisable)); err != nil {
		t.Fatal(err)
	}
	if code, _ := authorize(f.owner, "demo", models.GitRead); code != http.StatusUnauthorized {
		t.Errorf("disabled owner: status %d, want 401", code)
	}
	if err := f.st.SetUserDisabled(context.Background(), owner.ID, false, ev("aud_2", models.AuditUserEnable)); err != nil {
		t.Fatal(err)
	}
	if code, _ := authorize(f.owner, "demo", models.GitWrite); code != http.StatusOK {
		t.Errorf("re-enabled owner: status %d", code)
	}

}
