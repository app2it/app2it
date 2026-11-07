package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func (h *handler) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, CurrentUser(r.Context()))
}

// createToken mints an additional token for the caller.
func (h *handler) createToken(w http.ResponseWriter, r *http.Request) {
	var req models.CreateTokenRequest
	if !decodeBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"token name is required"})
		return
	}
	h.issueToken(w, r, CurrentUser(r.Context()), name, req, "")
}

// maxTokenLifetime bounds expires_in.
const maxTokenLifetime = 366 * 24 * time.Hour

// issueToken creates a token for u with req's optional scope and lifetime
// (DECISIONS.md D37) and responds with it. Scoped projects are named by
// slug; the caller must have a role on each and, when orgID is set, they
// must belong to that organization (service accounts).
func (h *handler) issueToken(w http.ResponseWriter, r *http.Request, u *models.User, name string, req models.CreateTokenRequest, orgID string) {
	plaintext, tok := auth.NewTokenRecord(u.ID, name)
	if req.Role != "" {
		limit, ok := models.ParseGrantRole(req.Role)
		if !ok {
			writeJSON(w, http.StatusBadRequest, apiError{"role must be viewer, builder or maintainer"})
			return
		}
		tok.ScopeRole = limit.String() // stores "builder" for the old name
	}
	for _, slug := range req.Projects {
		p, err := h.store.GetProjectBySlug(r.Context(), strings.TrimSpace(slug))
		role := models.RoleNone
		if err == nil {
			role, err = callerRole(r, h.store, p)
		}
		if errors.Is(err, store.ErrNotFound) || (err == nil && (role == models.RoleNone || (orgID != "" && p.OrgID != orgID))) {
			writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("project %q not found", slug)})
			return
		}
		if err != nil {
			internalError(w, "resolve project", err)
			return
		}
		tok.ScopeProjects = append(tok.ScopeProjects, p.ID)
	}
	if req.ExpiresIn != "" {
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil || d <= 0 || d > maxTokenLifetime {
			writeJSON(w, http.StatusBadRequest, apiError{"expires_in must be a duration such as 720h, up to 8784h"})
			return
		}
		expires := time.Now().Add(d).UTC().Truncate(time.Microsecond)
		tok.ExpiresAt = &expires
	}
	if err := h.store.CreateAPIToken(r.Context(), tok); err != nil {
		log.Printf("[api] issue token: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to create token"})
		return
	}
	detail := map[string]string{"name": tok.Name, "prefix": tok.Prefix, "user": u.Email}
	if tok.Scoped() {
		detail["scope_projects"], detail["scope_role"] = strings.Join(req.Projects, ","), tok.ScopeRole
	}
	h.record(r, models.AuditTokenCreate, "token", tok.ID, detail)
	writeJSON(w, http.StatusCreated, models.CreateTokenResponse{Token: plaintext, APIToken: *tok})
}

func (h *handler) listTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := h.store.ListAPITokensByUser(r.Context(), CurrentUser(r.Context()).ID)
	if err != nil {
		log.Printf("[api] list tokens: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	if tokens == nil {
		tokens = []*models.APIToken{}
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (h *handler) deleteToken(w http.ResponseWriter, r *http.Request) {
	err := h.store.DeleteAPIToken(r.Context(), CurrentUser(r.Context()).ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, apiError{"token not found"})
		return
	}
	if err != nil {
		log.Printf("[api] delete token: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	h.record(r, models.AuditTokenRevoke, "token", r.PathValue("id"), nil)
	w.WriteHeader(http.StatusNoContent)
}

// createUser lets an admin create an account; the response carries the new
// user's first token, which is not retrievable later.
func (h *handler) createUser(w http.ResponseWriter, r *http.Request) {
	if !CurrentUser(r.Context()).IsAdmin {
		writeJSON(w, http.StatusForbidden, apiError{"admin access required"})
		return
	}
	var req models.CreateUserRequest
	if !decodeBody(w, r, &req) {
		return
	}
	user, token, err := auth.CreateUser(r.Context(), h.store, req.Email, req.Name, req.Admin)
	switch {
	case errors.Is(err, store.ErrAlreadyExists):
		writeJSON(w, http.StatusConflict, apiError{"a user with that email already exists"})
		return
	case errors.Is(err, auth.ErrInvalidEmail):
		writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
		return
	case err != nil:
		log.Printf("[api] create user: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to create user"})
		return
	}
	log.Printf("[api] %s created user %s (admin=%t)", CurrentUser(r.Context()).Email, user.Email, user.IsAdmin)
	// Creating a user and its first token are separate writes, so the audit
	// event follows them.
	h.record(r, models.AuditUserCreate, "user", user.ID,
		map[string]string{"email": user.Email, "admin": strconv.FormatBool(user.IsAdmin)})
	writeJSON(w, http.StatusCreated, models.CreateUserResponse{User: *user, Token: token})
}
