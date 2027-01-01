package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Admin user management. Every change is written with an
// audit event in one store transaction; users are never removed.

const (
	maxDeleteReason   = 500
	defaultAuditLimit = 500
	maxAuditLimit     = 1000
)

// actsAsAdmin reports whether the request has a platform admin's powers. An
// admin's scoped token doesn't: it only works inside its projects.
func actsAsAdmin(r *http.Request) bool {
	u, tok := CurrentUser(r.Context()), CurrentToken(r.Context())
	return u != nil && u.IsAdmin && (tok == nil || !tok.Scoped())
}

// requireAdmin writes 403 and returns nil unless the caller is an admin.
func requireAdmin(w http.ResponseWriter, r *http.Request) *models.User {
	u := CurrentUser(r.Context())
	if !actsAsAdmin(r) {
		writeJSON(w, http.StatusForbidden, apiError{"admin access required"})
		return nil
	}
	return u
}

// clientIP is the address the request came from. Behind the load balancer or
// CloudFront, which append the address they saw to X-Forwarded-For, that is the last
// entry; earlier entries are whatever the client sent.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
			return last
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// auditEvent describes an action by the caller, for the store to seal.
func auditEvent(r *http.Request, action, targetType, targetID string, detail map[string]string) *models.AuditEvent {
	u := CurrentUser(r.Context())
	return &models.AuditEvent{ID: ids.New("aud"), ActorID: u.ID, Source: clientIP(r),
		Action: action, TargetType: targetType, TargetID: targetID, Detail: detail}
}

// recordAction appends the audit event of a completed action. Admin user
// changes are written in the same transaction as their event (store
// methods); other actions are recorded right after they succeed, and a
// failure to record is logged as an error rather than undoing the action.
func recordAction(st store.Store, ev *models.AuditEvent) {
	if err := st.AppendAuditEvent(context.Background(), ev); err != nil {
		log.Printf("[api] ERROR: %s by %s on %s %s succeeded but its audit event was not written: %v",
			ev.Action, ev.ActorID, ev.TargetType, ev.TargetID, err)
	}
}

// record is recordAction for an action by the caller of r.
func (h *handler) record(r *http.Request, action, targetType, targetID string, detail map[string]string) {
	recordAction(h.store, auditEvent(r, action, targetType, targetID, detail))
}

// lookupUser finds a user by email address (anything containing "@") or ID.
func (h *handler) lookupUser(ctx context.Context, ref string) (*models.User, error) {
	if strings.Contains(ref, "@") {
		email, err := auth.NormalizeEmail(ref)
		if err != nil {
			return nil, store.ErrNotFound
		}
		return h.store.GetUserByEmail(ctx, email)
	}
	return h.store.GetUserByID(ctx, ref)
}

// targetUser loads the user named in the URL, writing an error response and
// returning nil when it cannot.
func (h *handler) targetUser(w http.ResponseWriter, r *http.Request) *models.User {
	ref := r.PathValue("user")
	u, err := h.lookupUser(r.Context(), ref)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q not found", ref)})
		return nil
	}
	if err != nil {
		internalError(w, "look up user", err)
		return nil
	}
	return u
}

// notSelf writes 409 and returns false when the caller targets their own
// account, so an admin can never lock themselves (or the last admin) out.
func notSelf(w http.ResponseWriter, r *http.Request, target *models.User, what string) bool {
	if target.ID == CurrentUser(r.Context()).ID {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("you cannot %s your own account; ask another admin", what)})
		return false
	}
	return true
}

func internalError(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, store.ErrDisabled) { // disabled while the request was under way
		writeJSON(w, http.StatusConflict, apiError{"the project is disabled"})
		return
	}
	log.Printf("[api] %s: %v", what, err)
	writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
}

func (h *handler) summary(ctx context.Context, u *models.User, withProjects bool) (models.UserSummary, error) {
	s := models.UserSummary{User: *u, Status: u.Status()}
	projects, err := h.store.ListProjectsByOwner(ctx, u.ID)
	if err != nil {
		return s, err
	}
	s.ProjectCount = len(projects)
	if withProjects {
		for _, p := range projects {
			s.Projects = append(s.Projects, p.Slug)
		}
	}
	tokens, err := h.store.ListAPITokensByUser(ctx, u.ID)
	if err != nil {
		return s, err
	}
	for _, t := range tokens {
		if t.LastUsedAt != nil && (s.LastTokenUse == nil || t.LastUsedAt.After(*s.LastTokenUse)) {
			s.LastTokenUse = t.LastUsedAt
		}
	}
	return s, nil
}

// writeUser responds with the user's current summary.
func (h *handler) writeUser(w http.ResponseWriter, r *http.Request, id string) {
	u, err := h.store.GetUserByID(r.Context(), id)
	if err == nil {
		var s models.UserSummary
		if s, err = h.summary(r.Context(), u, true); err == nil {
			writeJSON(w, http.StatusOK, s)
			return
		}
	}
	internalError(w, "load user", err)
}

func (h *handler) listUsers(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	users, err := h.store.ListUsers(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		internalError(w, "list users", err)
		return
	}
	out := make([]models.UserSummary, 0, len(users))
	for _, u := range users {
		s, err := h.summary(r.Context(), u, false)
		if err != nil {
			internalError(w, "summarize user", err)
			return
		}
		out = append(out, s)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) showUser(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	if u := h.targetUser(w, r); u != nil {
		h.writeUser(w, r, u.ID)
	}
}

// setDisabled handles POST /api/admin/users/{user}/disable and /enable.
func (h *handler) setDisabled(disabled bool) http.HandlerFunc {
	action, verb := models.AuditUserEnable, "enable"
	if disabled {
		action, verb = models.AuditUserDisable, "disable"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if requireAdmin(w, r) == nil {
			return
		}
		u := h.targetUser(w, r)
		if u == nil || !notSelf(w, r, u, verb) {
			return
		}
		ev := auditEvent(r, action, "user", u.ID, nil)
		err := h.store.SetUserDisabled(r.Context(), u.ID, disabled, ev)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is deleted", u.Email)})
			return
		}
		if err != nil {
			internalError(w, verb+" user", err)
			return
		}
		log.Printf("[api] %s %sd user %s", ev.ActorID, verb, u.ID)
		h.writeUser(w, r, u.ID)
	}
}

func (h *handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.DeleteUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	u := h.targetUser(w, r)
	if u == nil || !notSelf(w, r, u, "delete") {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > maxDeleteReason {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("a reason (up to %d characters) is required", maxDeleteReason)})
		return
	}
	ev := auditEvent(r, models.AuditUserDelete, "user", u.ID, map[string]string{"reason": reason})
	err := h.store.SoftDeleteUser(r.Context(), u.ID, reason, ev)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is already deleted", u.Email)})
		return
	}
	if err != nil {
		internalError(w, "delete user", err)
		return
	}
	log.Printf("[api] %s deleted user %s", ev.ActorID, u.ID)
	h.writeUser(w, r, u.ID)
}

// eraseUser handles POST /api/admin/users/{user}/erase: it clears a deleted
// user's personal data for good. No log is changed.
func (h *handler) eraseUser(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.EraseUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	u := h.targetUser(w, r)
	if u == nil {
		return
	}
	switch {
	case u.DeletedAt == nil:
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s isn't deleted; delete the user first", u.Email)})
		return
	case u.ErasedAt != nil:
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("user %s is already erased", u.ID)})
		return
	case !strings.EqualFold(strings.TrimSpace(req.Confirm), u.Email):
		writeJSON(w, http.StatusBadRequest, apiError{"to confirm, give the user's email address; erasing can't be undone"})
		return
	}
	ev := auditEvent(r, models.AuditUserErase, "user", u.ID, nil)
	if err := h.store.EraseUser(r.Context(), u.ID, ev); errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("user %s is already erased", u.ID)})
		return
	} else if err != nil {
		internalError(w, "erase user", err)
		return
	}
	log.Printf("[api] %s erased user %s", ev.ActorID, u.ID)
	h.writeUser(w, r, u.ID)
}

func (h *handler) resetTokens(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.ResetTokensRequest
	if !decodeBody(w, r, &req) {
		return
	}
	u := h.targetUser(w, r)
	if u == nil || !notSelf(w, r, u, "reset the tokens of") {
		return
	}
	var plaintext string
	var replacement *models.APIToken
	detail := map[string]string{}
	if req.Issue {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "issued-by-admin"
		}
		expires, err := h.opts.tokens.expiry("", !u.IsService)
		if err != nil {
			internalError(w, "token lifetime", err)
			return
		}
		plaintext, replacement = auth.NewTokenRecord(u.ID, name)
		replacement.ExpiresAt = expires
		detail["issued"] = name
	}
	ev := auditEvent(r, models.AuditUserTokensReset, "user", u.ID, detail)
	revoked, err := h.store.ReplaceUserTokens(r.Context(), u.ID, replacement, ev)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is deleted", u.Email)})
		return
	}
	if err != nil {
		internalError(w, "reset tokens", err)
		return
	}
	log.Printf("[api] %s reset %d token(s) of %s (replacement issued: %t)", ev.ActorID, revoked, u.ID, req.Issue)
	writeJSON(w, http.StatusOK, models.ResetTokensResponse{Revoked: revoked, Token: plaintext, APIToken: replacement})
}

// linkSSO links a user to their identity provider's user ID, for a
// provider that does not report verified email addresses.
func (h *handler) linkSSO(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.LinkSSORequest
	if !decodeBody(w, r, &req) {
		return
	}
	subject := strings.TrimSpace(req.Subject)
	if subject == "" || len(subject) > 255 {
		writeJSON(w, http.StatusBadRequest, apiError{"subject is required (at most 255 characters)"})
		return
	}
	u := h.targetUser(w, r)
	if u == nil {
		return
	}
	if u.DeletedAt != nil || u.IsService {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s cannot sign in, so it cannot be linked", u.Email)})
		return
	}
	if u.SSOSubject == subject {
		h.writeUser(w, r, u.ID)
		return
	}
	if u.SSOSubject != "" && !req.Replace {
		writeJSON(w, http.StatusConflict, apiError{fmt.Sprintf("%s is already linked to another sign-in; pass replace to change it", u.Email)})
		return
	}
	detail := map[string]string{"subject": subjectForAudit(subject)}
	if u.SSOSubject != "" {
		detail["previous"] = subjectForAudit(u.SSOSubject)
	}
	ev := auditEvent(r, models.AuditUserSSOLink, "user", u.ID, detail)
	err := h.store.LinkUserSSOSubject(r.Context(), u.ID, subject, ev)
	switch {
	case errors.Is(err, store.ErrAlreadyExists):
		writeJSON(w, http.StatusConflict, apiError{"another user is already linked to that subject"})
		return
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("user %q is deleted", u.Email)})
		return
	case err != nil:
		internalError(w, "link sign-in", err)
		return
	}
	log.Printf("[api] %s linked %s to sign-in subject %s", ev.ActorID, u.ID, subject)
	h.writeUser(w, r, u.ID)
}

// adminProject describes p with its owner's state; users maps IDs to users.
func adminProject(p *models.Project, users map[string]*models.User) models.AdminProject {
	out := models.AdminProject{Project: *p, NeedsOwner: true}
	if owner, ok := users[p.OwnerID]; ok {
		out.OwnerEmail, out.OwnerStatus = owner.Email, owner.Status()
		out.NeedsOwner = owner.DeletedAt != nil
	}
	return out
}

func (h *handler) usersByID(ctx context.Context) (map[string]*models.User, error) {
	users, err := h.store.ListUsers(ctx, true)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*models.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	return byID, nil
}

func (h *handler) listAdminProjects(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	projects, err := h.store.ListProjects(r.Context())
	if err != nil {
		internalError(w, "list projects", err)
		return
	}
	users, err := h.usersByID(r.Context())
	if err != nil {
		internalError(w, "list users", err)
		return
	}
	out := make([]models.AdminProject, 0, len(projects))
	for _, p := range projects {
		if r.URL.Query().Get("needs_owner") == "1" && !adminProject(p, users).NeedsOwner {
			continue
		}
		ap := adminProject(p, users)
		ap.ProjectActivity = h.activity(r.Context(), p.ID)
		out = append(out, ap)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) transferProject(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	var req models.TransferProjectRequest
	if !decodeBody(w, r, &req) {
		return
	}
	slug := r.PathValue("slug")
	p, err := h.store.GetProjectBySlug(r.Context(), slug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
		return
	}
	if err != nil {
		internalError(w, "look up project", err)
		return
	}
	owner, err := h.lookupUser(r.Context(), strings.TrimSpace(req.Owner))
	if err == nil && !owner.Active() {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("the new owner %q must be an active user", req.Owner)})
		return
	}
	if err != nil {
		internalError(w, "look up new owner", err)
		return
	}
	ev := auditEvent(r, models.AuditProjectTransfer, "project", p.ID,
		map[string]string{"slug": p.Slug, "from": p.OwnerID, "to": owner.ID})
	err = h.store.TransferProject(r.Context(), p.ID, owner.ID, ev)
	if writeQuotaError(w, err) {
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusBadRequest, apiError{"the project or new owner changed; try again"})
		return
	}
	if err != nil {
		internalError(w, "transfer project", err)
		return
	}
	log.Printf("[api] %s transferred project %s to %s", ev.ActorID, p.Slug, owner.ID)
	p, err = h.store.GetProjectByID(r.Context(), p.ID)
	if err != nil {
		internalError(w, "reload project", err)
		return
	}
	users, err := h.usersByID(r.Context())
	if err != nil {
		internalError(w, "list users", err)
		return
	}
	writeJSON(w, http.StatusOK, adminProject(p, users))
}

func (h *handler) listAudit(w http.ResponseWriter, r *http.Request) {
	if requireAdmin(w, r) == nil {
		return
	}
	q := r.URL.Query()
	after, limit := int64(0), defaultAuditLimit
	var err error
	if v := q.Get("after"); v != "" {
		if after, err = strconv.ParseInt(v, 10, 64); err != nil || after < 0 {
			writeJSON(w, http.StatusBadRequest, apiError{"after must be a sequence number"})
			return
		}
	}
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > maxAuditLimit {
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("limit must be 1–%d", maxAuditLimit)})
			return
		}
	}
	var events []*models.AuditEvent
	if q.Get("latest") == "true" {
		events, err = h.store.LatestAuditEvents(r.Context(), limit)
	} else {
		events, err = h.store.ListAuditEvents(r.Context(), after, limit)
	}
	if err != nil {
		internalError(w, "list audit events", err)
		return
	}
	entries, err := auditEntries(r.Context(), h.store, events)
	if err != nil {
		internalError(w, "name the people in audit events", err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}
