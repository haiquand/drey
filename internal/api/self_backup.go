package api

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/haiquand/drey/internal/store"
)

// canonicalContainmentPath resolves path for containment checks. It uses
// filepath.EvalSymlinks on the path (or on its nearest existing ancestor when
// the leaf does not exist yet) and falls back to filepath.Abs + Clean, so a
// symlink cannot disguise a source that contains Drey's data or repository.
func canonicalContainmentPath(path string) string {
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

// pathsOverlap reports whether a and b are equal or one contains the other.
func pathsOverlap(a, b string) bool {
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

func protectedDreyPaths(repository *store.Repository, dataDir, repoDir string) []string {
	protected := make([]string, 0, 3)
	for _, candidate := range []string{dataDir, repoDir} {
		if strings.TrimSpace(candidate) != "" {
			protected = append(protected, candidate)
		}
	}
	if repository != nil && repository.Type == store.RepoTypeLocal && strings.TrimSpace(repository.Location) != "" {
		protected = append(protected, repository.Location)
	}
	return protected
}

func validateSourceContainment(sources []string, protected []string) error {
	normalizedProtected := make([]string, 0, len(protected))
	for _, candidate := range protected {
		if canonical := canonicalContainmentPath(candidate); canonical != "" {
			normalizedProtected = append(normalizedProtected, canonical)
		}
	}
	if len(normalizedProtected) == 0 {
		return nil
	}
	for _, source := range sources {
		normalizedSource := canonicalContainmentPath(source)
		if normalizedSource == "" {
			continue
		}
		for _, candidate := range normalizedProtected {
			if pathsOverlap(normalizedSource, candidate) {
				return fmt.Errorf("source path %q conflicts with protected Drey state path %q; a backup source must not contain or be inside the target local repository or data directory", source, candidate)
			}
		}
	}
	return nil
}

// validateBackupSourcesNotSelf rejects local backup sources that overlap the
// target local repository directory or DREY_DATA_DIR. Remote Agent backups
// resolve source paths on another host, so server paths are not comparable.
func (s *Server) validateBackupSourcesNotSelf(repository *store.Repository, agentID string, sources []string) error {
	if strings.TrimSpace(agentID) != "" {
		return nil
	}
	return validateSourceContainment(sources, protectedDreyPaths(repository, s.dataDir, s.repoDir))
}

func (s *Server) validateSourcePathsAgainstDataDir(paths []string) error {
	return validateSourceContainment(paths, protectedDreyPaths(nil, s.dataDir, s.repoDir))
}
