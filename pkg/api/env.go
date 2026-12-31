package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// Limits on project environment variables. Lambda Web
// Functions' own environment size limit is not documented yet, so these
// are conservative.
const (
	maxEnvKeyLen     = 128
	maxEnvValueBytes = 32 << 10
	maxEnvTotalBytes = 64 << 10
	maxEnvVars       = 200
)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateEnvKey rejects malformed names and names app2it or Lambda sets
// itself: PORT (always 3000), the AWS_ prefix and the APP2IT_ prefix.
func validateEnvKey(key string) error {
	switch {
	case len(key) == 0 || len(key) > maxEnvKeyLen || !envKeyPattern.MatchString(key):
		return fmt.Errorf("invalid variable name %q: use letters, digits, and underscores, not starting with a digit", key)
	case key == "PORT":
		return errors.New("PORT is reserved: apps always listen on the port app2it provides in $PORT")
	case strings.HasPrefix(strings.ToUpper(key), "APP2IT_"):
		return fmt.Errorf("%s is reserved: app2it sets APP2IT_ISSUER, APP2IT_PROJECT_ID and APP2IT_JWKS_URL for sign-in", key)
	case strings.HasPrefix(strings.ToUpper(key), "AWS_"):
		return fmt.Errorf("%s is reserved: names starting with AWS_ are set by AWS Lambda", key)
	}
	return nil
}

func envViews(vars []*models.EnvVar) []models.EnvVarView {
	out := make([]models.EnvVarView, 0, len(vars))
	for _, v := range vars {
		view := models.EnvVarView{Key: v.Key, Secret: v.IsSecret, For: v.Target}
		if !v.IsSecret {
			view.Value = v.Value
		}
		out = append(out, view)
	}
	return out
}

// listEnv returns the project's variables sorted by key, with secret values
// withheld.
func (h *handler) listEnv(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleViewer)
	if p == nil {
		return
	}
	vars, err := h.store.GetEnvVarsByProject(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] list env for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, envViews(vars))
}

// setEnv creates or replaces one or more variables. The whole request is
// validated before anything is written. Changes apply on the next deploy.
func (h *handler) setEnv(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil {
		return
	}
	var req []models.EnvVarInput
	if !decodeBody(w, r, &req) {
		return
	}
	if len(req) == 0 {
		writeJSON(w, http.StatusBadRequest, apiError{"no variables given"})
		return
	}

	existing, err := h.store.GetEnvVarsByProject(r.Context(), p.ID)
	if err != nil {
		log.Printf("[api] list env for %s: %v", p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	merged := make(map[string]int, len(existing)+len(req))
	current := make(map[string]*models.EnvVar, len(existing))
	for _, v := range existing {
		current[v.Key] = v
		merged[v.Key] = len(v.Key) + len(v.Value)
	}
	_, dbErr := h.store.GetDatabaseResourceByProject(r.Context(), p.ID)
	hasDatabase := dbErr == nil
	seen := make(map[string]bool, len(req))
	for i := range req {
		in := &req[i]
		if in.Key == dbprov.EnvKey && hasDatabase {
			writeJSON(w, http.StatusConflict, apiError{"DATABASE_URL is set by app2it from this project's database; remove the database with `app2it db destroy` to use your own"})
			return
		}
		if err := validateEnvKey(in.Key); err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{err.Error()})
			return
		}
		if seen[in.Key] {
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s is given more than once", in.Key)})
			return
		}
		seen[in.Key] = true
		old := current[in.Key]
		if in.KeepValue {
			if old == nil {
				writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s is not set in %s, so give it a value", in.Key, p.Slug)})
				return
			}
			if in.For == "" || in.Value != "" {
				writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s: keep_value needs \"for\", and no value", in.Key)})
				return
			}
			in.Value, in.Secret = old.Value, old.IsSecret
		}
		switch in.For {
		case models.EnvForBuild, models.EnvForApp, models.EnvForBoth:
		case "":
			switch {
			case old != nil:
				in.For = old.Target
			case in.Secret:
				in.For = models.EnvForApp
			default:
				in.For = models.EnvForBoth
			}
		default:
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s can't be for %q: use build, app or both", in.Key, in.For)})
			return
		}
		if len(in.Value) > maxEnvValueBytes {
			writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("%s is too large (%d bytes; limit %d)", in.Key, len(in.Value), maxEnvValueBytes)})
			return
		}
		merged[in.Key] = len(in.Key) + len(in.Value)
	}
	total := 0
	for _, n := range merged {
		total += n
	}
	if len(merged) > maxEnvVars || total > maxEnvTotalBytes {
		writeJSON(w, http.StatusBadRequest, apiError{fmt.Sprintf("too many variables: limit is %d variables and %d KiB in total", maxEnvVars, maxEnvTotalBytes>>10)})
		return
	}

	for _, in := range req {
		ev := &models.EnvVar{ID: ids.New("env"), ProjectID: p.ID, Key: in.Key, Value: in.Value, IsSecret: in.Secret, Target: in.For}
		if err := h.store.SetEnvVar(r.Context(), ev); err != nil {
			log.Printf("[api] set env %s for %s: %v", in.Key, p.Slug, err)
			writeJSON(w, http.StatusInternalServerError, apiError{"failed to save variables"})
			return
		}
	}
	// Keys only: values, secret or not, never reach the audit log.
	var keys, secretKeys, buildOnly, appOnly []string
	for _, in := range req {
		keys = append(keys, in.Key)
		if in.Secret {
			secretKeys = append(secretKeys, in.Key)
		}
		switch in.For {
		case models.EnvForBuild:
			buildOnly = append(buildOnly, in.Key)
		case models.EnvForApp:
			appOnly = append(appOnly, in.Key)
		}
	}
	sort.Strings(keys)
	sort.Strings(secretKeys)
	sort.Strings(buildOnly)
	sort.Strings(appOnly)
	h.record(r, models.AuditEnvSet, "project", p.ID,
		map[string]string{"slug": p.Slug, "keys": strings.Join(keys, ","), "secret_keys": strings.Join(secretKeys, ","),
			"build_only_keys": strings.Join(buildOnly, ","), "app_only_keys": strings.Join(appOnly, ",")})
	vars, err := h.store.GetEnvVarsByProject(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, envViews(vars))
}

// deleteEnv removes one variable. Changes apply on the next deploy.
func (h *handler) deleteEnv(w http.ResponseWriter, r *http.Request) {
	p := h.appAs(w, r, models.RoleBuilder)
	if p == nil {
		return
	}
	key := r.PathValue("key")
	vars, err := h.store.GetEnvVarsByProject(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	found := false
	for _, v := range vars {
		found = found || v.Key == key
	}
	if !found {
		writeJSON(w, http.StatusNotFound, apiError{fmt.Sprintf("%s is not set in %s", key, p.Slug)})
		return
	}
	if err := h.store.DeleteEnvVar(r.Context(), p.ID, key); err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("[api] delete env %s for %s: %v", key, p.Slug, err)
		writeJSON(w, http.StatusInternalServerError, apiError{"failed to delete variable"})
		return
	}
	h.record(r, models.AuditEnvUnset, "project", p.ID, map[string]string{"slug": p.Slug, "key": key})
	w.WriteHeader(http.StatusNoContent)
}
