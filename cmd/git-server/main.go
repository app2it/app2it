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
)

func main() {
	cfg := config.Load()

	log.Printf("[appit-git-server] Starting Git Smart HTTP server on port %d...", cfg.GitHTTPPort)
	log.Printf("[appit-git-server] Repositories directory: %s", cfg.GitReposRoot)

	// Ensure repository directory exists
	if err := os.MkdirAll(cfg.GitReposRoot, 0755); err != nil {
		log.Fatalf("[appit-git-server] Failed to create repo root: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","service":"git-server"}`+"\n")
	})

	srv := &http.Server{
		Addr:         fmt.Sprintf(":%d", cfg.GitHTTPPort),
		Handler:      mux,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 60 * time.Second,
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
	srv.Shutdown(ctx)
}
