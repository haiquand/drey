// Package assets serves the embedded Drey web UI.
//
// The production binary embeds the static SPA build created by
// `make web-build`. Tests can pass any fs.FS, which keeps the server behaviour
// independent from the generated dist directory.
package assets

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed all:dist
var embeddedDist embed.FS

var embeddedHandler http.Handler

func init() {
	dist, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		panic("assets: embedded dist: " + err.Error())
	}
	embeddedHandler = NewHandler(dist)
}

// Handler returns the handler backed by the embedded web build.
func Handler() http.Handler {
	return embeddedHandler
}

// NewHandler returns an SPA handler backed by fsys. The filesystem root is the
// directory that contains index.html and the _app directory.
func NewHandler(fsys fs.FS) http.Handler {
	return &handler{fsys: fsys}
}

type handler struct {
	fsys fs.FS
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	cleaned, ok := cleanPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	lower := strings.ToLower(cleaned)
	if strings.HasSuffix(lower, ".br") || strings.HasSuffix(lower, ".gz") {
		// Precompressed sidecars are an implementation detail. Never expose them
		// as standalone files.
		http.NotFound(w, r)
		return
	}

	name := strings.TrimPrefix(cleaned, "/")
	if name == "" || name == "index.html" {
		h.serveIndex(w, r)
		return
	}
	if h.serveFile(w, r, name, false) {
		return
	}
	if looksLikeAsset(name) {
		http.NotFound(w, r)
		return
	}
	h.serveIndex(w, r)
}

func (h *handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	if !h.isRegularFile("index.html") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("Web UI assets not built; run make web-build\n"))
		}
		return
	}
	if !h.serveFile(w, r, "index.html", true) {
		h.unavailable(w, r)
	}
}

func (h *handler) unavailable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte("Web UI assets not built; run make web-build\n"))
	}
}

// serveFile serves name if it is an existing regular file. The returned bool
// reports whether a response was written.
func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name string, forceNoCache bool) bool {
	if !h.isRegularFile(name) {
		return false
	}

	data, err := fs.ReadFile(h.fsys, name)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return true
	}

	encoding, sidecar := h.chooseEncoding(r.Header.Values("Accept-Encoding"), name)
	if sidecar != "" {
		compressed, err := fs.ReadFile(h.fsys, sidecar)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return true
		}
		data = compressed
	}

	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		if encoding == "" {
			contentType = http.DetectContentType(data)
		} else {
			contentType = "application/octet-stream"
		}
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if encoding != "" {
		w.Header().Set("Content-Encoding", encoding)
	}
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Cache-Control", cacheControl(name, forceNoCache))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
	return true
}

func (h *handler) chooseEncoding(headerValues []string, name string) (string, string) {
	header := strings.Join(headerValues, ",")
	if acceptsEncoding(header, "br") {
		sidecar := name + ".br"
		if h.isRegularFile(sidecar) {
			return "br", sidecar
		}
	}
	if acceptsEncoding(header, "gzip") {
		sidecar := name + ".gz"
		if h.isRegularFile(sidecar) {
			return "gzip", sidecar
		}
	}
	return "", ""
}

func (h *handler) isRegularFile(name string) bool {
	info, err := fs.Stat(h.fsys, name)
	return err == nil && !info.IsDir()
}

func acceptsEncoding(header, encoding string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(part, ";")
		token := strings.ToLower(strings.TrimSpace(fields[0]))
		if token != encoding && token != "*" {
			continue
		}
		quality := 1.0
		for _, param := range fields[1:] {
			keyValue := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(keyValue) != 2 || !strings.EqualFold(strings.TrimSpace(keyValue[0]), "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(keyValue[1]), 64)
			if err != nil {
				quality = 0
				break
			}
			quality = parsed
		}
		if quality > 0 {
			return true
		}
	}
	return false
}

func cacheControl(name string, forceNoCache bool) string {
	if forceNoCache || name == "index.html" {
		return "no-cache"
	}
	if strings.HasPrefix(name, "_app/immutable/") {
		return "public, max-age=31536000, immutable"
	}
	return "public, max-age=3600"
}

func looksLikeAsset(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".cjs", ".css", ".map", ".json", ".html",
		".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".ico",
		".woff", ".woff2", ".ttf", ".otf", ".txt", ".xml", ".wasm":
		return true
	default:
		return false
	}
}

// cleanPath rejects dot-prefixed segments, traversal and backslashes before
// normalising the request path.
func cleanPath(raw string) (string, bool) {
	if raw == "" {
		return "/", true
	}
	if strings.ContainsRune(raw, '\x00') || strings.Contains(raw, "\\") {
		return "", false
	}
	if !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == "" {
			continue
		}
		if segment == "." || segment == ".." || strings.HasPrefix(segment, ".") {
			return "", false
		}
	}
	cleaned := path.Clean(raw)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	for _, segment := range strings.Split(strings.TrimPrefix(cleaned, "/"), "/") {
		if segment != "" && strings.HasPrefix(segment, ".") {
			return "", false
		}
	}
	return cleaned, true
}
