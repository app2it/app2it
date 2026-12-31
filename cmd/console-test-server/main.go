// Command console-test-server is the loopback acceptance server for the
// console. It serves the embedded production bundle, the real API and the
// real SSO handlers. With SSO on, it creates a temporary Keycloak realm and
// deletes that realm on shutdown. It is not a production entrypoint.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/health"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/pages"
	"github.com/app2it/app2it/pkg/sso"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/usage"
	"github.com/app2it/app2it/web"
)

const (
	idleTimeout = time.Hour
	maxLifetime = 24 * time.Hour
	fixturePass = "fixture-pass"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:4173", "loopback address to listen on")
	ssoOn := flag.Bool("sso", true, "configure a temporary Keycloak realm")
	flag.Parse()
	if err := serve(*addr, *ssoOn); err != nil {
		log.Fatal(err)
	}
}

func serve(addr string, ssoOn bool) error {
	if err := requireLoopback(addr); err != nil {
		return err
	}
	publicURL := "http://" + addr
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := store.NewMemStore()
	var identity api.IdentityInfo
	var provider api.SSOProvider
	var fixtures fixtureCatalog
	if ssoOn {
		kc, skip, err := testutil.KeycloakURL()
		if skip || err != nil {
			if err == nil {
				err = errors.New("keycloak is not available")
			}
			return fmt.Errorf("console acceptance requires Keycloak: %w", err)
		}
		defer testutil.StopKeycloak()
		realm := "app2it-console-" + time.Now().UTC().Format("20060102T150405.000000")
		seeded, users, err := seed(ctx, st)
		if err != nil {
			return err
		}
		fixtures = seeded
		if _, err := testutil.KeycloakRealm(ctx, kc, realm, "app2it", "console-test-secret", publicURL+"/auth/callback", users); err != nil {
			return fmt.Errorf("create keycloak realm: %w", err)
		}
		defer func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := testutil.DeleteKeycloakRealm(cleanCtx, kc, realm); err != nil {
				log.Printf("delete keycloak realm %s: %v", realm, err)
			}
		}()
		identity = api.IdentityInfo{Issuer: kc + "/realms/" + realm, ClientID: "app2it"}
		provider = sso.NewLazy(sso.Config{
			IssuerURL: identity.Issuer, ClientID: identity.ClientID, ClientSecret: "console-test-secret",
			RedirectURL: publicURL + "/auth/callback",
		})
	}

	browser, err := api.NewBrowserSessions(st, api.BrowserOptions{
		Enabled: provider != nil, PublicURL: publicURL, IdleTimeout: idleTimeout, MaxLifetime: maxLifetime,
	})
	if err != nil {
		return fmt.Errorf("browser sessions: %w", err)
	}
	console, err := web.NewHandler()
	if err != nil {
		return fmt.Errorf("console bundle: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	if ssoOn {
		mux.Handle("/_test/", newTestAPI(st, fixtures))
	}
	mux.Handle("/console", console)
	mux.Handle("/console/", console)
	monitor := health.NewMonitor([]health.Check{health.API{Started: time.Now()}, health.Database{DB: st}})
	go monitor.Run(context.Background())
	mux.Handle("GET /readyz", api.NewReadyzHandler(monitor))
	pageDir, err := os.MkdirTemp("", "app2it-console-pages-")
	if err != nil {
		return fmt.Errorf("pages: %w", err)
	}
	defer os.RemoveAll(pageDir)
	publisher := &pages.Publisher{Store: st, Storage: &pages.Dir{Path: pageDir}, Routes: fixtureRoutes{}, WorkDir: pageDir,
		Checks: &checks.Checker{Policy: checks.Policy{Secrets: checks.Off, SignIn: checks.Off, Owner: checks.Report}, Store: st}}
	mux.Handle("/api/", api.NewHandler(st, fixtureResolver{}, publicURL,
		api.WithHealth(monitor),
		api.WithBrowserSessions(browser),
		api.WithIdentity(identity),
		api.WithLogHistory(fixtureHistory{}),
		api.WithLiveChecks(),
		api.WithPages(publisher),
		api.WithUsage(&usage.Service{Metrics: fixtureMetrics{}, Store: st}),
		api.WithOnQueued(func() { settleDeployments(st) }),
	))
	mux.Handle("/scim/v2/", api.NewSCIMHandler(st, publicURL))
	mux.Handle("/auth/", api.NewSSOHandler(st, provider, api.SSOOptions{PublicURL: publicURL, Browser: browser}))

	srv := &http.Server{
		Addr: addr, Handler: mux,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("console test server at %s (sso=%t)", publicURL, ssoOn)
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
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parse address: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("console test server refuses non-loopback address %q", addr)
	}
	return nil
}

func newTestAPI(st *store.MemStore, fixtures fixtureCatalog) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_test/fixtures", func(w http.ResponseWriter, r *http.Request) {
		if !loopbackRequest(r) {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, fixtures)
	})
	mux.HandleFunc("POST /_test/expire", func(w http.ResponseWriter, r *http.Request) {
		action, ok := testAction(w, r, st)
		if !ok {
			return
		}
		n, err := st.ExpireUserSessions(action.user.ID, action.Mode, time.Now(), idleTimeout)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if n == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no browser session"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"expired": n})
	})
	mux.HandleFunc("POST /_test/disable", func(w http.ResponseWriter, r *http.Request) {
		action, ok := testAction(w, r, st)
		if !ok {
			return
		}
		ev := &models.AuditEvent{ID: ids.New("aud"), Action: "user.disable", ActorID: "fixture", Source: "console-test-server"}
		if err := st.SetUserDisabled(r.Context(), action.user.ID, true, ev); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

type testRequest struct {
	Email string `json:"email"`
	Mode  string `json:"mode"`
	user  *models.User
}

func testAction(w http.ResponseWriter, r *http.Request, st *store.MemStore) (testRequest, bool) {
	if !loopbackRequest(r) {
		http.NotFound(w, r)
		return testRequest{}, false
	}
	var req testRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return testRequest{}, false
	}
	u, err := st.GetUserByEmail(r.Context(), req.Email)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown user"})
		return testRequest{}, false
	}
	req.user = u
	return req, true
}

func loopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write json: %v", err)
	}
}

func init() {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)
}
