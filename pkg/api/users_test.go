package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/appit-platform/appit/pkg/models"
)

func TestMe(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	rec := do(withToken(f.h, f.owner), http.MethodGet, "/api/me", "")
	var u models.User
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &u) != nil || u.Email != "owner@example.com" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestTokenLifecycle(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)

	if rec := do(owner, http.MethodPost, "/api/tokens", `{"name":"  "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank name: status %d", rec.Code)
	}
	rec := do(owner, http.MethodPost, "/api/tokens", `{"name":"ci"}`)
	var created models.CreateTokenResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil {
		t.Fatalf("create: status %d: %s", rec.Code, rec.Body)
	}
	if created.APIToken.Name != "ci" || created.APIToken.Prefix != created.Token[:12] {
		t.Fatalf("unexpected token %+v", created)
	}

	// The new token works, and listings never include hashes or plaintext.
	rec = do(withToken(f.h, created.Token), http.MethodGet, "/api/tokens", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list with new token: status %d", rec.Code)
	}
	var listed []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if len(listed) != 2 {
		t.Fatalf("expected initial + ci tokens, got %d", len(listed))
	}
	for _, tok := range listed {
		if _, ok := tok["token_hash"]; ok {
			t.Fatal("listing exposes token_hash")
		}
	}

	// Other users cannot revoke it; the owner can, and it stops working.
	path := "/api/tokens/" + created.APIToken.ID
	if rec := do(withToken(f.h, f.other), http.MethodDelete, path, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("other user revoke: status %d, want 404", rec.Code)
	}
	if rec := do(owner, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d", rec.Code)
	}
	if rec := do(withToken(f.h, created.Token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: status %d, want 401", rec.Code)
	}
}

func TestAdminCreateUser(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin := withToken(f.h, f.adminToken)

	if rec := do(withToken(f.h, f.owner), http.MethodPost, "/api/admin/users", `{"email":"new@example.com"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: status %d, want 403", rec.Code)
	}
	rec := do(admin, http.MethodPost, "/api/admin/users", `{"email":"  New@Example.com ","name":"New"}`)
	var created models.CreateUserResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil {
		t.Fatalf("create: status %d: %s", rec.Code, rec.Body)
	}
	if created.User.Email != "new@example.com" || created.User.IsAdmin || created.Token == "" {
		t.Fatalf("unexpected response %+v", created)
	}
	if rec := do(withToken(f.h, created.Token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("new user's token: status %d", rec.Code)
	}

	if rec := do(admin, http.MethodPost, "/api/admin/users", `{"email":"new@example.com"}`); rec.Code != http.StatusConflict {
		t.Errorf("duplicate email: status %d, want 409", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/api/admin/users", `{"email":"not-an-email"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid email: status %d, want 400", rec.Code)
	}
}
