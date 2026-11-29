package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func envList(t *testing.T, h http.Handler) []models.EnvVarView {
	t.Helper()
	rec := do(h, http.MethodGet, "/api/projects/demo/env", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list env: %d %s", rec.Code, rec.Body)
	}
	var vars []models.EnvVarView
	if err := json.Unmarshal(rec.Body.Bytes(), &vars); err != nil {
		t.Fatal(err)
	}
	return vars
}

func TestEnvLifecycle(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)

	if got := envList(t, owner); len(got) != 0 {
		t.Fatalf("new project should have no variables, got %+v", got)
	}

	rec := do(owner, http.MethodPost, "/api/projects/demo/env",
		`[{"key":"NODE_ENV","value":"production"},{"key":"STRIPE_KEY","value":"sk_live_123","secret":true}]`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "sk_live_123") {
		t.Fatal("secret value returned by set")
	}

	vars := envList(t, owner)
	if len(vars) != 2 || vars[0].Key != "NODE_ENV" || vars[0].Value != "production" || vars[0].Secret {
		t.Fatalf("unexpected variables %+v", vars)
	}
	if vars[1].Key != "STRIPE_KEY" || !vars[1].Secret || vars[1].Value != "" {
		t.Fatalf("secret must be listed without its value: %+v", vars[1])
	}

	// The real value is stored for builds and deploys.
	stored, _ := f.st.GetEnvVarsByProject(t.Context(), "prj_1")
	if stored[1].Value != "sk_live_123" {
		t.Fatalf("stored secret = %q", stored[1].Value)
	}

	// Setting an existing key replaces it, including its secret flag.
	if rec := do(owner, http.MethodPost, "/api/projects/demo/env", `[{"key":"NODE_ENV","value":"staging","secret":true}]`); rec.Code != http.StatusOK {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if v := envList(t, owner)[0]; !v.Secret || v.Value != "" {
		t.Fatalf("replaced variable = %+v", v)
	}

	if rec := do(owner, http.MethodDelete, "/api/projects/demo/env/NODE_ENV", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := do(owner, http.MethodDelete, "/api/projects/demo/env/NODE_ENV", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing: %d", rec.Code)
	}
	if got := envList(t, owner); len(got) != 1 || got[0].Key != "STRIPE_KEY" {
		t.Fatalf("after delete: %+v", got)
	}
}

func TestEnvValidation(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)
	tests := []struct {
		name, body, wantErr string
	}{
		{"empty", `[]`, "no variables"},
		{"no body", ``, "no variables"},
		{"bad name", `[{"key":"1ABC","value":"x"}]`, "invalid variable name"},
		{"dash in name", `[{"key":"MY-VAR","value":"x"}]`, "invalid variable name"},
		{"PORT", `[{"key":"PORT","value":"8080"}]`, "PORT is reserved"},
		{"AWS prefix", `[{"key":"aws_region","value":"x"}]`, "reserved"},
		{"duplicate", `[{"key":"A","value":"1"},{"key":"A","value":"2"}]`, "more than once"},
		{"value too large", `[{"key":"BIG","value":"` + strings.Repeat("x", maxEnvValueBytes+1) + `"}]`, "too large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(owner, http.MethodPost, "/api/projects/demo/env", tt.body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tt.wantErr) {
				t.Fatalf("status %d body %s, want 400 mentioning %q", rec.Code, rec.Body, tt.wantErr)
			}
		})
	}

	// A bad entry rejects the whole batch.
	do(owner, http.MethodPost, "/api/projects/demo/env", `[{"key":"GOOD","value":"1"},{"key":"PORT","value":"1"}]`)
	if got := envList(t, owner); len(got) != 0 {
		t.Fatalf("partial batch was written: %+v", got)
	}

	// Total size across existing and new variables is capped.
	var parts []string
	for i := range 3 {
		parts = append(parts, fmt.Sprintf(`{"key":"V%d","value":"%s"}`, i, strings.Repeat("x", 30<<10)))
	}
	if rec := do(owner, http.MethodPost, "/api/projects/demo/env", "["+strings.Join(parts, ",")+"]"); rec.Code != http.StatusBadRequest {
		t.Fatalf("over the total limit: %d", rec.Code)
	}
}

func TestEnvRequiresAccess(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	other := withToken(f.h, f.other)
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/projects/demo/env", ""},
		{http.MethodPost, "/api/projects/demo/env", `[{"key":"A","value":"1"}]`},
		{http.MethodDelete, "/api/projects/demo/env/A", ""},
	} {
		if rec := do(other, req.method, req.path, req.body); rec.Code != http.StatusNotFound {
			t.Errorf("non-owner %s %s: %d, want 404", req.method, req.path, rec.Code)
		}
	}
}

func TestEnvRefusesApp2itPrefix(t *testing.T) {
	for _, key := range []string{"APP2IT_ISSUER", "app2it_project_id", "APP2IT_ANYTHING"} {
		if err := validateEnvKey(key); err == nil || !strings.Contains(err.Error(), "APP2IT_") {
			t.Errorf("%s: %v", key, err)
		}
	}
	for _, key := range []string{"MY_APP2IT_URL", "APPIT_ISSUER"} {
		if err := validateEnvKey(key); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}
