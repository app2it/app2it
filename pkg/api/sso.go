package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
)

// Single sign-on (docs/design/sso.md): browser sign-in
// through the identity provider, and app2it's own device flow for the CLI.

// SSOProvider is the identity provider (*sso.Lazy).
type SSOProvider interface {
	AuthURL(ctx context.Context, state, nonce, verifier string) (string, error)
	Exchange(ctx context.Context, code, verifier, nonce string) (*sso.Identity, error)
}

// SSOOptions configure the /auth/ handler.
type SSOOptions struct {
	// PublicURL is the control plane's https origin, used in device-flow
	// links. Cookies are marked Secure when it is https.
	PublicURL string
	// CLITokenTTL is how long a token from `app2it login --sso` lasts
	// (default 12 hours).
	CLITokenTTL time.Duration
	// Browser is shared with the public API; nil constructs the default policy.
	Browser *BrowserSessions
}

const (
	loginCookie    = "app2it_login"
	loginTTL       = 10 * time.Minute
	deviceTTL      = 10 * time.Minute
	devicePoll     = 5 // seconds between CLI polls
	maxClientName  = 100
	userCodeLetter = "BCDFGHJKLMNPQRSTVWXZ" // no vowels: no accidental words
)

type ssoHandler struct {
	store    store.Store
	provider SSOProvider
	opts     SSOOptions
	secure   bool
	browser  *BrowserSessions
}

// NewSSOHandler serves /auth/. With a nil provider every route answers 404:
// single sign-on is off.
func NewSSOHandler(st store.Store, provider SSOProvider, opts SSOOptions) http.Handler {
	if opts.CLITokenTTL == 0 {
		opts.CLITokenTTL = 12 * time.Hour
	}
	opts.PublicURL = strings.TrimSuffix(opts.PublicURL, "/")
	browser := opts.Browser
	if browser == nil {
		var err error
		browser, err = NewBrowserSessions(st, BrowserOptions{Enabled: provider != nil, PublicURL: opts.PublicURL})
		if err != nil {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusServiceUnavailable, apiError{"browser sign-in configuration is invalid"})
			})
		}
	}
	h := &ssoHandler{store: st, provider: provider, opts: opts, secure: strings.HasPrefix(opts.PublicURL, "https://"), browser: browser}
	mux := http.NewServeMux()
	mux.Handle("/auth/browser/", browser.Handler())
	mux.Handle("POST /auth/logout", browser.Handler())
	mux.HandleFunc("GET /auth/login", h.login)
	mux.HandleFunc("GET /auth/callback", h.callback)
	mux.HandleFunc("GET /auth/done", h.done)
	mux.HandleFunc("GET /auth/device", h.devicePage)
	mux.HandleFunc("POST /auth/device/approve", h.deviceApprove)
	mux.HandleFunc("POST /auth/device", h.deviceStart)
	mux.HandleFunc("POST /auth/device/token", h.deviceToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/auth/browser/") || r.URL.Path == "/auth/logout" {
			w.Header().Set("Cache-Control", "no-store")
			mux.ServeHTTP(w, r)
			return
		}
		if provider == nil {
			writeJSON(w, http.StatusNotFound, apiError{"single sign-on is not configured on this platform"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// csrfToken is derived from the session token, so it needs no storage and
// cannot be guessed without the httpOnly cookie.
func csrfToken(sessionToken string) string { return hashSecret("csrf:" + sessionToken) }

// safeReturn accepts canonical local auth/console paths, never external URLs
// or encoded traversal. Validate again at the callback before redirecting.
func safeReturn(p string) string {
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Fragment != "" {
		return "/auth/done"
	}
	checked := u.EscapedPath()
	for range 4 {
		for _, c := range checked {
			if c < 32 || c == 127 || c == '\\' {
				return "/auth/done"
			}
		}
		if !(strings.HasPrefix(checked, "/auth/") || strings.HasPrefix(checked, "/console/")) || path.Clean(checked) != strings.TrimSuffix(checked, "/") {
			return "/auth/done"
		}
		next, err := url.PathUnescape(checked)
		if err != nil {
			return "/auth/done"
		}
		if next == checked {
			return u.RequestURI()
		}
		checked = next
	}
	return "/auth/done"
}

// The state ties a sign-in to the browser that started it, so nobody can
// finish their own sign-in in another person's browser. It is a random part
// and that part's hash with the browser's secret cookie; sign-ins started in
// several tabs share the cookie.
func browserState(random, browser string) string {
	return random + "." + hashSecret("login:"+browser+":"+random)
}

func (h *ssoHandler) loginSecret(r *http.Request) string {
	c, err := r.Cookie(hostCookie(loginCookie, h.secure))
	if err != nil || len(c.Value) != len(randomToken()) {
		return ""
	}
	return c.Value
}

func (h *ssoHandler) startedHere(r *http.Request, state string) bool {
	browser := h.loginSecret(r)
	random, _, ok := strings.Cut(state, ".")
	return ok && browser != "" && subtle.ConstantTimeCompare([]byte(state), []byte(browserState(random, browser))) == 1
}

func (h *ssoHandler) login(w http.ResponseWriter, r *http.Request) {
	browser := h.loginSecret(r)
	if browser == "" {
		browser = randomToken()
	}
	http.SetCookie(w, &http.Cookie{Name: hostCookie(loginCookie, h.secure), Path: "/", Value: browser, MaxAge: int(loginTTL.Seconds()), HttpOnly: true, Secure: h.secure, SameSite: http.SameSiteLaxMode})
	state, nonce, verifier := browserState(randomToken(), browser), randomToken(), oauth2.GenerateVerifier()
	now := time.Now()
	err := h.store.CreateLoginRequest(r.Context(), &models.LoginRequest{StateHash: hashSecret(state), Nonce: nonce,
		CodeVerifier: verifier, ReturnTo: safeReturn(r.URL.Query().Get("return_to")), CreatedAt: now, ExpiresAt: now.Add(loginTTL)})
	if err != nil {
		log.Printf("[sso] create login request: %v", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return
	}
	target, err := h.provider.AuthURL(r.Context(), state, nonce, verifier)
	if err != nil {
		log.Printf("[sso] identity provider unavailable: %v", err)
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "app2it cannot reach your identity provider right now. Try again in a minute.", nil)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (h *ssoHandler) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !h.startedHere(r, q.Get("state")) {
		if e := q.Get("error"); e != "" {
			log.Printf("[sso] callback without a sign-in in this browser: %q", e)
		}
		page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in expired or was started in another browser. Start again.", nil)
		return
	}
	if e := q.Get("error"); e != "" {
		page(w, http.StatusUnauthorized, "Sign-in failed", "The identity provider reported: "+e, nil)
		return
	}
	req, err := h.store.TakeLoginRequest(r.Context(), hashSecret(q.Get("state")))
	if err != nil {
		page(w, http.StatusBadRequest, "Sign-in expired", "This sign-in link expired or was already used. Start again.", nil)
		return
	}
	id, err := h.provider.Exchange(r.Context(), q.Get("code"), req.CodeVerifier, req.Nonce)
	if err != nil {
		log.Printf("[sso] exchange: %v", err)
		page(w, http.StatusUnauthorized, "Sign-in failed", "The identity provider's response could not be verified. Start again.", nil)
		return
	}
	user, msg := h.resolveUser(r.Context(), id)
	if user == nil {
		// The host's log has the address the provider sent, for an administrator
		// who helps someone get in. The audit log can't be edited, so it has only
		// the provider's ID. The provider authenticated this person, so only its
		// users can add these events.
		who := subjectForAudit(id.Subject)
		reason := strings.ReplaceAll(msg, thisEmail, "this email address")
		log.Printf("[sso] refused sign-in of %q (sub %s; email_verified %s): %s", id.Email, id.Subject, id.VerifiedFrom, reason)
		if id.Email != "" {
			msg = strings.ReplaceAll(msg, thisEmail, id.Email)
		} else {
			msg = strings.ReplaceAll(msg, thisEmail, "you")
		}
		recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: "sso", Source: clientIP(r),
			Action: models.AuditSignInRefused, TargetType: "identity", TargetID: who,
			Detail: map[string]string{"subject": who, "email_verified": id.VerifiedFrom, "reason": reason}})
		page(w, http.StatusForbidden, "No access", msg, nil)
		return
	}

	if err := h.browser.issue(w, r, user); err != nil {
		log.Printf("[sso] create session: %v", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Something went wrong. Try again.", nil)
		return
	}
	recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: user.ID, Source: clientIP(r),
		Action: models.AuditSignIn, TargetType: "user", TargetID: user.ID, Detail: map[string]string{"method": "oidc"}})
	http.Redirect(w, r, safeReturn(req.ReturnTo), http.StatusFound)
}

// thisEmail stands for the person's email address in resolveUser's messages.
const thisEmail = "{email}"

// subjectForAudit is a sign-in subject as the audit log may hold it. Some
// providers use the email address as the subject.
func subjectForAudit(subject string) string {
	if strings.Contains(subject, "@") {
		return "an email address"
	}
	return subject
}

// resolveUser finds the app2it user for a verified identity: by subject, or
// on first sign-in by the externalId SCIM sent or by verified email
// (then linked). There are no just-in-time accounts. It returns a message for
// the user when refusing.
func (h *ssoHandler) resolveUser(ctx context.Context, id *sso.Identity) (*models.User, string) {
	user, err := h.store.GetUserBySSOSubject(ctx, id.Subject)
	if errors.Is(err, store.ErrNotFound) {
		var msg string
		if user, msg = h.matchSCIMExternalID(ctx, id.Subject); msg != "" {
			return nil, msg
		}
	}
	if user != nil {
		err = nil
	} else if errors.Is(err, store.ErrNotFound) {
		if !id.EmailVerified || id.Email == "" {
			return nil, "Your identity provider did not confirm your email address, so app2it cannot match your account."
		}
		email, err := auth.NormalizeEmail(id.Email)
		if err != nil {
			return nil, "Your identity provider sent an email address app2it cannot use."
		}
		user, err = h.store.GetUserByEmail(ctx, email)
		if errors.Is(err, store.ErrNotFound) {
			return nil, "There is no app2it account for " + thisEmail + ". Ask your platform admin for access."
		}
		if err != nil {
			log.Printf("[sso] look up the user of subject %s: %v", id.Subject, err)
			return nil, "Something went wrong. Try again."
		}
		if user.SSOSubject != "" {
			return nil, "The app2it account for " + thisEmail + " is linked to a different sign-in. Ask your platform admin."
		}
		if user.Active() {
			if err := h.store.SetUserSSOSubject(ctx, user.ID, id.Subject); err != nil {
				log.Printf("[sso] link %s: %v", user.ID, err)
				return nil, "Something went wrong. Try again."
			}
		}
	} else if err != nil {
		log.Printf("[sso] look up subject: %v", err)
		return nil, "Something went wrong. Try again."
	}
	if user.IsService {
		return nil, "Service accounts cannot sign in; they use tokens."
	}
	if !user.Active() {
		return nil, "Your app2it account is disabled. Ask your platform admin."
	}
	return user, ""
}

// matchSCIMExternalID finds the user whose SCIM externalId is the sign-in's
// subject and links it. Okta sends its user ID as externalId, and that is the
// subject its org authorization server issues, so a user Okta provisioned
// needs no verified email. Both values come from parties the operator
// configured (the SCIM token and the OIDC issuer). It returns (nil, "") when
// no profile matches, so sign-in falls back to verified email.
func (h *ssoHandler) matchSCIMExternalID(ctx context.Context, subject string) (*models.User, string) {
	profiles, err := h.store.ListSCIMProfilesByExternalID(ctx, subject)
	if err != nil {
		log.Printf("[sso] look up SCIM externalId: %v", err)
		return nil, "Something went wrong. Try again."
	}
	switch len(profiles) {
	case 0:
		return nil, ""
	case 1:
	default:
		return nil, "More than one app2it account matches your sign-in. Ask your platform admin."
	}
	user, err := h.store.GetUserByID(ctx, profiles[0].UserID)
	if err != nil {
		log.Printf("[sso] look up %s: %v", profiles[0].UserID, err)
		return nil, "Something went wrong. Try again."
	}
	if user.SSOSubject != "" {
		return nil, "The app2it account for " + thisEmail + " is linked to a different sign-in. Ask your platform admin."
	}
	if user.Active() && !user.IsService {
		if err := h.store.SetUserSSOSubject(ctx, user.ID, subject); err != nil {
			log.Printf("[sso] link %s: %v", user.ID, err)
			return nil, "Something went wrong. Try again."
		}
	}
	return user, ""
}

// session returns the signed-in user and the session token, or nil.
func (h *ssoHandler) session(r *http.Request) (*models.User, string) {
	user, _, secret, err := h.browser.resolve(r)
	if err != nil {
		return nil, ""
	}
	return user, secret
}

func (h *ssoHandler) done(w http.ResponseWriter, r *http.Request) {
	user, _ := h.session(r)
	if user == nil {
		page(w, http.StatusUnauthorized, "Not signed in", "Your sign-in expired.", nil)
		return
	}
	page(w, http.StatusOK, "Signed in", "You are signed in to app2it as "+user.Email+". You can close this window.", nil)
}

// normalizeUserCode accepts "bcdf ghjk", "BCDFGHJK" or "BCDF-GHJK".
func normalizeUserCode(s string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		if strings.ContainsRune(userCodeLetter, c) {
			b.WriteRune(c)
		}
	}
	code := b.String()
	if len(code) != 8 {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

func newUserCode() string {
	out := make([]byte, 0, 8)
	b := make([]byte, 1)
	for len(out) < 8 {
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		// Rejection sampling keeps every letter equally likely.
		if limit := 256 - 256%len(userCodeLetter); int(b[0]) < limit {
			out = append(out, userCodeLetter[int(b[0])%len(userCodeLetter)])
		}
	}
	return string(out[:4]) + "-" + string(out[4:])
}

func (h *ssoHandler) devicePage(w http.ResponseWriter, r *http.Request) {
	code := normalizeUserCode(r.URL.Query().Get("user_code"))
	user, token := h.session(r)
	if user == nil {
		target := "/auth/device"
		if code != "" {
			target += "?user_code=" + url.QueryEscape(code)
		}
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(target), http.StatusFound)
		return
	}
	if code == "" {
		page(w, http.StatusOK, "Sign in to the app2it CLI", "Enter the code your terminal shows.", &pageForm{Method: "GET", Action: "/auth/device", AskCode: true})
		return
	}
	d, err := h.store.GetDeviceAuthorizationByUserCode(r.Context(), code)
	if err != nil {
		page(w, http.StatusNotFound, "Code not found", "That code is unknown or expired. Run app2it login --sso again.", nil)
		return
	}
	if d.Status != models.DevicePending {
		page(w, http.StatusConflict, "Code already used", "This code was already approved or denied.", nil)
		return
	}
	page(w, http.StatusOK, "Sign in to the app2it CLI",
		"Allow \""+d.ClientName+"\" to act as "+user.Email+"? Approve only if your terminal shows the code "+code+".",
		&pageForm{Method: "POST", Action: "/auth/device/approve", UserCode: code, CSRF: csrfToken(token), Confirm: true})
}

func (h *ssoHandler) deviceApprove(w http.ResponseWriter, r *http.Request) {
	user, token := h.session(r)
	if user == nil {
		page(w, http.StatusUnauthorized, "Not signed in", "Your sign-in expired. Open the link from your terminal again.", nil)
		return
	}
	if err := r.ParseForm(); err != nil || !h.browser.validOrigin(r) || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(csrfToken(token))) != 1 {
		page(w, http.StatusForbidden, "Request refused", "This form expired. Open the link from your terminal again.", nil)
		return
	}
	approve := r.PostForm.Get("decision") == "approve"
	d, err := h.store.GetDeviceAuthorizationByUserCode(r.Context(), normalizeUserCode(r.PostForm.Get("user_code")))
	if err == nil {
		err = h.store.ResolveDeviceAuthorization(r.Context(), d.ID, user.ID, approve)
	}
	if err != nil {
		page(w, http.StatusNotFound, "Code not found", "That code is unknown, expired or already used.", nil)
		return
	}
	action, title, msg := models.AuditDeviceDeny, "Denied", "The CLI was not signed in."
	if approve {
		action, title, msg = models.AuditDeviceApprove, "Approved", "Return to your terminal; the CLI is now signed in."
	}
	recordAction(h.store, &models.AuditEvent{ID: ids.New("aud"), ActorID: user.ID, Source: clientIP(r),
		Action: action, TargetType: "user", TargetID: user.ID, Detail: map[string]string{"client": d.ClientName, "user_code": d.UserCode}})
	page(w, http.StatusOK, title, msg, nil)
}

func (h *ssoHandler) deviceStart(w http.ResponseWriter, r *http.Request) {
	var req models.DeviceStartRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid JSON body"})
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "app2it CLI"
	}
	if len(name) > maxClientName {
		name = name[:maxClientName]
	}
	deviceCode := randomToken()
	now := time.Now()
	d := &models.DeviceAuthorization{ID: ids.New("dev"), DeviceCodeHash: hashSecret(deviceCode), ClientName: name,
		Status: models.DevicePending, CreatedAt: now, ExpiresAt: now.Add(deviceTTL)}
	var err error
	for range 5 { // a user code clash is astronomically rare; retry anyway
		d.UserCode = newUserCode()
		if err = h.store.CreateDeviceAuthorization(r.Context(), d); !errors.Is(err, store.ErrAlreadyExists) {
			break
		}
	}
	if err != nil {
		log.Printf("[sso] create device authorization: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	verify := h.opts.PublicURL + "/auth/device"
	writeJSON(w, http.StatusOK, models.DeviceStartResponse{DeviceCode: deviceCode, UserCode: d.UserCode,
		VerificationURI: verify, VerificationURIComplete: verify + "?user_code=" + url.QueryEscape(d.UserCode),
		ExpiresIn: int(deviceTTL.Seconds()), Interval: devicePoll})
}

func (h *ssoHandler) deviceToken(w http.ResponseWriter, r *http.Request) {
	var req models.DeviceTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.DeviceCode == "" {
		writeJSON(w, http.StatusBadRequest, apiError{"invalid JSON body"})
		return
	}
	d, err := h.store.ClaimDeviceToken(r.Context(), hashSecret(req.DeviceCode))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusBadRequest, models.DeviceTokenResponse{Error: "expired_token"})
		return
	case err != nil:
		log.Printf("[sso] claim device token: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	case d.Status == models.DevicePending:
		writeJSON(w, http.StatusBadRequest, models.DeviceTokenResponse{Error: "authorization_pending"})
		return
	case d.Status == models.DeviceDenied:
		writeJSON(w, http.StatusBadRequest, models.DeviceTokenResponse{Error: "access_denied"})
		return
	}
	user, err := h.store.GetUserByID(r.Context(), d.UserID)
	if err != nil || !user.Active() {
		writeJSON(w, http.StatusBadRequest, models.DeviceTokenResponse{Error: "access_denied"})
		return
	}
	token, tok, err := auth.IssueExpiringToken(r.Context(), h.store, user.ID, "sso:"+d.ClientName, h.opts.CLITokenTTL)
	if err != nil {
		log.Printf("[sso] issue CLI token: %v", err)
		writeJSON(w, http.StatusInternalServerError, apiError{"internal error"})
		return
	}
	writeJSON(w, http.StatusOK, models.DeviceTokenResponse{Token: token, ExpiresAt: *tok.ExpiresAt, Email: user.Email})
}

type pageForm struct {
	Method, Action, UserCode, CSRF string
	AskCode, Confirm               bool
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · app2it</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;color:#1d1d1f;background:#fff}
h1{font-size:1.4rem}button,input{font:inherit;padding:.5rem 1rem;margin:.25rem .5rem .25rem 0}
@media (prefers-color-scheme:dark){body{color:#eee;background:#161618}}
</style></head><body>
<h1>{{.Title}}</h1><p>{{.Message}}</p>
{{with .Form}}<form method="{{.Method}}" action="{{.Action}}">
{{if .AskCode}}<input name="user_code" placeholder="BCDF-GHJK" autocomplete="off" autofocus required><button>Continue</button>{{end}}
{{if .Confirm}}<input type="hidden" name="user_code" value="{{.UserCode}}"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button name="decision" value="approve">Approve</button><button name="decision" value="deny">Deny</button>{{end}}
</form>{{end}}
</body></html>`))

// page renders a minimal HTML page that cannot be framed (the approval
// button must not be clickjacked).
func page(w http.ResponseWriter, status int, title, message string, form *pageForm) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	// Not no-referrer: browsers then post the approval form with "Origin: null",
	// which validOrigin refuses.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	if err := pageTemplate.Execute(w, struct {
		Title, Message string
		Form           *pageForm
	}{title, message, form}); err != nil {
		log.Printf("[sso] render page: %v", err)
	}
}
