package gitengine

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"github.com/app2it/app2it/pkg/models"
)

const (
	serviceUploadPack  = "git-upload-pack"
	serviceReceivePack = "git-receive-pack"

	// DefaultMaxPushBytes caps the size of a single push request body.
	DefaultMaxPushBytes int64 = 512 << 20

	// maxFetchBytes caps a clone or fetch request, which only lists commits.
	maxFetchBytes int64 = 10 << 20
)

// HandlerOptions configures the Smart HTTP handler.
type HandlerOptions struct {
	// Hook is notified after each push that updates a branch. Optional.
	Hook PushHook
	// Authorizer checks HTTP Basic credentials (the password is the user's
	// API token) on every request. Nil disables authentication; only tests
	// should do that.
	Authorizer Authorizer
	// AutoCreate creates a bare repository on the first push to an unknown slug.
	AutoCreate bool
	// MaxPushBytes limits push request bodies. Defaults to DefaultMaxPushBytes.
	MaxPushBytes int64
	// AfterPush is called once refs are updated by a push that applied at
	// least one ref change (e.g. to schedule a backup). It must not block.
	AfterPush func(slug string)
}

// Handler serves repositories over the Git Smart HTTP protocol at
// /git/{slug}.git/info/refs, /git-upload-pack, and /git-receive-pack.
type Handler struct {
	mgr  *Manager
	opts HandlerOptions
	mux  *http.ServeMux
}

// NewHandler returns a Smart HTTP handler for the repositories in mgr.
func NewHandler(mgr *Manager, opts HandlerOptions) *Handler {
	if opts.MaxPushBytes <= 0 {
		opts.MaxPushBytes = DefaultMaxPushBytes
	}
	h := &Handler{mgr: mgr, opts: opts, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /git/{repo}/info/refs", h.infoRefs)
	h.mux.HandleFunc("POST /git/{repo}/git-upload-pack", h.serveUploadPack)
	h.mux.HandleFunc("POST /git/{repo}/git-receive-pack", h.serveReceivePack)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

// slugFromRequest extracts the project slug from the {repo} path segment,
// accepting both "demo.git" and "demo".
func slugFromRequest(r *http.Request) (string, bool) {
	slug := strings.TrimSuffix(r.PathValue("repo"), ".git")
	return slug, ValidSlug(slug)
}

func (h *Handler) infoRefs(w http.ResponseWriter, r *http.Request) {
	slug, ok := slugFromRequest(r)
	if !ok {
		http.Error(w, "invalid repository name", http.StatusNotFound)
		return
	}

	service := r.URL.Query().Get("service")
	switch service {
	case serviceUploadPack:
		if _, ok := h.authorize(w, r, slug, models.GitRead); !ok {
			return
		}
	case serviceReceivePack:
		// Authorize first so an unregistered slug never creates a repository.
		if _, ok := h.authorize(w, r, slug, models.GitWrite); !ok {
			return
		}
		if h.opts.AutoCreate {
			created, err := h.mgr.EnsureRepo(slug)
			if err != nil {
				log.Printf("[gitengine] create repo %q: %v", slug, err)
				http.Error(w, "failed to create repository", http.StatusInternalServerError)
				return
			}
			if created {
				log.Printf("[gitengine] created bare repository %s", h.mgr.RepoPath(slug))
			}
		}
	default:
		http.Error(w, "only the smart HTTP protocol is supported", http.StatusForbidden)
		return
	}

	if !h.mgr.Exists(slug) {
		http.Error(w, "repository not found", http.StatusNotFound)
		return
	}

	ar, err := h.advertise(r.Context(), slug, service)
	if err != nil {
		log.Printf("[gitengine] advertise refs for %q: %v", slug, err)
		http.Error(w, "failed to read repository", http.StatusInternalServerError)
		return
	}
	ar.Prefix = [][]byte{[]byte("# service=" + service), pktline.Flush}

	w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	if err := ar.Encode(w); err != nil {
		log.Printf("[gitengine] encode advertisement for %q: %v", slug, err)
	}
}

// advertise lists the repository's refs and capabilities for service.
func (h *Handler) advertise(ctx context.Context, slug, service string) (*packp.AdvRefs, error) {
	srv := server.NewServer(repoLoader{h.mgr})
	ep := &transport.Endpoint{Protocol: "file", Path: slug}

	if service == serviceUploadPack {
		sess, err := srv.NewUploadPackSession(ep, nil)
		if err != nil {
			return nil, err
		}
		defer sess.Close()
		return sess.AdvertisedReferencesContext(ctx)
	}

	sess, err := srv.NewReceivePackSession(ep, nil)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	ar, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := receivePackCapabilities(ar.Capabilities); err != nil {
		return nil, err
	}
	return ar, nil
}

func (h *Handler) serveUploadPack(w http.ResponseWriter, r *http.Request) {
	slug, ok := slugFromRequest(r)
	if !ok {
		http.Error(w, "invalid repository name", http.StatusNotFound)
		return
	}
	if _, ok := h.authorize(w, r, slug, models.GitRead); !ok {
		return
	}
	body, err := requestBody(w, r, maxFetchBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer body.Close()

	// Decoding happens before any output, so errors can still set a status.
	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	rw := &trackingWriter{w: w}
	if err := h.mgr.uploadPack(r.Context(), slug, body, rw); err != nil {
		if rw.wrote {
			log.Printf("[gitengine] upload-pack %q: %v", slug, err)
			return
		}
		writeServiceError(w, err)
	}
}

func (h *Handler) serveReceivePack(w http.ResponseWriter, r *http.Request) {
	slug, ok := slugFromRequest(r)
	if !ok {
		http.Error(w, "invalid repository name", http.StatusNotFound)
		return
	}
	identity, ok := h.authorize(w, r, slug, models.GitWrite)
	if !ok {
		return
	}
	body, err := requestBody(w, r, h.opts.MaxPushBytes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer body.Close()
	// Before a push larger than http.postBuffer (1 MiB by default), git sends
	// a probe holding only a flush packet to check authentication without
	// streaming the pack; answer it like git-http-backend, with no output.
	buffered := bufio.NewReader(body)
	if head, err := buffered.Peek(5); string(head) == "0000" && errors.Is(err, io.EOF) {
		w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		return
	}
	body = io.NopCloser(buffered)

	res, err := h.mgr.receivePack(r.Context(), slug, body)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	pushedBy := ""
	if identity != nil {
		pushedBy = identity.Email
	}
	messages := h.afterReceive(r.Context(), slug, pushedBy, res)

	w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	if err := res.writeReport(w, messages); err != nil {
		log.Printf("[gitengine] write receive-pack report for %q: %v", slug, err)
	}
}

// afterReceive logs a push, schedules its backup and runs the push hook,
// returning the messages to show the builder.
func (h *Handler) afterReceive(ctx context.Context, slug, pushedBy string, res *receivePackResult) []string {
	logUpdates(slug, res)
	if h.opts.AfterPush != nil {
		for _, u := range res.updates {
			if u.Err == nil {
				h.opts.AfterPush(slug)
				break
			}
		}
	}
	return h.runHook(ctx, slug, pushedBy, res.updates)
}

// runHook dispatches push events for the updated branches and collects the
// messages to show the builder. Refs are already updated at this point, so
// hook failures are reported but never reject the push.
func (h *Handler) runHook(ctx context.Context, slug, pushedBy string, updates []RefUpdate) []string {
	if h.opts.Hook == nil {
		return nil
	}
	events, err := h.mgr.pushEvents(slug, pushedBy, updates)
	if err != nil {
		log.Printf("[gitengine] build push events for %q: %v", slug, err)
		return []string{"app2it: failed to read pushed commits; no deployment was started"}
	}

	var messages []string
	for _, ev := range events {
		msg, err := h.opts.Hook.OnPush(ctx, ev)
		if err != nil {
			log.Printf("[gitengine] push hook for %s@%s: %v", slug, ev.Branch, err)
			messages = append(messages, fmt.Sprintf("app2it: could not start deployment for %s: %v", ev.Branch, err))
			continue
		}
		if msg != "" {
			messages = append(messages, "app2it: "+msg)
		}
	}
	return messages
}

// authorize checks the request's Basic credentials for action on slug,
// writing the error response itself when access is denied. The returned
// identity is nil when authentication is disabled.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, slug, action string) (*Identity, bool) {
	if h.opts.Authorizer == nil {
		return nil, true
	}
	// git sends credentials only after a 401 challenge. The username is
	// ignored; the password is the user's app2it API token.
	_, token, ok := r.BasicAuth()
	if !ok || token == "" {
		challenge(w)
		return nil, false
	}
	id, err := h.opts.Authorizer.Authorize(r.Context(), token, slug, action)
	switch {
	case err == nil:
		return id, true
	case errors.Is(err, ErrUnauthenticated):
		challenge(w)
	case errors.Is(err, ErrNoAccess):
		http.Error(w, "repository not found", http.StatusNotFound)
	case errors.Is(err, ErrReadOnly):
		http.Error(w, ErrReadOnly.Error()+"; ask the project's owner for the builder role", http.StatusForbidden)
	default:
		log.Printf("[gitengine] authorize %s %s: %v", action, slug, err)
		http.Error(w, "authorization service unavailable", http.StatusBadGateway)
	}
	return nil, false
}

func challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="app2it"`)
	http.Error(w, "authentication required: use your app2it API token as the password", http.StatusUnauthorized)
}

func logUpdates(slug string, res *receivePackResult) {
	if res.unpack != nil {
		log.Printf("[gitengine] push to %q failed: %v", slug, res.unpack)
	}
	for _, u := range res.updates {
		if u.Err != nil {
			log.Printf("[gitengine] push %s %s rejected: %v", slug, u.Name, u.Err)
			continue
		}
		log.Printf("[gitengine] push %s %s %s %s..%s", slug, u.Action(), u.Name, short(u.Old.String()), short(u.New.String()))
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// requestBody returns the request body, transparently decompressing gzip
// bodies that git sends for larger negotiations. The limit applies before and
// after decompression.
func requestBody(w http.ResponseWriter, r *http.Request, limit int64) (io.ReadCloser, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if r.Header.Get("Content-Encoding") != "gzip" {
		return r.Body, nil
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		return nil, fmt.Errorf("invalid gzip body: %w", err)
	}
	return http.MaxBytesReader(w, zr, limit), nil
}

func writeServiceError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, ErrRepoNotFound):
		http.Error(w, "repository not found", http.StatusNotFound)
	case errors.As(err, &maxErr):
		http.Error(w, "request exceeds maximum size", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// trackingWriter records whether any response bytes have been written.
type trackingWriter struct {
	w     http.ResponseWriter
	wrote bool
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	t.wrote = true
	return t.w.Write(p)
}

// repoLoader resolves go-git transport endpoints to managed bare repositories.
type repoLoader struct{ mgr *Manager }

func (l repoLoader) Load(ep *transport.Endpoint) (storer.Storer, error) {
	if !l.mgr.Exists(ep.Path) {
		return nil, transport.ErrRepositoryNotFound
	}
	return filesystem.NewStorage(osfs.New(l.mgr.RepoPath(ep.Path)), cache.NewObjectLRUDefault()), nil
}
