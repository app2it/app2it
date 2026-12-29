package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func TestTokenPolicy(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		name      string
		policy    TokenPolicy
		requested string
		personal  bool
		want      time.Duration // 0: never
		refused   bool
	}{
		{"default", TokenPolicy{SSO: true}, "", true, 90 * day, false},
		{"default for CI without SSO", TokenPolicy{}, "", false, 90 * day, false},
		{"sign-in token without SSO", TokenPolicy{}, "", true, 0, false},
		{"sign-in token without SSO, with a maximum", TokenPolicy{Max: 30 * day}, "", true, 0, false},
		{"default follows a shorter maximum", TokenPolicy{SSO: true, Max: 30 * day}, "", true, 30 * day, false},
		{"default under a longer maximum", TokenPolicy{SSO: true, Max: 200 * day}, "", true, 90 * day, false},
		{"asked", TokenPolicy{SSO: true}, "24h", true, day, false},
		{"asked without SSO", TokenPolicy{}, "24h", true, day, false},
		{"over the maximum", TokenPolicy{SSO: true, Max: 30 * day}, "721h", true, 0, true},
		{"over a year", TokenPolicy{SSO: true}, "9000h", true, 0, true},
		{"never", TokenPolicy{SSO: true}, "never", false, 0, false},
		{"never with a maximum", TokenPolicy{SSO: true, Max: 30 * day}, "never", true, 0, true},
		{"never for CI without SSO, with a maximum", TokenPolicy{Max: 30 * day}, "never", false, 0, true},
		{"nonsense", TokenPolicy{SSO: true}, "forever", true, 0, true},
	} {
		at, err := c.policy.expiry(c.requested, c.personal)
		if (err != nil) != c.refused {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if c.refused {
			continue
		}
		if (at == nil) != (c.want == 0) {
			t.Errorf("%s: expires %v, want %v", c.name, at, c.want)
		} else if at != nil && (time.Until(*at)-c.want).Abs() > time.Minute {
			t.Errorf("%s: lasts %v, want %v", c.name, time.Until(*at), c.want)
		}
	}
}

func TestTokensExpireByDefault(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	_, admin, err := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	if err != nil {
		t.Fatal(err)
	}
	h := withToken(NewHandler(st, &fakeResolver{}, "http://git.test", WithTokenPolicy(TokenPolicy{SSO: true, Max: 720 * time.Hour})), admin)
	within30Days := func(what string, tok *models.APIToken) {
		t.Helper()
		if tok == nil || tok.ExpiresAt == nil || time.Until(*tok.ExpiresAt) > 720*time.Hour {
			t.Errorf("%s: %+v", what, tok)
		}
	}
	created := decode[models.CreateTokenResponse](t, do(h, http.MethodPost, "/api/tokens", `{"name":"laptop"}`), http.StatusCreated)
	within30Days("created", &created.APIToken)
	user := decode[models.CreateUserResponse](t, do(h, http.MethodPost, "/api/admin/users", `{"email":"ada@example.com"}`), http.StatusCreated)
	first, _ := st.GetAPITokenByHash(ctx, auth.HashToken(user.Token))
	within30Days("first token", first)
	reset := decode[models.ResetTokensResponse](t, do(h, http.MethodPost, "/api/admin/users/ada@example.com/tokens/reset", `{"issue":true}`), http.StatusOK)
	within30Days("replacement", reset.APIToken)
	if res := do(h, http.MethodPost, "/api/tokens", `{"name":"x","expires_in":"never"}`); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "720h") {
		t.Errorf("never over a maximum: %d %s", res.Code, res.Body)
	}
}

func TestAdminTokenList(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	_, admin, _ := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	ada, adaToken, _ := auth.CreateUser(ctx, st, "ada@example.com", "Ada", false)
	long, past, soon := time.Now().Add(-100*24*time.Hour), time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for _, tok := range []*models.APIToken{
		{ID: "tok_unused", ExpiresAt: &soon, CreatedAt: long},
		{ID: "tok_idle", ExpiresAt: &soon, CreatedAt: long, LastUsedAt: &long},
		{ID: "tok_fine", ExpiresAt: &soon},
		{ID: "tok_expired", ExpiresAt: &past, CreatedAt: long},
	} {
		tok.UserID, tok.TokenHash = ada.ID, tok.ID
		if err := st.CreateAPIToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
		if tok.LastUsedAt != nil {
			if err := st.TouchAPIToken(ctx, tok.ID, *tok.LastUsedAt); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := NewHandler(st, &fakeResolver{}, "http://git.test")
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		path := "/api/admin/tokens"
		if method == http.MethodDelete {
			path += "/tok_fine"
		}
		if c := do(withToken(h, adaToken), method, path, "").Code; c != http.StatusForbidden {
			t.Errorf("%s by a builder: %d", method, c)
		}
	}
	res := do(withToken(h, admin), http.MethodGet, "/api/admin/tokens", "")
	if strings.Contains(res.Body.String(), "hash") {
		t.Error("the list shows token hashes")
	}
	got := map[string]string{}
	for _, tok := range decode[[]models.AdminToken](t, res, http.StatusOK) {
		if tok.UserID == ada.ID && tok.Name == "" {
			got[tok.ID] = tok.UserEmail + ":" + strings.Join(tok.Attention, ",")
		} else if len(tok.Attention) != 1 || tok.Attention[0] != "never expires" {
			t.Errorf("%s: attention %q", tok.ID, tok.Attention)
		}
	}
	want := map[string]string{"tok_unused": "ada@example.com:never used", "tok_idle": "ada@example.com:not used for 90 days", "tok_fine": "ada@example.com:"}
	if len(got) != len(want) {
		t.Errorf("tokens = %v", got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s = %q, want %q", id, got[id], w)
		}
	}
	if c := do(withToken(h, admin), http.MethodDelete, "/api/admin/tokens/tok_fine", "").Code; c != http.StatusNoContent {
		t.Fatalf("revoke: %d", c)
	}
	if c := do(withToken(h, admin), http.MethodDelete, "/api/admin/tokens/tok_fine", "").Code; c != http.StatusNotFound {
		t.Fatalf("revoke twice: %d", c)
	}
	events, _ := st.ListTargetAuditEvents(ctx, "token", "tok_fine", 5)
	if len(events) != 1 || events[0].Action != models.AuditTokenRevoke || events[0].Detail["user"] == "" || strings.Contains(events[0].Detail["user"], "@") {
		t.Errorf("audit = %+v", events)
	}
}
