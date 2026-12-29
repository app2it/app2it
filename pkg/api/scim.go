package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// SCIM 2.0 provisioning server (RFC 7643/7644),
// shaped by the requests Okta sends. The identity provider creates, updates
// and deactivates users; deactivation disables, DELETE soft-deletes. Groups
// are stored but grant nothing until teams exist. Every change is audited
// with the actor "scim".

const (
	scimUserSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimGroupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimListSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimPatchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimActor       = "scim"
	scimMaxCount    = 1000
	scimDeleteNote  = "deprovisioned by SCIM"
)

type scimHandler struct {
	store store.Store
	base  string // https://api.<domain>/scim/v2
}

// NewSCIMHandler serves /scim/v2/. It answers 401 to everyone until an
// admin creates a SCIM token (POST /api/admin/scim/token).
func NewSCIMHandler(st store.Store, publicURL string) http.Handler {
	h := &scimHandler{store: st, base: strings.TrimSuffix(publicURL, "/") + "/scim/v2"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /scim/v2/ServiceProviderConfig", h.serviceProviderConfig)
	mux.HandleFunc("GET /scim/v2/ResourceTypes", h.resourceTypes)
	mux.HandleFunc("GET /scim/v2/Schemas", h.schemas)
	mux.HandleFunc("GET /scim/v2/Users", h.listUsers)
	mux.HandleFunc("POST /scim/v2/Users", h.createUser)
	mux.HandleFunc("GET /scim/v2/Users/{id}", h.getUser)
	mux.HandleFunc("PUT /scim/v2/Users/{id}", h.replaceUser)
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", h.patchUser)
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", h.deleteUser)
	mux.HandleFunc("GET /scim/v2/Groups", h.listGroups)
	mux.HandleFunc("POST /scim/v2/Groups", h.createGroup)
	mux.HandleFunc("GET /scim/v2/Groups/{id}", h.getGroup)
	mux.HandleFunc("PUT /scim/v2/Groups/{id}", h.replaceGroup)
	mux.HandleFunc("PATCH /scim/v2/Groups/{id}", h.patchGroup)
	mux.HandleFunc("DELETE /scim/v2/Groups/{id}", h.deleteGroup)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.authorized(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="app2it-scim"`)
			scimError(w, http.StatusUnauthorized, "", "invalid or missing SCIM token")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// SCIMTokenPrefix marks provisioning tokens, which are not user tokens.
const SCIMTokenPrefix = "app2it_scim_"

func (h *scimHandler) authorized(r *http.Request) bool {
	// Okta's catalog SCIM apps send the token either as a bearer token or as
	// the bare header value ("Header Auth"); accept both.
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	token, _ := strings.CutPrefix(header, "Bearer ")
	if !strings.HasPrefix(token, SCIMTokenPrefix) {
		return false
	}
	// The hash lookup is exact; stored hashes are of high-entropy tokens.
	_, err := h.store.AuthenticateSCIM(r.Context(), hashSecret(strings.TrimSpace(token)), time.Now())
	return err == nil
}

func scimJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func scimError(w http.ResponseWriter, status int, scimType, detail string) {
	body := map[string]any{"schemas": []string{scimErrorSchema}, "status": strconv.Itoa(status), "detail": detail}
	if scimType != "" {
		body["scimType"] = scimType
	}
	scimJSON(w, status, body)
}

func scimInternal(w http.ResponseWriter, what string, err error) {
	log.Printf("[scim] %s: %v", what, err)
	scimError(w, http.StatusInternalServerError, "", "internal error")
}

func scimEvent(r *http.Request, action, targetType, targetID string, detail map[string]string) *models.AuditEvent {
	return &models.AuditEvent{ID: ids.New("aud"), ActorID: scimActor, Source: clientIP(r),
		Action: action, TargetType: targetType, TargetID: targetID, Detail: detail}
}

// identityChange says which parts of a user's identity changed, not the values.
func identityChange(u *models.User, email, name string) map[string]string {
	var changed []string
	if email != u.Email {
		changed = append(changed, "email")
	}
	if name != u.Name {
		changed = append(changed, "name")
	}
	return map[string]string{"changed": strings.Join(changed, ",")}
}

// ---- Users ----

type scimName struct {
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	Formatted  string `json:"formatted,omitempty"`
}

type scimEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

type scimMeta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
	Location     string    `json:"location"`
}

type scimUser struct {
	Schemas     []string    `json:"schemas"`
	ID          string      `json:"id,omitempty"`
	ExternalID  string      `json:"externalId,omitempty"`
	UserName    string      `json:"userName"`
	Name        scimName    `json:"name"`
	DisplayName string      `json:"displayName,omitempty"`
	Emails      []scimEmail `json:"emails"`
	Active      bool        `json:"active"`
	Meta        *scimMeta   `json:"meta,omitempty"`
}

// desiredUser is the state the identity provider asks for.
type desiredUser struct {
	userName, externalID, givenName, familyName, displayName, email string
	active                                                          bool
}

func (d *desiredUser) fromResource(u scimUser) {
	d.userName, d.externalID, d.displayName, d.active = strings.TrimSpace(u.UserName), u.ExternalID, u.DisplayName, u.Active
	d.givenName, d.familyName = u.Name.GivenName, u.Name.FamilyName
	d.email = primaryEmail(u.Emails)
}

func primaryEmail(emails []scimEmail) string {
	for _, e := range emails {
		if e.Primary {
			return strings.TrimSpace(e.Value)
		}
	}
	for _, e := range emails {
		if e.Type == "work" || e.Type == "" {
			return strings.TrimSpace(e.Value)
		}
	}
	if len(emails) > 0 {
		return strings.TrimSpace(emails[0].Value)
	}
	return ""
}

// app2itName is the user's display name in app2it.
func (d *desiredUser) app2itName() string {
	if n := strings.TrimSpace(d.displayName); n != "" {
		return n
	}
	return strings.TrimSpace(d.givenName + " " + d.familyName)
}

// current loads a user as the identity provider sees it. Deleted users are
// gone as far as provisioning is concerned.
func (h *scimHandler) current(ctx context.Context, id string) (*models.User, desiredUser, error) {
	u, err := h.store.GetUserByID(ctx, id)
	if err == nil && (u.DeletedAt != nil || u.IsService) {
		err = store.ErrNotFound // provisioning never sees deleted users or service accounts
	}
	if err != nil {
		return nil, desiredUser{}, err
	}
	d := desiredUser{userName: u.Email, email: u.Email, displayName: u.Name, active: u.DisabledAt == nil}
	p, err := h.store.GetSCIMProfile(ctx, id)
	switch {
	case err == nil:
		d.userName, d.externalID, d.givenName, d.familyName = p.UserName, p.ExternalID, p.GivenName, p.FamilyName
	case !errors.Is(err, store.ErrNotFound):
		return nil, d, err
	}
	return u, d, nil
}

func (h *scimHandler) resource(u *models.User, d desiredUser) scimUser {
	return scimUser{Schemas: []string{scimUserSchema}, ID: u.ID, ExternalID: d.externalID, UserName: d.userName,
		Name:        scimName{GivenName: d.givenName, FamilyName: d.familyName, Formatted: d.app2itName()},
		DisplayName: u.Name, Emails: []scimEmail{{Value: u.Email, Type: "work", Primary: true}}, Active: u.DisabledAt == nil,
		Meta: &scimMeta{ResourceType: "User", Created: u.CreatedAt, LastModified: u.CreatedAt, Location: h.base + "/Users/" + u.ID}}
}

func (h *scimHandler) writeUser(w http.ResponseWriter, r *http.Request, status int, id string) {
	u, d, err := h.current(r.Context(), id)
	if err != nil {
		scimInternal(w, "reload user", err)
		return
	}
	scimJSON(w, status, h.resource(u, d))
}

// apply makes the user match want, auditing each change. It returns an HTTP
// status and message on failure.
func (h *scimHandler) apply(r *http.Request, u *models.User, have, want desiredUser) (int, string) {
	ctx := r.Context()
	if want.userName == "" {
		return http.StatusBadRequest, "userName is required"
	}
	email, err := auth.NormalizeEmail(want.email)
	if err != nil {
		return http.StatusBadRequest, "a valid work email address is required"
	}
	name := want.app2itName()
	if email != u.Email || name != u.Name {
		ev := scimEvent(r, models.AuditUserUpdate, "user", u.ID, identityChange(u, email, name))
		err := h.store.UpdateUserIdentity(ctx, u.ID, email, name, ev)
		if errors.Is(err, store.ErrAlreadyExists) {
			return http.StatusConflict, "another user has the email address " + email
		}
		if err != nil {
			log.Printf("[scim] update identity of %s: %v", u.ID, err)
			return http.StatusInternalServerError, "internal error"
		}
	}
	if want.userName != have.userName || want.externalID != have.externalID || want.givenName != have.givenName || want.familyName != have.familyName {
		err := h.store.SetSCIMProfile(ctx, &models.SCIMProfile{UserID: u.ID, UserName: want.userName,
			ExternalID: want.externalID, GivenName: want.givenName, FamilyName: want.familyName})
		if errors.Is(err, store.ErrAlreadyExists) {
			return http.StatusConflict, "another user has the userName " + want.userName
		}
		if err != nil {
			log.Printf("[scim] set profile of %s: %v", u.ID, err)
			return http.StatusInternalServerError, "internal error"
		}
	}
	if want.active != (u.DisabledAt == nil) {
		action := models.AuditUserEnable
		if !want.active {
			action = models.AuditUserDisable
		}
		if err := h.store.SetUserDisabled(ctx, u.ID, !want.active, scimEvent(r, action, "user", u.ID, nil)); err != nil {
			log.Printf("[scim] set active of %s: %v", u.ID, err)
			return http.StatusInternalServerError, "internal error"
		}
	}
	return 0, ""
}

// decodeSCIM reads a JSON request body (application/scim+json or json).
func decodeSCIM(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		scimError(w, http.StatusBadRequest, "invalidSyntax", "invalid JSON body")
		return false
	}
	return true
}

func (h *scimHandler) createUser(w http.ResponseWriter, r *http.Request) {
	var in scimUser
	in.Active = true // absent means active
	if !decodeSCIM(w, r, &in) {
		return
	}
	var want desiredUser
	want.fromResource(in)
	if want.email == "" && strings.Contains(want.userName, "@") {
		want.email = want.userName
	}
	email, err := auth.NormalizeEmail(want.email)
	if want.userName == "" || err != nil {
		scimError(w, http.StatusBadRequest, "invalidValue", "userName and a valid work email address are required")
		return
	}
	ctx := r.Context()
	if _, err := h.store.GetSCIMProfileByUserName(ctx, want.userName); err == nil {
		scimError(w, http.StatusConflict, "uniqueness", "a user with this userName already exists")
		return
	}

	// An account an admin created before provisioning is adopted by email,
	// so existing users keep their projects; a deleted one keeps its email.
	u, err := h.store.GetUserByEmail(ctx, email)
	switch {
	case err == nil:
		if u.DeletedAt != nil || u.IsService {
			scimError(w, http.StatusConflict, "uniqueness", "the email address belongs to a deleted app2it user or a service account")
			return
		}
		if _, err := h.store.GetSCIMProfile(ctx, u.ID); err == nil {
			scimError(w, http.StatusConflict, "uniqueness", "a user with this email address is already provisioned")
			return
		}
	case errors.Is(err, store.ErrNotFound):
		u = &models.User{ID: ids.New("usr"), Email: email, Name: want.app2itName()}
		if err := h.store.CreateUser(ctx, u); err != nil {
			scimInternal(w, "create user", err)
			return
		}
		recordAction(h.store, scimEvent(r, models.AuditUserCreate, "user", u.ID, map[string]string{"admin": "false"}))
		if u, err = h.store.GetUserByID(ctx, u.ID); err != nil {
			scimInternal(w, "reload user", err)
			return
		}
	default:
		scimInternal(w, "look up user", err)
		return
	}
	have := desiredUser{userName: "\x00", email: u.Email, displayName: u.Name, active: u.DisabledAt == nil} // force the profile write
	want.email = email
	if status, msg := h.apply(r, u, have, want); status != 0 {
		scimError(w, status, "", msg)
		return
	}
	h.writeUser(w, r, http.StatusCreated, u.ID)
}

func (h *scimHandler) getUser(w http.ResponseWriter, r *http.Request) {
	u, d, err := h.current(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		scimError(w, http.StatusNotFound, "", "user not found")
		return
	}
	if err != nil {
		scimInternal(w, "get user", err)
		return
	}
	scimJSON(w, http.StatusOK, h.resource(u, d))
}

func (h *scimHandler) replaceUser(w http.ResponseWriter, r *http.Request) {
	u, have, err := h.current(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		scimError(w, http.StatusNotFound, "", "user not found")
		return
	}
	if err != nil {
		scimInternal(w, "get user", err)
		return
	}
	in := scimUser{Active: true}
	if !decodeSCIM(w, r, &in) {
		return
	}
	var want desiredUser
	want.fromResource(in)
	if want.email == "" {
		want.email = have.email
	}
	if status, msg := h.apply(r, u, have, want); status != 0 {
		scimError(w, status, "", msg)
		return
	}
	h.writeUser(w, r, http.StatusOK, u.ID)
}

type scimPatch struct {
	Schemas    []string `json:"schemas"`
	Operations []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	} `json:"Operations"`
}

// scimBool accepts true, false and the strings Entra ID sends ("True").
func scimBool(raw json.RawMessage) (bool, error) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strconv.ParseBool(strings.ToLower(s))
	}
	return false, errors.New("not a boolean")
}

func scimString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

var workEmailPath = regexp.MustCompile(`^emails(\[type eq "work"\])?(\.value)?$`)

// setUserAttr applies one attribute of a PATCH to d. Unknown attributes are
// ignored, so provisioning is not blocked by fields app2it does not keep.
func setUserAttr(d *desiredUser, path string, raw json.RawMessage, remove bool) error {
	str := func() string {
		if remove {
			return ""
		}
		return scimString(raw)
	}
	switch p := strings.TrimSpace(path); {
	case strings.EqualFold(p, "active"):
		if remove {
			return errors.New("active cannot be removed")
		}
		b, err := scimBool(raw)
		if err != nil {
			return fmt.Errorf("active: %w", err)
		}
		d.active = b
	case strings.EqualFold(p, "userName"):
		d.userName = str()
	case strings.EqualFold(p, "externalId"):
		d.externalID = str()
	case strings.EqualFold(p, "displayName"):
		d.displayName = str()
	case strings.EqualFold(p, "name.givenName"):
		d.givenName = str()
	case strings.EqualFold(p, "name.familyName"):
		d.familyName = str()
	case strings.EqualFold(p, "name"):
		var n scimName
		if !remove && json.Unmarshal(raw, &n) != nil {
			return errors.New("name must be an object")
		}
		d.givenName, d.familyName = n.GivenName, n.FamilyName
	case workEmailPath.MatchString(p):
		if remove {
			return errors.New("the work email cannot be removed")
		}
		if strings.HasSuffix(p, ".value") {
			d.email = scimString(raw)
			break
		}
		var emails []scimEmail
		if json.Unmarshal(raw, &emails) != nil {
			return errors.New("emails must be a list")
		}
		if e := primaryEmail(emails); e != "" {
			d.email = e
		}
	}
	return nil
}

func (h *scimHandler) patchUser(w http.ResponseWriter, r *http.Request) {
	u, have, err := h.current(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		scimError(w, http.StatusNotFound, "", "user not found")
		return
	}
	if err != nil {
		scimInternal(w, "get user", err)
		return
	}
	var patch scimPatch
	if !decodeSCIM(w, r, &patch) {
		return
	}
	want := have
	for _, op := range patch.Operations {
		kind := strings.ToLower(op.Op)
		if kind != "add" && kind != "replace" && kind != "remove" {
			scimError(w, http.StatusBadRequest, "invalidSyntax", "unknown op "+op.Op)
			return
		}
		if op.Path != "" {
			if err := setUserAttr(&want, op.Path, op.Value, kind == "remove"); err != nil {
				scimError(w, http.StatusBadRequest, "invalidValue", err.Error())
				return
			}
			continue
		}
		// No path: the value is an object of attributes (Okta: {"active": false}).
		var attrs map[string]json.RawMessage
		if kind == "remove" || json.Unmarshal(op.Value, &attrs) != nil {
			scimError(w, http.StatusBadRequest, "noTarget", "an operation without a path needs an object value")
			return
		}
		keys := make([]string, 0, len(attrs))
		for k := range attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := setUserAttr(&want, k, attrs[k], false); err != nil {
				scimError(w, http.StatusBadRequest, "invalidValue", err.Error())
				return
			}
		}
	}
	if status, msg := h.apply(r, u, have, want); status != 0 {
		scimError(w, status, "", msg)
		return
	}
	h.writeUser(w, r, http.StatusOK, u.ID)
}

func (h *scimHandler) deleteUser(w http.ResponseWriter, r *http.Request) {
	u, _, err := h.current(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		scimError(w, http.StatusNotFound, "", "user not found")
		return
	}
	if err != nil {
		scimInternal(w, "get user", err)
		return
	}
	ev := scimEvent(r, models.AuditUserDelete, "user", u.ID, map[string]string{"reason": scimDeleteNote})
	if err := h.store.SoftDeleteUser(r.Context(), u.ID, scimDeleteNote, ev); err != nil && !errors.Is(err, store.ErrNotFound) {
		scimInternal(w, "delete user", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Lists and filters ----

var scimEqFilter = regexp.MustCompile(`^\s*(\w+(?:\.\w+)?)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// parseFilter supports `<attribute> eq "<value>"`, which is what identity
// providers send to look a resource up.
func parseFilter(f string) (attr, value string, err error) {
	if strings.TrimSpace(f) == "" {
		return "", "", nil
	}
	m := scimEqFilter.FindStringSubmatch(f)
	if m == nil {
		return "", "", errors.New(`only filters of the form attribute eq "value" are supported`)
	}
	value, err = strconv.Unquote(`"` + m[2] + `"`)
	return strings.ToLower(m[1]), value, err
}

// scimPage returns the 1-based startIndex and count of a list request.
func scimPage(r *http.Request) (int, int) {
	start, err := strconv.Atoi(r.URL.Query().Get("startIndex"))
	if err != nil || start < 1 {
		start = 1
	}
	count, err := strconv.Atoi(r.URL.Query().Get("count"))
	if err != nil || count < 0 {
		count = 100
	}
	if count > scimMaxCount {
		count = scimMaxCount
	}
	return start, count
}

func listResponse[T any](w http.ResponseWriter, r *http.Request, all []T) {
	start, count := scimPage(r)
	from := min(start-1, len(all))
	to := min(from+count, len(all))
	resources := all[from:to]
	if resources == nil {
		resources = []T{}
	}
	scimJSON(w, http.StatusOK, map[string]any{"schemas": []string{scimListSchema}, "totalResults": len(all),
		"startIndex": start, "itemsPerPage": len(resources), "Resources": resources})
}

func (h *scimHandler) listUsers(w http.ResponseWriter, r *http.Request) {
	attr, value, err := parseFilter(r.URL.Query().Get("filter"))
	if err == nil && attr != "" && attr != "username" && attr != "externalid" && attr != "emails.value" {
		err = errors.New("users can be filtered by userName, externalId or emails.value")
	}
	if err != nil {
		scimError(w, http.StatusBadRequest, "invalidFilter", err.Error())
		return
	}
	users, err := h.store.ListUsers(r.Context(), false)
	if err != nil {
		scimInternal(w, "list users", err)
		return
	}
	out := []scimUser{}
	for _, u := range users {
		if u.IsService {
			continue
		}
		_, d, err := h.current(r.Context(), u.ID)
		if err != nil {
			scimInternal(w, "load user", err)
			return
		}
		match := attr == "" ||
			(attr == "username" && strings.EqualFold(d.userName, value)) ||
			(attr == "externalid" && d.externalID == value) ||
			(attr == "emails.value" && strings.EqualFold(u.Email, value))
		if match {
			out = append(out, h.resource(u, d))
		}
	}
	listResponse(w, r, out)
}

// ---- Groups ----

type scimMember struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Ref     string `json:"$ref,omitempty"`
}

type scimGroup struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id,omitempty"`
	ExternalID  string       `json:"externalId,omitempty"`
	DisplayName string       `json:"displayName"`
	Members     []scimMember `json:"members"`
	Meta        *scimMeta    `json:"meta,omitempty"`
}

func (h *scimHandler) groupResource(ctx context.Context, g *models.SCIMGroup) scimGroup {
	members := []scimMember{}
	for _, id := range g.MemberIDs {
		m := scimMember{Value: id, Ref: h.base + "/Users/" + id}
		if u, err := h.store.GetUserByID(ctx, id); err == nil {
			m.Display = u.Email
		}
		members = append(members, m)
	}
	return scimGroup{Schemas: []string{scimGroupSchema}, ID: g.ID, ExternalID: g.ExternalID, DisplayName: g.DisplayName,
		Members: members, Meta: &scimMeta{ResourceType: "Group", Created: g.CreatedAt, LastModified: g.UpdatedAt, Location: h.base + "/Groups/" + g.ID}}
}

// liveMembers keeps the members that are app2it users; others (unknown, or
// deleted since) are dropped and logged rather than failing provisioning.
func (h *scimHandler) liveMembers(ctx context.Context, members []scimMember) []string {
	var out []string
	for _, m := range members {
		if u, err := h.store.GetUserByID(ctx, m.Value); err == nil && u.DeletedAt == nil {
			out = append(out, u.ID)
		} else {
			log.Printf("[scim] ignoring group member %q: not an app2it user", m.Value)
		}
	}
	return out
}

func (h *scimHandler) saveGroup(w http.ResponseWriter, r *http.Request, g *models.SCIMGroup, create bool) {
	g.DisplayName = strings.TrimSpace(g.DisplayName)
	if g.DisplayName == "" {
		scimError(w, http.StatusBadRequest, "invalidValue", "displayName is required")
		return
	}
	var err error
	action, status := models.AuditGroupUpdate, http.StatusOK
	if create {
		action, status = models.AuditGroupCreate, http.StatusCreated
		err = h.store.CreateSCIMGroup(r.Context(), g)
	} else {
		err = h.store.UpdateSCIMGroup(r.Context(), g)
	}
	switch {
	case errors.Is(err, store.ErrAlreadyExists):
		scimError(w, http.StatusConflict, "uniqueness", "a group with this displayName already exists")
		return
	case errors.Is(err, store.ErrNotFound):
		scimError(w, http.StatusNotFound, "", "group or member not found")
		return
	case err != nil:
		scimInternal(w, "save group", err)
		return
	}
	recordAction(h.store, scimEvent(r, action, "group", g.ID,
		map[string]string{"name": g.DisplayName, "members": strconv.Itoa(len(g.MemberIDs))}))
	saved, err := h.store.GetSCIMGroup(r.Context(), g.ID)
	if err != nil {
		scimInternal(w, "reload group", err)
		return
	}
	scimJSON(w, status, h.groupResource(r.Context(), saved))
}

func (h *scimHandler) createGroup(w http.ResponseWriter, r *http.Request) {
	var in scimGroup
	if !decodeSCIM(w, r, &in) {
		return
	}
	now := time.Now()
	h.saveGroup(w, r, &models.SCIMGroup{ID: ids.New("grp"), DisplayName: in.DisplayName, ExternalID: in.ExternalID,
		CreatedAt: now, UpdatedAt: now, MemberIDs: h.liveMembers(r.Context(), in.Members)}, true)
}

func (h *scimHandler) loadGroup(w http.ResponseWriter, r *http.Request) *models.SCIMGroup {
	g, err := h.store.GetSCIMGroup(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		scimError(w, http.StatusNotFound, "", "group not found")
		return nil
	}
	if err != nil {
		scimInternal(w, "get group", err)
		return nil
	}
	return g
}

func (h *scimHandler) getGroup(w http.ResponseWriter, r *http.Request) {
	if g := h.loadGroup(w, r); g != nil {
		scimJSON(w, http.StatusOK, h.groupResource(r.Context(), g))
	}
}

func (h *scimHandler) replaceGroup(w http.ResponseWriter, r *http.Request) {
	g := h.loadGroup(w, r)
	if g == nil {
		return
	}
	var in scimGroup
	if !decodeSCIM(w, r, &in) {
		return
	}
	g.DisplayName, g.ExternalID, g.MemberIDs = in.DisplayName, in.ExternalID, h.liveMembers(r.Context(), in.Members)
	h.saveGroup(w, r, g, false)
}

var memberFilterPath = regexp.MustCompile(`^members\[value eq "([^"]+)"\]$`)

func (h *scimHandler) patchGroup(w http.ResponseWriter, r *http.Request) {
	g := h.loadGroup(w, r)
	if g == nil {
		return
	}
	var patch scimPatch
	if !decodeSCIM(w, r, &patch) {
		return
	}
	members := map[string]bool{}
	for _, id := range g.MemberIDs {
		members[id] = true
	}
	memberList := func(raw json.RawMessage) ([]string, bool) {
		var ms []scimMember
		if json.Unmarshal(raw, &ms) != nil {
			return nil, false
		}
		return h.liveMembers(r.Context(), ms), true
	}
	for _, op := range patch.Operations {
		kind, path := strings.ToLower(op.Op), strings.TrimSpace(op.Path)
		switch {
		case path == "" && (kind == "replace" || kind == "add"):
			var attrs struct {
				DisplayName *string         `json:"displayName"`
				ExternalID  *string         `json:"externalId"`
				Members     json.RawMessage `json:"members"`
			}
			if json.Unmarshal(op.Value, &attrs) != nil {
				scimError(w, http.StatusBadRequest, "invalidValue", "the value must be an object")
				return
			}
			if attrs.DisplayName != nil {
				g.DisplayName = *attrs.DisplayName
			}
			if attrs.ExternalID != nil {
				g.ExternalID = *attrs.ExternalID
			}
			if attrs.Members != nil {
				ids, ok := memberList(attrs.Members)
				if !ok {
					scimError(w, http.StatusBadRequest, "invalidValue", "members must be a list")
					return
				}
				if kind == "replace" {
					members = map[string]bool{}
				}
				for _, id := range ids {
					members[id] = true
				}
			}
		case strings.EqualFold(path, "displayName") && kind != "remove":
			g.DisplayName = scimString(op.Value)
		case strings.EqualFold(path, "externalId"):
			g.ExternalID = ""
			if kind != "remove" {
				g.ExternalID = scimString(op.Value)
			}
		case strings.EqualFold(path, "members"):
			if kind == "remove" && len(op.Value) == 0 {
				members = map[string]bool{}
				break
			}
			ids, ok := memberList(op.Value)
			if !ok {
				scimError(w, http.StatusBadRequest, "invalidValue", "members must be a list")
				return
			}
			if kind == "replace" {
				members = map[string]bool{}
			}
			for _, id := range ids {
				members[id] = kind != "remove"
			}
		case kind == "remove" && memberFilterPath.MatchString(path):
			delete(members, memberFilterPath.FindStringSubmatch(path)[1])
		default:
			scimError(w, http.StatusBadRequest, "invalidPath", fmt.Sprintf("unsupported %s of %q", op.Op, op.Path))
			return
		}
	}
	g.MemberIDs = nil
	for id, in := range members {
		if in {
			g.MemberIDs = append(g.MemberIDs, id)
		}
	}
	sort.Strings(g.MemberIDs)
	h.saveGroup(w, r, g, false)
}

func (h *scimHandler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	g := h.loadGroup(w, r)
	if g == nil {
		return
	}
	if err := h.store.DeleteSCIMGroup(r.Context(), g.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		scimInternal(w, "delete group", err)
		return
	}
	recordAction(h.store, scimEvent(r, models.AuditGroupDelete, "group", g.ID, map[string]string{"name": g.DisplayName}))
	w.WriteHeader(http.StatusNoContent)
}

func (h *scimHandler) listGroups(w http.ResponseWriter, r *http.Request) {
	attr, value, err := parseFilter(r.URL.Query().Get("filter"))
	if err == nil && attr != "" && attr != "displayname" && attr != "externalid" {
		err = errors.New("groups can be filtered by displayName or externalId")
	}
	if err != nil {
		scimError(w, http.StatusBadRequest, "invalidFilter", err.Error())
		return
	}
	groups, err := h.store.ListSCIMGroups(r.Context())
	if err != nil {
		scimInternal(w, "list groups", err)
		return
	}
	excludeMembers := strings.Contains(r.URL.Query().Get("excludedAttributes"), "members")
	out := []scimGroup{}
	for _, g := range groups {
		if attr == "" || (attr == "displayname" && strings.EqualFold(g.DisplayName, value)) || (attr == "externalid" && g.ExternalID == value) {
			res := h.groupResource(r.Context(), g)
			if excludeMembers {
				res.Members = nil
			}
			out = append(out, res)
		}
	}
	listResponse(w, r, out)
}

// ---- Discovery ----

func (h *scimHandler) serviceProviderConfig(w http.ResponseWriter, _ *http.Request) {
	scimJSON(w, http.StatusOK, map[string]any{
		"schemas":          []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"documentationUri": "https://app2it.com/docs/administrators/scim/",
		"patch":            map[string]bool{"supported": true},
		"bulk":             map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{"supported": true, "maxResults": scimMaxCount},
		"changePassword":   map[string]bool{"supported": false},
		"sort":             map[string]bool{"supported": false},
		"etag":             map[string]bool{"supported": false},
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "A token from app2it admin scim-token", "primary": true}},
	})
}

func (h *scimHandler) resourceTypes(w http.ResponseWriter, r *http.Request) {
	types := []map[string]any{
		{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "User", "name": "User", "endpoint": "/Users", "schema": scimUserSchema},
		{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": "Group", "name": "Group", "endpoint": "/Groups", "schema": scimGroupSchema},
	}
	listResponse(w, r, types)
}

func (h *scimHandler) schemas(w http.ResponseWriter, r *http.Request) {
	attr := func(name, typ string, required bool) map[string]any {
		return map[string]any{"name": name, "type": typ, "multiValued": false, "required": required,
			"caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "none"}
	}
	listResponse(w, r, []map[string]any{
		{"id": scimUserSchema, "name": "User", "attributes": []map[string]any{
			attr("userName", "string", true), attr("externalId", "string", false), attr("displayName", "string", false),
			attr("active", "boolean", false), attr("name", "complex", false), attr("emails", "complex", true)}},
		{"id": scimGroupSchema, "name": "Group", "attributes": []map[string]any{
			attr("displayName", "string", true), attr("externalId", "string", false), attr("members", "complex", false)}},
	})
}
