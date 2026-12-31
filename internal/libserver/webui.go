package libserver

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed webui_static/*
var webuiStaticFS embed.FS

const prismCSP = "default-src 'none'; " +
	"script-src 'self'; " +
	"style-src 'self'; " +
	"connect-src 'self'; " +
	"img-src 'self' data: blob:; " +
	"media-src 'self' blob:; " +
	"font-src 'self'; " +
	"base-uri 'none'; " +
	"form-action 'none'; " +
	"frame-ancestors 'none'"

func setWebUISecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", prismCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}

// serveWebUI serves the embedded Prism web interface on /, /web, /player,
// /favicon.svg, /favicon.ico, and /web/static/* after s.authorized(r) has passed.
// It returns false for any other path so Plex wire routes and 404 JSON stay untouched.
func (s *Server) serveWebUI(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	switch {
	case cleanPath == "/" || cleanPath == "/web" || cleanPath == "/web/":
		if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
			return true
		}
		if s.maybeRedirectToLAN(w, r) {
			return true
		}
		serveEmbeddedAsset(w, r, "webui_static/library.html", "text/html; charset=utf-8", "no-cache")
		return true

	case cleanPath == "/player" || cleanPath == "/web/player":
		if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
			return true
		}
		if s.maybeRedirectToLAN(w, r) {
			return true
		}
		serveEmbeddedAsset(w, r, "webui_static/player.html", "text/html; charset=utf-8", "no-cache")
		return true

	case cleanPath == "/favicon.svg" || cleanPath == "/favicon.ico":
		if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
			return true
		}
		serveEmbeddedAsset(w, r, "webui_static/favicon.svg", "image/svg+xml", "public, max-age=86400")
		return true

	case strings.HasPrefix(cleanPath, "/web/static/"):
		if !allowMethods(w, r, http.MethodGet, http.MethodHead) {
			return true
		}
		name := strings.TrimPrefix(cleanPath, "/web/static/")
		if name == "" || strings.Contains(name, "/") || strings.Contains(name, "..") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return true
		}
		ct := staticContentType(name)
		if ct == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return true
		}
		serveEmbeddedAsset(w, r, "webui_static/"+name, ct, "no-cache")
		return true
	}
	return false
}

func staticContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".html":
		return "text/html; charset=utf-8"
	default:
		return ""
	}
}

func serveEmbeddedAsset(w http.ResponseWriter, r *http.Request, assetPath, contentType, cacheControl string) {
	data, err := fs.ReadFile(webuiStaticFS, assetPath)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	setWebUISecurityHeaders(w)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
