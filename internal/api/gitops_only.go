package api

import (
	"fmt"
	"net/http"
	stdpath "path"
	"strings"
)

// EnvGitOpsOnly enables strict GitOps-only mode (DREY_GITOPS_ONLY=true),
// rejecting direct API/UI mutations to declarative resources (repositories,
// sources, backups) and automatically applying conflict-free GitOps syncs.
const EnvGitOpsOnly = "DREY_GITOPS_ONLY"

// ErrCodeGitOpsOnlyMode is the machine-readable error code returned with HTTP
// 403 Forbidden when DREY_GITOPS_ONLY=true rejects a mutating request.
const ErrCodeGitOpsOnlyMode = "gitops_only_mode"

type gitopsOnlyAPIError struct {
	ErrorBody errorBody `json:"error"`
}

func (e *gitopsOnlyAPIError) Error() string {
	return e.ErrorBody.Message
}

func (e *gitopsOnlyAPIError) GetStatus() int {
	return http.StatusForbidden
}

func gitopsOnlyError(resource string) error {
	return &gitopsOnlyAPIError{
		ErrorBody: errorBody{
			Code:    ErrCodeGitOpsOnlyMode,
			Message: fmt.Sprintf("direct modification of %s is disabled in DREY_GITOPS_ONLY mode; manage declarative resources through GitOps", resource),
		},
	}
}

// isDeclarativeWriteBlocked reports whether method + path is a direct mutation
// of a declarative resource (repositories, sources, or backups) that must be
// rejected when DREY_GITOPS_ONLY=true.
//
// Allowed exceptions under /repos, /sources, and /backups:
//   - safe methods (GET, HEAD, OPTIONS)
//   - POST /api/v1/repos/validate-path (read-only path check)
//   - POST /api/v1/repos/{id}/check (maintenance)
//   - POST /api/v1/repos/{id}/unlock (maintenance)
//   - POST /api/v1/repos/{id}/restore (restore)
//   - POST/DELETE /api/v1/repos/{id}/tokens* (Agent/REST credential management)
//   - POST /api/v1/backups/{id}/backup (manual run trigger)
//   - POST /api/v1/backups/pause-all and /resume-all (global runtime pause)
//
// POST /api/v1/yaml/apply is evaluated inside applyDeclarativeYAML after
// parsing the bundle so hook-only bundles remain allowed while bundles writing
// repositories, sources, backups, or jobs return 403 gitops_only_mode.
func isDeclarativeWriteBlocked(method, path string) (string, bool) {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return "", false
	}
	cleaned := stdpath.Clean(path)
	if !strings.HasPrefix(cleaned, apiPrefix+"/") {
		return "", false
	}
	rest := strings.TrimPrefix(cleaned, apiPrefix+"/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", false
	}

	switch parts[0] {
	case "repos":
		if len(parts) == 1 {
			// POST /api/v1/repos
			return "repositories", true
		}
		if len(parts) == 2 {
			// POST /api/v1/repos/validate-path is read-only preflight.
			if parts[1] == "validate-path" && method == http.MethodPost {
				return "", false
			}
			// POST /api/v1/repos/yaml, PATCH/DELETE /api/v1/repos/{id}
			return "repositories", true
		}
		if len(parts) == 3 {
			switch parts[2] {
			case "check", "copy", "unlock", "restore":
				if method == http.MethodPost {
					return "", false
				}
			case "tokens":
				return "", false
			case "yaml":
				return "repositories", true
			}
		}
		if len(parts) == 4 && parts[2] == "tokens" {
			return "", false
		}
		return "repositories", true

	case "sources":
		// All mutating /api/v1/sources* routes (CRUD and /yaml) are blocked.
		return "sources", true

	case "backups":
		if len(parts) == 1 {
			// POST /api/v1/backups
			return "backups", true
		}
		if len(parts) == 2 {
			if (parts[1] == "pause-all" || parts[1] == "resume-all") && method == http.MethodPost {
				return "", false
			}
			// POST /api/v1/backups/yaml, PATCH/PUT/DELETE /api/v1/backups/{id}
			return "backups", true
		}
		if len(parts) == 3 {
			if parts[2] == "backup" && method == http.MethodPost {
				return "", false
			}
			if parts[2] == "yaml" {
				return "backups", true
			}
		}
		return "backups", true

	default:
		return "", false
	}
}

// requireWritableDeclarativeMode enforces DREY_GITOPS_ONLY=true by rejecting
// direct mutating requests against repositories, sources, and backups with
// 403 Forbidden and error code gitops_only_mode.
func (s *Server) requireWritableDeclarativeMode(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.gitopsOnly {
			next.ServeHTTP(w, r)
			return
		}
		if resource, blocked := isDeclarativeWriteBlocked(r.Method, r.URL.Path); blocked {
			writeError(w, http.StatusForbidden, ErrCodeGitOpsOnlyMode,
				fmt.Sprintf("direct modification of %s is disabled in DREY_GITOPS_ONLY mode; manage declarative resources through GitOps", resource))
			return
		}
		next.ServeHTTP(w, r)
	})
}
