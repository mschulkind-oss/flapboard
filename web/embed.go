// Package web embeds the built Vite + React single-page app.
//
// The bundle lives in web/dist, written by `just web-sync` from frontend/.
// Only web/dist/.gitkeep is tracked, so `go build` succeeds on a fresh checkout
// without npm (pack builds rely on this).
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist returns the built frontend rooted at the bundle directory, so
// "index.html" and "assets/..." resolve directly.
func Dist() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		// fs.Sub only fails when the prefix is invalid, which the embed
		// directive above rules out at compile time.
		panic("web: dist prefix missing from embed: " + err.Error())
	}
	return sub
}

// IndexHTML returns the SPA shell. It wraps fs.ErrNotExist when no bundle has
// been built yet, so callers can answer with a `just web-sync` hint instead of
// failing.
func IndexHTML() ([]byte, error) {
	return fs.ReadFile(Dist(), "index.html")
}
