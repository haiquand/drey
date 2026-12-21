package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

const (
	// EnvAdminToken holds the single-admin bearer token directly.
	EnvAdminToken = "DREY_ADMIN_TOKEN"
	// EnvAdminTokenFile points at a file holding the admin bearer token.
	EnvAdminTokenFile = "DREY_ADMIN_TOKEN_FILE"

	// maxAdminTokenFileBytes bounds how much is read from EnvAdminTokenFile.
	maxAdminTokenFileBytes = 4096
	// minAdminTokenBytes is the minimum length accepted for an admin token.
	minAdminTokenBytes = 16
	// bearerScheme is the Authorization scheme used by the admin token.
	bearerScheme = "bearer"
)

// LoadAdminTokenFromEnv resolves the single-admin bearer token from
// DREY_ADMIN_TOKEN or DREY_ADMIN_TOKEN_FILE.
//
// An empty token means "authentication disabled" and is returned as ("", nil).
// Configuring both sources at once is rejected. The file is read through a
// bounded reader and the token is trimmed, so a trailing newline from
// `openssl rand -hex 32 > token.txt` is accepted. The token is never logged.
func LoadAdminTokenFromEnv(getenv func(string) string, openFile func(string) (io.ReadCloser, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if openFile == nil {
		openFile = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	}
	inline := strings.TrimSpace(getenv(EnvAdminToken))
	path := strings.TrimSpace(getenv(EnvAdminTokenFile))
	switch {
	case inline == "" && path == "":
		return "", nil
	case inline != "" && path != "":
		return "", fmt.Errorf("set only one of %s or %s", EnvAdminToken, EnvAdminTokenFile)
	case inline != "":
		return validateAdminToken(inline)
	}

	file, err := openFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot open admin token file: %v", err)
	}
	defer func() { _ = file.Close() }()
	material, err := io.ReadAll(io.LimitReader(file, maxAdminTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read admin token file: %v", err)
	}
	if len(material) > maxAdminTokenFileBytes {
		return "", fmt.Errorf("admin token file exceeds %d bytes", maxAdminTokenFileBytes)
	}
	return validateAdminToken(strings.TrimSpace(string(material)))
}

func validateAdminToken(token string) (string, error) {
	if len(token) < minAdminTokenBytes {
		return "", fmt.Errorf("admin token must be at least %d bytes; generate one with `openssl rand -hex 32` and set %s or %s",
			minAdminTokenBytes, EnvAdminToken, EnvAdminTokenFile)
	}
	if hasControlChars(token) {
		return "", fmt.Errorf("admin token must not contain control characters; use a single line from `openssl rand -hex 32`")
	}
	return token, nil
}

func hashAdminToken(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

// requireAdmin enforces the single-admin bearer token on every /api/v1 request,
// including the SSE stream. The schema-only OpenAPI document routes are the one
// deliberate exception: /docs is public and Huma's UI fetches the spec without
// Authorization, so those exact GET/HEAD document paths stay public. Every other
// /api/v1 endpoint remains protected. /healthz and the REST backend (/rest/,
// mounted by cmd/server with its own RepoToken Basic Auth) are never touched by
// this middleware.
//
// Only the standard `Authorization: Bearer <token>` header is accepted. Tokens
// in query parameters are deliberately not supported: they leak into access
// logs and proxy logs, and browser EventSource clients should use a fetch-based
// stream that can set headers instead.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authEnabled || !underAPIPrefix(r.URL.Path) || isPublicOpenAPIDocumentRequest(r) || isAgentWebSocketRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		token, ok := bearerToken(r)
		if !ok {
			writeUnauthorized(w)
			return
		}
		candidate := hashAdminToken(token)
		if subtle.ConstantTimeCompare(candidate[:], s.adminTokenHash[:]) != 1 {
			writeUnauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func underAPIPrefix(path string) bool {
	return path == apiPrefix || strings.HasPrefix(path, apiPrefix+"/")
}

// isPublicOpenAPIDocumentRequest reports whether r targets one of Huma's
// schema-only OpenAPI document routes. These documents contain no secrets and
// must be readable by the public /docs UI, which cannot attach the admin Bearer
// token. Exact path matching keeps every other /api/v1 route protected.
func isPublicOpenAPIDocumentRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch r.URL.Path {
	case apiPrefix + "/openapi.json",
		apiPrefix + "/openapi.yaml",
		apiPrefix + "/openapi-3.0.json",
		apiPrefix + "/openapi-3.0.yaml":
		return true
	default:
		return false
	}
}

// isAgentWebSocketRequest reports whether r targets the Agent WebSocket
// endpoint. That endpoint authenticates with its own drey_ag_ Bearer token, so
// it bypasses the human/admin bearer token middleware and is guarded inside
// the agenthub Hub instead.
func isAgentWebSocketRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == apiPrefix+"/agents/ws"
}

func bearerToken(r *http.Request) (string, bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	prefix := bearerScheme + " "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="drey"`)
	writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing admin token")
}
