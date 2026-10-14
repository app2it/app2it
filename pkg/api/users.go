package api

import (
	"errors"
	"log"
	"net/http"
	"strings"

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
	plaintext, tok, err := auth.IssueToken(r.Context(), h.store, CurrentUser(r.Context()).ID, name)
	if err != nil {
		log.Printf("[api] issue token: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to create token"})
		return
	}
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
	writeJSON(w, http.StatusCreated, models.CreateUserResponse{User: *user, Token: token})
}
