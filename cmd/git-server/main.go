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
	"github.com/appit-platform/appit/internal/version"
	"github.com/appit-platform/appit/pkg/builder"
	"github.com/appit-platform/appit/pkg/gitengine"
	"github.com/appit-platform/appit/pkg/repobackup"
)

func main() {
	cfg := config.Load()

	log.Printf("[appit-git-server] appit %s starting Git Smart HTTP server on port %d...", version.String(), cfg.GitHTTPPort)
	log.Printf("[appit-git-server] Repositories directory: %s", cfg.GitReposRoot)
	log.Printf("[appit-git-server] Dispatching push events to %s", cfg.ControlPlaneURL)

	repos, err := gitengine.NewManager(cfg.GitReposRoot)
	if err != nil {
		log.Fatalf("[appit-git-server] Failed to open repo root: %v", err)
	}
	if cfg.AppEnv == "production" && len(cfg.InternalAPIToken) < 32 {
		log.Fatalf("[appit-git-server] APPIT_INTERNAL_TOKEN of at least 32 characters is required when APP_ENV=production")
	}
	if cfg.InternalAPIToken == "" {
		log.Printf("[appit-git-server] WARNING: APPIT_INTERNAL_TOKEN is not set; control plane calls are unauthenticated")
	}

	backups, err := openBackups(cfg, repos)
	if err != nil {
		log.Fatalf("[appit-git-server] Repository backups: %v", err)
	}
	var afterPush func(string)
	backupCtx, stopBackups := context.WithCancel(context.Background())
	backupDone := make(chan struct{})
	if backups != nil {
		// Restore before serving: a push into an empty repository would
		// otherwise replace the latest backup with one missing its history.
		restoreCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		restored, err := backups.RestoreMissing(restoreCtx)
		cancel()
		if err != nil {
			log.Fatalf("[appit-git-server] Restore repositories from backup: %v", err)
		}
		if len(restored) > 0 {
			log.Printf("[appit-git-server] Restored %d repositories from backup: %v", len(restored), restored)
		}
		// Re-upload everything once, covering pushes whose backup was lost
		// to an earlier crash.
		local, err := backups.Local()
		if err != nil {
			log.Fatalf("[appit-git-server] List repositories: %v", err)
		}
		for _, slug := range local {
			backups.Notify(slug)
		}
		afterPush = backups.Notify
		go func() { backups.Run(backupCtx, 20*time.Second); close(backupDone) }()
	} else {
		close(backupDone)
		if cfg.AppEnv == "production" {
			log.Fatalf("[appit-git-server] GIT_BACKUP_BUCKET is required when APP_ENV=production")
		}
		log.Printf("[appit-git-server] WARNING: repository backups are disabled (set GIT_BACKUP_BUCKET or GIT_BACKUP_DIR)")
	}

	controlPlane := &gitengine.ControlPlane{BaseURL: cfg.ControlPlaneURL, Token: cfg.InternalAPIToken}
	gitHandler := gitengine.NewHandler(repos, gitengine.HandlerOptions{
		Hook:       controlPlane,
		Authorizer: &gitengine.CachingAuthorizer{Next: controlPlane, TTL: 30 * time.Second},
		AutoCreate: true,
		AfterPush:  afterPush,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","service":"git-server"}`+"\n")
	})
	mux.Handle("/git/", gitHandler)
	var internalOpts []gitengine.InternalOption
	if backups != nil {
		internalOpts = append(internalOpts, gitengine.WithRepoDeleted(backups.Delete))
	}
	mux.Handle("/internal/", gitengine.NewInternalHandler(repos, cfg.InternalAPIToken, internalOpts...))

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
	// Upload backups for the last pushes before exiting.
	stopBackups()
	<-backupDone
}

// openBackups returns the configured repository backup service, or nil.
func openBackups(cfg *config.Config, repos *gitengine.Manager) (*repobackup.Service, error) {
	switch {
	case cfg.GitBackupBucket != "" && cfg.GitBackupDir != "":
		return nil, fmt.Errorf("set GIT_BACKUP_BUCKET or GIT_BACKUP_DIR, not both")
	case cfg.GitBackupBucket != "":
		client, err := builder.NewS3Client(context.Background(), cfg.AWSRegion, cfg.AWSEndpointURL)
		if err != nil {
			return nil, err
		}
		log.Printf("[appit-git-server] Backing up repositories to s3://%s/repos/", cfg.GitBackupBucket)
		return &repobackup.Service{Repos: repos, Store: repobackup.NewS3Store(client, cfg.GitBackupBucket)}, nil
	case cfg.GitBackupDir != "":
		log.Printf("[appit-git-server] Backing up repositories to %s", cfg.GitBackupDir)
		return &repobackup.Service{Repos: repos, Store: repobackup.FileStore{Dir: cfg.GitBackupDir}}, nil
	}
	return nil, nil
}
