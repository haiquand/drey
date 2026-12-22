package core

import (
	"fmt"
	"path/filepath"
	"strings"
)

// CanonicalContainmentPath resolves path for self-backup containment checks.
// It uses filepath.EvalSymlinks on the path (or on its nearest existing
// ancestor when the leaf does not exist yet) and falls back to filepath.Abs +
// Clean, so a symlink cannot disguise a source that contains or lives inside
// Drey's data directory or a repository directory.
func CanonicalContainmentPath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	current := filepath.Clean(abs)
	var suffix []string
	for {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		suffix = append([]string{filepath.Base(current)}, suffix...)
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			parts := append([]string{resolved}, suffix...)
			return filepath.Clean(filepath.Join(parts...))
		}
		current = parent
	}
	return filepath.Clean(abs)
}

// PathsOverlap reports whether a and b are equal or one contains the other.
func PathsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if a == b {
		return true
	}
	rel, err := filepath.Rel(a, b)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return true
	}
	rel, err = filepath.Rel(b, a)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return true
	}
	return false
}

// ValidateSourceContainment rejects any source path that equals, contains or
// is contained by one of protected (for example DREY_DATA_DIR, the managed
// repository root, or the target local repository path). This is the shared
// self-backup guard used by REST, YAML, bundle and GitOps write paths; because
// it lives in internal/core it can be imported by GitOps sync without cycles.
func ValidateSourceContainment(sources, protected []string) error {
	normalizedProtected := make([]string, 0, len(protected))
	for _, candidate := range protected {
		if canonical := CanonicalContainmentPath(candidate); canonical != "" {
			normalizedProtected = append(normalizedProtected, canonical)
		}
	}
	if len(normalizedProtected) == 0 {
		return nil
	}
	for _, source := range sources {
		normalizedSource := CanonicalContainmentPath(source)
		if normalizedSource == "" {
			continue
		}
		for _, candidate := range normalizedProtected {
			if PathsOverlap(normalizedSource, candidate) {
				return fmt.Errorf("source path %q conflicts with protected Drey state path %q; a backup source must not contain or be inside the target local repository or data directory", source, candidate)
			}
		}
	}
	return nil
}
