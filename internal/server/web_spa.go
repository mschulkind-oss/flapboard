package server

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

// spaNotBuiltBody is served when the bundle has not been built yet.
const spaNotBuiltBody = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Flapboard web bundle missing</title></head>
<body><h1>Web bundle not built</h1>
<p>The Flapboard web UI bundle (web/dist/index.html) is missing from this binary.
Run <code>just web-sync</code> (or <code>just build</code>) and rebuild.</p>
</body></html>
`

// handleSPA serves the embedded SPA shell. The body is the same for every
// browser route, so the shell never reveals whether a ticket exists.
func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	body, err := fs.ReadFile(s.webDist, "index.html")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(spaNotBuiltBody))
			return
		}
		http.Error(w, "web bundle unreadable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// handleSPAAsset serves files under assets/ from the bundle. Directories and
// missing files answer 404, so the bundle listing is never exposed.
func (s *Server) handleSPAAsset(w http.ResponseWriter, r *http.Request) {
	rel := r.PathValue("path")
	if rel == "" || strings.HasSuffix(rel, "/") || strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	name := "assets/" + rel
	info, err := fs.Stat(s.webDist, name)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	body, err := fs.ReadFile(s.webDist, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ct := contentTypeForAsset(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func contentTypeForAsset(name string) string {
	switch {
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".woff2"):
		return "font/woff2"
	case strings.HasSuffix(name, ".json"):
		return "application/json"
	}
	return ""
}
