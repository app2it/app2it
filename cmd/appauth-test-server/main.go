// Command appauth-test-server is the loopback control plane for the app2it
// sign-in browser tests (web/e2e-appauth). It serves the real SSO, console,
// API and sign-in handlers over a memory store with a temporary Keycloak
// realm. App hosts are http://<label>.app2it.localhost:<edge port>, served by
// the edge harness, and tokens are short-lived. It is not a production
// entrypoint.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/appauth"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/web"
)

const (
	domain      = "app2it.localhost"
	fixturePass = "fixture-pass"
	// Route values name fake WebFunction origins; the harness sends every
	// one of them to the fixture app.
	originSuffix = ".local.lambda-web.us-east-1.on.aws"
)

// noCommits resolves no commits: the browser tests never deploy.
type noCommits struct{}

func (noCommits) ResolveCommit(context.Context, string, string) (*models.CommitInfo, error) {
	return nil, api.ErrCommitNotFound
}

// routesFromStore updates nothing: /_test/routes reads protection from the
// store on every request, as the router would publish it.
type routesFromStore struct{}

func (routesFromStore) ApplyProtection(context.Context, *models.Project) error { return nil }

type staticSeals struct{ keys appauth.SealKeys }

func (s staticSeals) AppAuthSealKeys(context.Context) (appauth.SealKeys, error) { return s.keys, nil }

func main() {
	addr := flag.String("addr", "127.0.0.1:4193", "loopback address of the control plane")
	edgePort := flag.Int("edge-port", 4191, "port of the edge harness that serves app hosts")
	lifetime := flag.Duration("token-lifetime", time.Minute, "identity token lifetime")
	flag.Parse()
	if err := serve(*addr, *edgePort, *lifetime); err != nil {
		log.Fatal(err)
	}
}

func serve(addr string, edgePort int, lifetime time.Duration) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("-addr must be a loopback IP and port, got %q", addr)
	}
	publicURL := "http://api." + domain + ":" + port
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := store.NewMemStore()
	users, keycloakUsers, err := seed(ctx, st)
	if err != nil {
		return err
	}
	kc, skip, err := testutil.KeycloakURL()
	if skip || err != nil {
		if err == nil {
			err = errors.New("keycloak is not available")
		}
		return fmt.Errorf("the sign-in browser tests require Keycloak: %w", err)
	}
	defer testutil.StopKeycloak()
	realm := "app2it-appauth-" + time.Now().UTC().Format("20060102T150405.000000")
	if _, err := testutil.KeycloakRealm(ctx, kc, realm, "app2it", "appauth-test-secret", publicURL+"/auth/callback", keycloakUsers); err != nil {
		return fmt.Errorf("create keycloak realm: %w", err)
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := testutil.DeleteKeycloakRealm(cleanCtx, kc, realm); err != nil {
			log.Printf("delete keycloak realm %s: %v", realm, err)
		}
	}()
	identity := api.IdentityInfo{Issuer: kc + "/realms/" + realm, ClientID: "app2it"}
	provider := sso.NewLazy(sso.Config{IssuerURL: identity.Issuer, ClientID: identity.ClientID,
		ClientSecret: "appauth-test-secret", RedirectURL: publicURL + "/auth/callback"})
	browser, err := api.NewBrowserSessions(st, api.BrowserOptions{Enabled: true, PublicURL: publicURL, IdleTimeout: time.Hour, MaxLifetime: 24 * time.Hour})
	if err != nil {
		return fmt.Errorf("browser sessions: %w", err)
	}
	console, err := web.NewHandler()
	if err != nil {
		return fmt.Errorf("console bundle: %w", err)
	}
	ring := appauth.NewKeyRing(st)
	if err := ring.Ensure(ctx); err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	seals := appauth.SealKeys{Current: hex.EncodeToString(raw)}
	appAuth := api.NewAppAuthHandler(st, api.AppAuthOptions{Domain: domain, PublicURL: publicURL, Seals: staticSeals{seals},
		Keys: ring, Browser: browser, SSO: true, TokenLifetime: lifetime,
		AppOrigin: func(h string) string { return "http://" + h + ":" + strconv.Itoa(edgePort) }})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.Handle("/_app2it/", appAuth)
	mux.Handle("/auth/app/", appAuth)
	mux.Handle("GET /.well-known/app2it/jwks.json", appAuth)
	mux.Handle("/console", console)
	mux.Handle("/console/", console)
	mux.Handle("/api/", api.NewHandler(st, noCommits{}, publicURL, api.WithBrowserSessions(browser), api.WithIdentity(identity), api.WithAppProtection(routesFromStore{}), api.WithSignInRequired(true)))
	mux.Handle("/auth/", api.NewSSOHandler(st, provider, api.SSOOptions{PublicURL: publicURL, Browser: browser}))
	mux.Handle("/_test/", testAPI(st, users, seals))

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("appauth test server at %s (app hosts on port %d, tokens %s)", publicURL, edgePort, lifetime)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("listen: %w", err)
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// seed creates alice (admin on shop, user on kite), bob (no access) and
// carol (user on shop, disabled by a test), and dana, a platform admin. shop
// and kite are protected and demo is public. alice owns gate, which an admin
// has allowed to be public, and mine, which is private and shared with nobody.
func seed(ctx context.Context, st *store.MemStore) (map[string]*models.User, []testutil.KeycloakUser, error) {
	users := map[string]*models.User{}
	var kc []testutil.KeycloakUser
	for _, name := range []string{"alice", "bob", "carol", "dana"} {
		u, _, err := auth.CreateUser(ctx, st, name+"@app2it.test", name, name == "dana")
		if err != nil {
			return nil, nil, fmt.Errorf("create %s: %w", name, err)
		}
		users[name] = u
		kc = append(kc, testutil.KeycloakUser{Username: name, Email: name + "@app2it.test", Password: fixturePass, EmailVerified: true})
	}
	for _, p := range []struct {
		id, slug  string
		protected bool
	}{{"prj_shop", "shop", true}, {"prj_kite", "kite", true}, {"prj_demo", "demo", false}} {
		if err := st.CreateProject(ctx, &models.Project{ID: p.id, Slug: p.slug, Name: p.slug, DefaultBranch: "main"}); err != nil {
			return nil, nil, fmt.Errorf("create %s: %w", p.slug, err)
		}
		if p.protected {
			if err := st.SetAppProtection(ctx, p.id, true, nil); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_gate", Slug: "gate", Name: "gate", DefaultBranch: "main",
		OrgID: models.DefaultOrgID, OwnerID: users["alice"].ID, PublicAllowed: true, PublicReason: "test"}); err != nil {
		return nil, nil, fmt.Errorf("create gate: %w", err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_mine", Slug: "mine", Name: "mine", DefaultBranch: "main",
		OrgID: models.DefaultOrgID, OwnerID: users["alice"].ID}); err != nil {
		return nil, nil, fmt.Errorf("create mine: %w", err)
	}
	if err := st.SetAppProtection(ctx, "prj_mine", true, nil); err != nil {
		return nil, nil, err
	}
	for _, g := range []struct{ project, user, role string }{{"prj_shop", "alice", "admin"}, {"prj_kite", "alice", "user"}, {"prj_shop", "carol", "user"}} {
		grant := &models.AppGrant{ProjectID: g.project, SubjectType: models.AppGrantUser, SubjectID: users[g.user].ID, Role: g.role}
		if err := st.SetAppGrant(ctx, grant, true, nil); err != nil {
			return nil, nil, fmt.Errorf("grant %s: %w", g.user, err)
		}
	}
	return users, kc, nil
}

// testAPI serves the harness and the specs: route-store contents, fixture
// accounts, and disabling a user.
func testAPI(st *store.MemStore, users map[string]*models.User, seals appauth.SealKeys) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_test/routes", func(w http.ResponseWriter, r *http.Request) {
		protected, err := st.ListAppProtectedProjects(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		on := map[string]bool{}
		for _, id := range protected {
			on[id] = true
		}
		routes := map[string]string{"_authkey": seals.Current}
		for _, p := range []struct{ id, slug string }{{"prj_shop", "shop"}, {"prj_kite", "kite"}, {"prj_demo", "demo"}, {"prj_gate", "gate"}, {"prj_mine", "mine"}} {
			v := p.slug + originSuffix
			if on[p.id] {
				v = "a:" + p.id + ":" + v
			}
			routes[p.slug] = v
		}
		writeJSON(w, routes)
	})
	mux.HandleFunc("GET /_test/fixtures", func(w http.ResponseWriter, r *http.Request) {
		accounts := map[string]map[string]string{}
		for name, u := range users {
			accounts[name] = map[string]string{"username": name, "email": u.Email}
		}
		writeJSON(w, map[string]any{"password": fixturePass, "users": accounts})
	})
	mux.HandleFunc("POST /_test/disable", func(w http.ResponseWriter, r *http.Request) {
		u, ok := users[r.URL.Query().Get("user")]
		if !ok {
			http.Error(w, "unknown user", http.StatusNotFound)
			return
		}
		ev := &models.AuditEvent{ID: ids.New("aud"), Action: "user.disable", TargetType: "user", TargetID: u.ID}
		if err := st.SetUserDisabled(r.Context(), u.ID, true, ev); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
