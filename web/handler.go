// Package web serves the console assets embedded in a control-plane release.
package web

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

const consoleCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

func newHandler(files fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, fmt.Errorf("read console bundle (run make web-build): %w", err)
	}
	if len(index) == 0 {
		return nil, errors.New("console bundle index is empty; run make web-build")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", consoleCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.URL.Path != "/console" && !strings.HasPrefix(r.URL.Path, "/console/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/console" {
			http.Redirect(w, r, "/console/", http.StatusPermanentRedirect)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/console/")
		// A decoded percent is rejected as well, so nested encodings cannot
		// change the meaning of a console route after an intermediary decodes it.
		escaped := strings.ToLower(r.URL.EscapedPath())
		if strings.ContainsAny(name, "\\%\x00") || strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") || strings.Contains(escaped, "%2e") || (name != "" && path.Clean(name) != strings.TrimSuffix(name, "/")) || strings.HasPrefix(name, "/") {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(files, name)
		isAsset := strings.HasPrefix(name, "assets/")
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) && name != "" {
				http.NotFound(w, r)
				return
			}
			if isAsset || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			data, name = index, "index.html"
		}
		if name == "index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else {
			if kind := mime.TypeByExtension(path.Ext(name)); kind != "" {
				w.Header().Set("Content-Type", kind)
			}
			if isAsset {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	}), nil
}
