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
	"github.com/appit-platform/appit/pkg/api"
	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/store"
)

func main() {
	cfg := config.Load()

	log.Printf("[appit-control-plane] Initializing in %s mode on port %d...", cfg.AppEnv, cfg.HTTPPort)

	if err := cfg.Validate(); err != nil {
		log.Fatalf("[appit-control-plane] Invalid configuration: %v", err)
	}

	// Initialize State Store
	openCtx, cancelOpen := context.WithTimeout(context.Background(), 30*time.Second)
	st, err := store.Open(openCtx, cfg.StoreDriver, cfg.DatabaseURL)
	cancelOpen()
	if err != nil {
		log.Fatalf("[appit-control-plane] Failed to open %s store: %v", cfg.StoreDriver, err)
	}
	defer st.Close()
	log.Printf("[appit-control-plane] Using %s store", cfg.StoreDriver)
	if cfg.StoreDriver == "memory" {
		log.Printf("[appit-control-plane] WARNING: memory store loses all state on restart")
	}

	bootCtx, cancelBoot := context.WithTimeout(context.Background(), 10*time.Second)
	created, err := auth.Bootstrap(bootCtx, st, cfg.BootstrapAdminEmail, cfg.BootstrapAdminToken)
	cancelBoot()
	switch {
	case err != nil:
		log.Fatalf("[appit-control-plane] Bootstrap admin: %v", err)
	case created:
		log.Printf("[appit-control-plane] Created bootstrap admin %s", cfg.BootstrapAdminEmail)
	case cfg.BootstrapAdminEmail != "":
		log.Printf("[appit-control-plane] Users already exist; ignoring APPIT_BOOTSTRAP_ADMIN_* settings")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","time":"%s"}`+"\n", time.Now().UTC().Format(time.RFC3339))
	})
	if cfg.InternalAPIToken == "" {
		log.Printf("[appit-control-plane] WARNING: APPIT_INTERNAL_TOKEN is not set; /internal/ endpoints are unauthenticated")
	}
	mux.Handle("/internal/", api.NewInternalHandler(st, cfg.InternalAPIToken))
	gitServer := &gitengine.Client{BaseURL: cfg.GitServerURL, Token: cfg.InternalAPIToken}
	mux.Handle("/api/", api.NewHandler(st, gitServer, cfg.GitPublicURL))

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.HTTPPort),
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("[appit-control-plane] Listening on http://localhost:%d", cfg.HTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[appit-control-plane] HTTP server failed: %v", err)
		}
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("[appit-control-plane] Shutting down gracefully...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[appit-control-plane] Forced shutdown: %v", err)
	}
}
