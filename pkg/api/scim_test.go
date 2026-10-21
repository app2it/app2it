package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// The SCIM tests replay the requests Okta sends (DECISIONS.md D33): bodies
// follow Okta's SCIM 2.0 reference, including the PUT-based updates of App
// Integration Wizard apps and the PATCH-based ones of OIN apps.

type scimFixture struct {
	t      *testing.T
	st     *store.MemStore
	scim   http.Handler
	api    http.Handler
	admin  http.Handler
	token  string
	adminT string
	legacy *models.User
}

func newSCIMFixture(t *testing.T) *scimFixture {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	_, adminTok, _ := auth.CreateUser(ctx, st, "admin@example.com", "Admin", true)
	legacy, _, _ := auth.CreateUser(ctx, st, "legacy@example.com", "Legacy", false)
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_l", OwnerID: legacy.ID, Slug: "legacy-app"}); err != nil {
		t.Fatal(err)
	}
	api := NewHandler(st, &fakeResolver{}, "https://api.example.test")
	f := &scimFixture{t: t, st: st, scim: NewSCIMHandler(st, "https://api.example.test"), api: api,
		admin: withToken(api, adminTok), adminT: adminTok, legacy: legacy}
	res := decode[models.SCIMTokenResponse](t, do(f.admin, http.MethodPost, "/api/admin/scim/token", ""), http.StatusCreated)
	if res.BaseURL != "https://api.example.test/scim/v2" || !strings.HasPrefix(res.Token, SCIMTokenPrefix) {
		t.Fatalf("token response = %+v", res)
	}
	f.token = res.Token
	return f
}

// call sends a SCIM request as the identity provider.
func (f *scimFixture) call(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/scim+json")
	rec := httptest.NewRecorder()
	f.scim.ServeHTTP(rec, req)
	return rec
}

type listResult struct {
	Schemas      []string          `json:"schemas"`
	TotalResults int               `json:"totalResults"`
	StartIndex   int               `json:"startIndex"`
	ItemsPerPage int               `json:"itemsPerPage"`
	Resources    []json.RawMessage `json:"Resources"`
}

func oktaUser(userName, email, given, family string) string {
	return fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":%q,
		"name":{"givenName":%q,"familyName":%q},"emails":[{"primary":true,"value":%q,"type":"work"}],
		"displayName":"%s %s","locale":"en-US","externalId":"00u%s","groups":[],
		"password":"1mz050nq","active":true}`, userName, given, family, email, given, family, given)
}

func TestSCIMRequiresToken(t *testing.T) {
	f := newSCIMFixture(t)
	for _, token := range []string{"", "appit_scim_wrong", "appit_" + strings.Repeat("x", 43)} {
		req := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		f.scim.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), scimErrorSchema) {
			t.Errorf("token %q: %d %s", token, rec.Code, rec.Body)
		}
	}
	// A rotated token replaces the old one after a 24-hour overlap (D82);
	// revoking turns SCIM off at once.
	old := f.token
	current := decode[models.SCIMTokenResponse](t, do(f.admin, http.MethodPost, "/api/admin/scim/token", ""), http.StatusCreated).Token
	f.token = current
	if rec := f.call(http.MethodGet, "/scim/v2/Users", ""); rec.Code != http.StatusOK {
		t.Fatalf("new token: %d", rec.Code)
	}
	f.token = old
	if rec := f.call(http.MethodGet, "/scim/v2/Users", ""); rec.Code != http.StatusOK {
		t.Fatalf("old token during the rotation overlap: %d", rec.Code)
	}
	// User tokens never work for SCIM, even an admin's.
	if rec := do(withToken(f.scim, f.adminT), http.MethodGet, "/scim/v2/Users", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin user token on SCIM: %d", rec.Code)
	}
	if rec := do(f.admin, http.MethodDelete, "/api/admin/scim/token", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d", rec.Code)
	}
	for _, token := range []string{current, old} {
		f.token = token
		if rec := f.call(http.MethodGet, "/scim/v2/Users", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("token after revoke: %d", rec.Code)
		}
	}
}

func TestSCIMTokenAdministration(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	admin, other := withToken(f.h, f.adminToken), withToken(f.h, f.other)
	if c := do(other, http.MethodGet, "/api/admin/identity", "").Code; c != http.StatusForbidden {
		t.Fatalf("non-admin identity page: %d", c)
	}
	id := decode[AdminIdentity](t, do(admin, http.MethodGet, "/api/admin/identity", ""), http.StatusOK)
	if id.SCIM.State != "off" || len(id.SCIM.Tokens) != 0 || !strings.HasSuffix(id.SCIM.BaseURL, "/scim/v2") {
		t.Fatalf("identity before any token = %+v", id.SCIM)
	}
	if c := do(admin, http.MethodPost, "/api/admin/scim/token", `{"expires_in_days":45}`).Code; c != http.StatusBadRequest {
		t.Fatalf("unsupported lifetime: %d", c)
	}
	short := decode[models.SCIMTokenResponse](t, do(admin, http.MethodPost, "/api/admin/scim/token", `{"expires_in_days":30}`), http.StatusCreated)
	if short.ExpiresAt == nil || time.Until(*short.ExpiresAt) < 29*24*time.Hour {
		t.Fatalf("30-day token expires %v", short.ExpiresAt)
	}
	id = decode[AdminIdentity](t, do(admin, http.MethodGet, "/api/admin/identity", ""), http.StatusOK)
	if id.SCIM.State != "active" || len(id.SCIM.Tokens) != 1 || id.SCIM.Tokens[0].CreatedBy != "admin@example.com" || strings.Contains(id.SCIM.Tokens[0].Prefix, short.Token[20:]) {
		t.Fatalf("identity with one token = %+v", id.SCIM)
	}
	never := decode[models.SCIMTokenResponse](t, do(admin, http.MethodPost, "/api/admin/scim/token", `{"expires_in_days":0}`), http.StatusCreated)
	if never.ExpiresAt != nil {
		t.Fatalf("never-expiring token expires %v", never.ExpiresAt)
	}
	id = decode[AdminIdentity](t, do(admin, http.MethodGet, "/api/admin/identity", ""), http.StatusOK)
	if id.SCIM.State != "active" || id.SCIM.ExpiresAt != nil || len(id.SCIM.Tokens) != 2 {
		t.Fatalf("after rotating to a never-expiring token = %+v", id.SCIM)
	}
	if body := do(admin, http.MethodGet, "/api/admin/identity", "").Body.String(); strings.Contains(body, never.Token) || strings.Contains(body, "hash") {
		t.Fatalf("identity page leaks a token or hash: %s", body)
	}
}

func TestSCIMInfoStates(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	day := 24 * time.Hour
	for _, c := range []struct {
		name   string
		tokens []*models.SCIMToken
		want   string
	}{
		{"none", nil, "off"},
		{"revoked", []*models.SCIMToken{{RevokedAt: at(-time.Hour), CreatedAt: now}}, "off"},
		{"long", []*models.SCIMToken{{ExpiresAt: at(60 * day), CreatedAt: now}}, "active"},
		{"soon", []*models.SCIMToken{{ExpiresAt: at(10 * day), CreatedAt: now}}, "expiring"},
		{"never", []*models.SCIMToken{{CreatedAt: now}}, "active"},
		{"grace only", []*models.SCIMToken{{ExpiresAt: at(20 * time.Hour), CreatedAt: now.Add(-day)}, {RevokedAt: at(-time.Minute), CreatedAt: now}}, "expiring"},
	} {
		if got := scimInfo("u", c.tokens, now).State; got != c.want {
			t.Errorf("%s: state = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestSCIMOktaUserLifecycle(t *testing.T) {
	f := newSCIMFixture(t)
	ctx := context.Background()

	if rec := f.call(http.MethodGet, "/scim/v2/ServiceProviderConfig", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"patch":{"supported":true}`) {
		t.Fatalf("ServiceProviderConfig: %d %s", rec.Code, rec.Body)
	}

	// Okta looks the user up before creating it; counts are integers.
	lookup := `/scim/v2/Users?filter=userName%20eq%20%22ada%40example.com%22&startIndex=1&count=100`
	rec := f.call(http.MethodGet, lookup, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/scim+json" ||
		!strings.Contains(rec.Body.String(), `"totalResults":0`) || !strings.Contains(rec.Body.String(), `"Resources":[]`) {
		t.Fatalf("lookup before create: %d %s", rec.Code, rec.Body)
	}

	created := decode[scimUser](t, f.call(http.MethodPost, "/scim/v2/Users", oktaUser("ada@example.com", "ada@example.com", "Ada", "Lovelace")), http.StatusCreated)
	if created.ID == "" || !created.Active || created.UserName != "ada@example.com" || created.Emails[0].Value != "ada@example.com" ||
		created.Name.FamilyName != "Lovelace" || created.ExternalID != "00uAda" || created.Meta == nil {
		t.Fatalf("created = %+v", created)
	}
	u, err := f.st.GetUserByID(ctx, created.ID)
	if err != nil || u.IsAdmin || u.Name != "Ada Lovelace" {
		t.Fatalf("appit user = %+v, %v", u, err)
	}
	if tokens, _ := f.st.ListAPITokensByUser(ctx, u.ID); len(tokens) != 0 {
		t.Errorf("provisioning issued tokens: %+v", tokens)
	}
	if rec := f.call(http.MethodPost, "/scim/v2/Users", oktaUser("ada@example.com", "ada@example.com", "Ada", "Lovelace")); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"status":"409"`) {
		t.Fatalf("duplicate create: %d %s", rec.Code, rec.Body)
	}
	list := decode[listResult](t, f.call(http.MethodGet, lookup, ""), http.StatusOK)
	if list.TotalResults != 1 || list.ItemsPerPage != 1 || list.Schemas[0] != scimListSchema {
		t.Fatalf("lookup after create: %+v", list)
	}
	decode[scimUser](t, f.call(http.MethodGet, "/scim/v2/Users/"+created.ID, ""), http.StatusOK)
	if rec := f.call(http.MethodGet, "/scim/v2/Users/usr_nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown user: %d", rec.Code)
	}

	// App Integration Wizard apps update with PUT: a changed email moves the
	// appit account with it.
	put := decode[scimUser](t, f.call(http.MethodPut, "/scim/v2/Users/"+created.ID,
		oktaUser("ada@example.com", "ada.lovelace@example.com", "Ada", "King")), http.StatusOK)
	if put.Emails[0].Value != "ada.lovelace@example.com" || put.Name.FamilyName != "King" {
		t.Fatalf("after PUT: %+v", put)
	}
	if u, _ := f.st.GetUserByEmail(ctx, "ada.lovelace@example.com"); u == nil || u.ID != created.ID {
		t.Fatal("email change not applied")
	}

	// Deactivation (Okta's exact PATCH) disables the account at once.
	token, _, err := auth.IssueToken(ctx, f.st, created.ID, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	deactivate := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","value":{"active":false}}]}`
	if got := decode[scimUser](t, f.call(http.MethodPatch, "/scim/v2/Users/"+created.ID, deactivate), http.StatusOK); got.Active {
		t.Fatal("PATCH active=false left the user active")
	}
	if rec := do(withToken(f.api, token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("deactivated user's token: %d", rec.Code)
	}
	reactivate := strings.Replace(deactivate, "false", "true", 1)
	if got := decode[scimUser](t, f.call(http.MethodPatch, "/scim/v2/Users/"+created.ID, reactivate), http.StatusOK); !got.Active {
		t.Fatal("reactivation failed")
	}
	if rec := do(withToken(f.api, token), http.MethodGet, "/api/me", ""); rec.Code != http.StatusOK {
		t.Fatalf("reactivated user's token: %d", rec.Code)
	}
	// Entra ID sends a path and a string boolean.
	entra := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"},
		{"op":"replace","path":"name.givenName","value":"Augusta"},{"op":"replace","path":"emails[type eq \"work\"].value","value":"augusta@example.com"}]}`
	if got := decode[scimUser](t, f.call(http.MethodPatch, "/scim/v2/Users/"+created.ID, entra), http.StatusOK); got.Active || got.Name.GivenName != "Augusta" || got.Emails[0].Value != "augusta@example.com" {
		t.Fatalf("Entra-style PATCH: %+v", got)
	}
	if rec := f.call(http.MethodPatch, "/scim/v2/Users/"+created.ID, `{"Operations":[{"op":"move","path":"active"}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown op: %d", rec.Code)
	}

	// An account an admin created before provisioning is adopted by email,
	// keeping its projects.
	adopted := decode[scimUser](t, f.call(http.MethodPost, "/scim/v2/Users", oktaUser("legacy.user", "LEGACY@example.com", "Leg", "Acy")), http.StatusCreated)
	if adopted.ID != f.legacy.ID || adopted.UserName != "legacy.user" {
		t.Fatalf("adoption: %+v", adopted)
	}
	if p, _ := f.st.GetProjectBySlug(ctx, "legacy-app"); p.OwnerID != f.legacy.ID {
		t.Fatal("adoption changed project ownership")
	}
	if rec := f.call(http.MethodPost, "/scim/v2/Users", oktaUser("other.name", "legacy@example.com", "L", "A")); rec.Code != http.StatusConflict {
		t.Fatalf("second provisioning of the same email: %d", rec.Code)
	}

	// Pages of users, in a stable order.
	page := decode[listResult](t, f.call(http.MethodGet, "/scim/v2/Users?startIndex=2&count=2", ""), http.StatusOK)
	if page.TotalResults != 3 || page.StartIndex != 2 || page.ItemsPerPage != 2 {
		t.Fatalf("page: %+v", page)
	}
	if rec := f.call(http.MethodGet, `/scim/v2/Users?filter=userName%20sw%20%22a%22`, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalidFilter") {
		t.Fatalf("unsupported filter: %d %s", rec.Code, rec.Body)
	}

	// Okta never deletes users, but other providers do: a soft delete.
	if rec := f.call(http.MethodDelete, "/scim/v2/Users/"+created.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := f.call(http.MethodGet, "/scim/v2/Users/"+created.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted user: %d", rec.Code)
	}
	if u, _ := f.st.GetUserByID(ctx, created.ID); u.DeletedAt == nil || u.DeletedBy != "scim" || u.DeleteReason != scimDeleteNote {
		t.Fatalf("soft delete: %+v", u)
	}

	events := decode[[]*models.AuditEvent](t, do(f.admin, http.MethodGet, "/api/admin/audit", ""), http.StatusOK)
	if _, err := models.VerifyAuditChain(events, 0, ""); err != nil {
		t.Fatal(err)
	}
	var scimActions []string
	for _, e := range events {
		if e.ActorID == "scim" {
			scimActions = append(scimActions, e.Action)
		}
	}
	want := "user.create,user.update,user.disable,user.enable,user.update,user.disable,user.update,user.delete"
	if strings.Join(scimActions, ",") != want {
		t.Errorf("SCIM audit actions:\n got %v\nwant %s", scimActions, want)
	}
}

func TestSCIMOktaGroups(t *testing.T) {
	f := newSCIMFixture(t)
	ada := decode[scimUser](t, f.call(http.MethodPost, "/scim/v2/Users", oktaUser("ada@example.com", "ada@example.com", "Ada", "L")), http.StatusCreated)
	bob := decode[scimUser](t, f.call(http.MethodPost, "/scim/v2/Users", oktaUser("bob@example.com", "bob@example.com", "Bob", "B")), http.StatusCreated)

	lookup := `/scim/v2/Groups?filter=displayName%20eq%20%22Platform%22&startIndex=1&count=100`
	if l := decode[listResult](t, f.call(http.MethodGet, lookup, ""), http.StatusOK); l.TotalResults != 0 {
		t.Fatalf("lookup before create: %+v", l)
	}
	g := decode[scimGroup](t, f.call(http.MethodPost, "/scim/v2/Groups", fmt.Sprintf(
		`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Platform","members":[{"value":%q,"display":"ada@example.com"}]}`, ada.ID)), http.StatusCreated)
	if g.ID == "" || len(g.Members) != 1 || g.Members[0].Value != ada.ID || g.Members[0].Display != "ada@example.com" {
		t.Fatalf("created group: %+v", g)
	}
	if rec := f.call(http.MethodPost, "/scim/v2/Groups", `{"displayName":"platform"}`); rec.Code != http.StatusCreated {
		// Display names differ only in case are distinct groups in appit;
		// lookups are case-insensitive, as below.
		t.Fatalf("second group: %d %s", rec.Code, rec.Body)
	}
	if l := decode[listResult](t, f.call(http.MethodGet, lookup, ""), http.StatusOK); l.TotalResults != 2 {
		t.Fatalf("case-insensitive lookup: %+v", l)
	}

	// Okta's membership PATCH: remove one member, add another.
	patch := fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[
		{"op":"remove","path":"members[value eq \"%s\"]"},
		{"op":"add","path":"members","value":[{"value":%q,"display":"bob@example.com"},{"value":"usr_unknown"}]}]}`, ada.ID, bob.ID)
	got := decode[scimGroup](t, f.call(http.MethodPatch, "/scim/v2/Groups/"+g.ID, patch), http.StatusOK)
	if len(got.Members) != 1 || got.Members[0].Value != bob.ID {
		t.Fatalf("after membership PATCH: %+v", got.Members)
	}
	// Okta's rename.
	rename := fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","value":{"id":%q,"displayName":"Platform Team"}}]}`, g.ID)
	if got := decode[scimGroup](t, f.call(http.MethodPatch, "/scim/v2/Groups/"+g.ID, rename), http.StatusOK); got.DisplayName != "Platform Team" || len(got.Members) != 1 {
		t.Fatalf("after rename: %+v", got)
	}
	// App Integration Wizard: PUT with the full membership.
	put := fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Platform Team","members":[{"value":%q},{"value":%q}]}`, ada.ID, bob.ID)
	if got := decode[scimGroup](t, f.call(http.MethodPut, "/scim/v2/Groups/"+g.ID, put), http.StatusOK); len(got.Members) != 2 {
		t.Fatalf("after PUT: %+v", got)
	}
	// A user deleted by the provider leaves its groups.
	f.call(http.MethodDelete, "/scim/v2/Users/"+ada.ID, "")
	if got := decode[scimGroup](t, f.call(http.MethodGet, "/scim/v2/Groups/"+g.ID, ""), http.StatusOK); len(got.Members) != 1 || got.Members[0].Value != bob.ID {
		t.Fatalf("after deleting a member: %+v", got.Members)
	}
	if rec := f.call(http.MethodPatch, "/scim/v2/Groups/"+g.ID, `{"Operations":[{"op":"replace","path":"owner","value":"x"}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unsupported path: %d", rec.Code)
	}
	if rec := f.call(http.MethodDelete, "/scim/v2/Groups/"+g.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete group: %d", rec.Code)
	}
	if rec := f.call(http.MethodGet, "/scim/v2/Groups/"+g.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted group: %d", rec.Code)
	}
	if got := auditActions(t, f.admin); !strings.Contains(strings.Join(got, ","), "group.create,group.create,group.update,group.update,group.update,user.delete,group.delete") {
		t.Errorf("audit = %v", got)
	}
}

func TestSCIMAcceptsABareHeaderToken(t *testing.T) {
	f := newSCIMFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
	req.Header.Set("Authorization", f.token)
	rec := httptest.NewRecorder()
	f.scim.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bare header token: %d %s", rec.Code, rec.Body)
	}
}
