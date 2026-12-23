package api

import (
	"fmt"
	"net/url"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/haiquand/drey/internal/store"
)

// repositoryNameRE mirrors the repository segment internal/restserver accepts
// (/rest/{repo}/...). Enforcing the same rule here means every repository the
// control plane creates can always be reached by an Agent.
var repositoryNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// maxLocationLength bounds repository locations and backup sources.
const maxLocationLength = 4096

// validateRepositoryName checks the name against the /rest/{repo}/ rule.
func validateRepositoryName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("name must not be empty")
	}
	if !repositoryNameRE.MatchString(trimmed) {
		return "", fmt.Errorf("name must match %s", repositoryNameRE.String())
	}
	return trimmed, nil
}

// validateRepositoryLocation checks a repository location for its type:
//
//   - local: an absolute path without ".." segments, NUL or control characters;
//     the returned value is the cleaned path that gets persisted.
//   - rest: an http(s) URL, optionally prefixed with "rest:", with a host and
//     without embedded credentials. The "rest:" prefix is accepted because the
//     external restic CLI uses it, but userinfo is rejected so a password can
//     never end up in an API response.
func validateRepositoryLocation(repoType store.RepoType, location string) (string, error) {
	trimmed := strings.TrimSpace(location)
	if trimmed == "" {
		return "", fmt.Errorf("location must not be empty")
	}
	if len(trimmed) > maxLocationLength {
		return "", fmt.Errorf("location must be at most %d characters", maxLocationLength)
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("location must not contain control characters")
	}
	switch repoType {
	case store.RepoTypeLocal:
		return validateLocalPath("location", trimmed)
	case store.RepoTypeREST:
		return validateRESTLocation(trimmed)
	default:
		return "", fmt.Errorf("unsupported repository type %q", string(repoType))
	}
}

// validateLocalPath requires an absolute path and rejects parent-directory
// traversal. The value returned is filepath.Clean(path), so duplicate separators
// and a trailing slash are normalised before storage.
func validateLocalPath(field, path string) (string, error) {
	if hasControlChars(path) {
		return "", fmt.Errorf("%s must not contain control characters", field)
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s must be an absolute path", field)
	}
	if hasParentSegment(path) {
		return "", fmt.Errorf("%s must not contain \"..\" segments", field)
	}
	return filepath.Clean(path), nil
}

func normalizeLocalRepositoryLocation(location string) string {
	return filepath.Clean(strings.TrimSpace(location))
}

func localRepositoryLocationChanged(existingLocation, newLocation string) bool {
	return normalizeLocalRepositoryLocation(existingLocation) != normalizeLocalRepositoryLocation(newLocation)
}

func hasParentSegment(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func validateRESTLocation(location string) (string, error) {
	raw := strings.TrimPrefix(location, "rest:")
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("location is not a valid URL: %v", err)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", fmt.Errorf("location must be an http:// or https:// URL")
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("location must include a host")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("location must not embed credentials")
	}
	if hasControlChars(parsed.Path) {
		return "", fmt.Errorf("location must not contain control characters")
	}
	// restic 0.18 requires the "rest:" scheme selector in RESTIC_REPOSITORY
	// ("rest:https://host/repo"); a bare https:// URL is rejected by the CLI.
	// Store the canonical form so the runner always receives a valid location.
	return "rest:" + raw, nil
}

// validateBackupSources requires every local backup source to be an absolute
// path on the Server host without traversal and returns the cleaned list.
func validateBackupSources(sources []string) ([]string, error) {
	return validateBackupSourcesMode(sources, false)
}

// validateBackupSourcesForAgent validates manual backup source paths. Remote
// Agent backups may target a different OS than the Server, so remote paths are
// checked OS-agnostically (POSIX or Windows drive-letter absolute paths) while
// local backups keep strict filepath.IsAbs validation.
func validateBackupSourcesForAgent(sources []string, agentID string) ([]string, error) {
	return validateBackupSourcesMode(sources, strings.TrimSpace(agentID) != "")
}

func validateBackupSourcesMode(sources []string, remote bool) ([]string, error) {
	cleaned := make([]string, 0, len(sources))
	for i, source := range sources {
		field := fmt.Sprintf("sources[%d]", i)
		trimmed := strings.TrimSpace(source)
		if trimmed == "" {
			return nil, fmt.Errorf("%s must not be empty", field)
		}
		if len(trimmed) > maxLocationLength {
			return nil, fmt.Errorf("%s must be at most %d characters", field, maxLocationLength)
		}
		if hasControlChars(trimmed) {
			return nil, fmt.Errorf("%s must not contain control characters", field)
		}
		var (
			path string
			err  error
		)
		if remote {
			path, err = validateRemoteBackupSourcePath(field, trimmed)
		} else {
			path, err = validateLocalPath(field, trimmed)
		}
		if err != nil {
			return nil, err
		}
		cleaned = append(cleaned, path)
	}
	return cleaned, nil
}

func isWindowsAbsolutePath(value string) bool {
	if len(value) < 3 {
		return false
	}
	c := value[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) &&
		value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

func validateRemoteBackupSourcePath(field, value string) (string, error) {
	if !strings.HasPrefix(value, "/") && !isWindowsAbsolutePath(value) {
		return "", fmt.Errorf("%s must be an absolute path", field)
	}
	if hasParentSegment(value) {
		return "", fmt.Errorf("%s must not contain \"..\" segments", field)
	}
	if isWindowsAbsolutePath(value) {
		// Preserve Windows separators regardless of the Server OS; restic on
		// the Agent evaluates the path on the remote host.
		return value, nil
	}
	return pathpkg.Clean(value), nil
}

// validateBackupExcludes rejects control characters and empty patterns. Exclude
// patterns are restic globs, so they are not required to be absolute paths and
// are returned trimmed but otherwise untouched.
func validateBackupExcludes(excludes []string) ([]string, error) {
	cleaned := make([]string, 0, len(excludes))
	for i, exclude := range excludes {
		field := fmt.Sprintf("excludes[%d]", i)
		trimmed := strings.TrimSpace(exclude)
		if trimmed == "" {
			return nil, fmt.Errorf("%s must not be empty", field)
		}
		if hasControlChars(trimmed) {
			return nil, fmt.Errorf("%s must not contain control characters", field)
		}
		// Excludes are restic globs, but a parent-directory segment is never a
		// legitimate exclusion and would otherwise slip through as an opaque
		// pattern.
		if hasParentSegment(trimmed) {
			return nil, fmt.Errorf("%s must not contain \"..\" segments", field)
		}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned, nil
}

func hasControlChars(value string) bool {
	for i := 0; i < len(value); i++ {
		if b := value[i]; b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

// validateSnapshotID bounds and sanitises a restic snapshot id. Snapshot ids are
// hex strings (possibly abbreviated); they never contain path separators,
// traversal segments, NUL or control characters.
func validateSnapshotID(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("snapshot id must not be empty")
	}
	if len(trimmed) > 128 {
		return "", fmt.Errorf("snapshot id must be at most 128 characters")
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("snapshot id must not contain control characters")
	}
	if hasParentSegment(trimmed) {
		return "", fmt.Errorf("snapshot id must not contain \"..\" segments")
	}
	return trimmed, nil
}

// validateSnapshotPath validates a path inside a snapshot (as accepted by restic
// ls/dump). Paths may be absolute, but must not contain NUL, control characters
// or parent-directory traversal.
func validateSnapshotPath(field, value string, required bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return "", fmt.Errorf("%s must not be empty", field)
		}
		return "", nil
	}
	if len(trimmed) > maxLocationLength {
		return "", fmt.Errorf("%s must be at most %d characters", field, maxLocationLength)
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("%s must not contain control characters", field)
	}
	if hasParentSegment(trimmed) {
		return "", fmt.Errorf("%s must not contain \"..\" segments", field)
	}
	return trimmed, nil
}
