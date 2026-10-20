package web

import (
	"embed"
	"io/fs"
	"net/http"
)

// The frontend is built before Go compilation; no placeholder assets ship.
//
//go:embed dist
var bundle embed.FS

// NewHandler serves the console bundle compiled into this exact binary.
func NewHandler() (http.Handler, error) {
	files, err := fs.Sub(bundle, "dist")
	if err != nil {
		return nil, err
	}
	return newHandler(files)
}
