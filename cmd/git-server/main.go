package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/appit-platform/appit/internal/config"
	"github.com/appit-platform/appit/pkg/gitengine"
)

func main() {
	cfg := config.Load()

	log.Printf("[appit-git-server] Starting Git Smart HTTP server on port %d...", cfg.GitHTTPPort)
	log.Printf("[appit-git-server] Repositories directory: %s", cfg.GitReposRoot)
	log.Printf("[appit-git-server] Dispatching push events to %s", cfg.ControlPlaneURL)

	repos, err := gitengine.NewManager(cfg.GitReposRoot)
	if err != nil {
		log.Fatalf("[appit-git-server] Failed to open repo root: %v", err)
	}
	if cfg.InternalAPIToken == "" {
		log.Printf("[appit-git-server] WARNING: APPIT_INTERNAL_TOKEN is not set; control plane calls are unauthenticated")
	}

	controlPlane := &gitengine.ControlPlane{BaseURL: cfg.ControlPlaneURL, Token: cfg.InternalAPIToken}
	gitHandler := gitengine.NewHandler(repos, gitengine.HandlerOptions{
		Hook:       controlPlane,
		Authorizer: &gitengine.CachingAuthorizer{Next: controlPlane, TTL: 30 * time.Second},
		AutoCreate: true,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","service":"git-server"}`+"\n")
	})
	mux.Handle("/git/", gitHandler)
	mux.Handle("/internal/", gitengine.NewInternalHandler(repos, cfg.InternalAPIToken))

	// Pushes and clones can stream large packfiles, so only the headers get a
	// short deadline; MaxPushBytes bounds request bodies.
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.GitHTTPPort),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("[appit-git-server] Listening for git push/clone on http://localhost:%d", cfg.GitHTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[appit-git-server] Server error: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("[appit-git-server] Shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[appit-git-server] Forced shutdown: %v", err)
	}
}
