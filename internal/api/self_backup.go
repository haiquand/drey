package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// canonicalContainmentPath and pathsOverlap keep package-local test seams while
// the authoritative implementation lives in internal/core so REST, YAML,
// bundle and GitOps sync enforce identical containment rules.
func canonicalContainmentPath(path string) string {
	return core.CanonicalContainmentPath(path)
}

func pathsOverlap(a, b string) bool {
	return core.PathsOverlap(a, b)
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
	return core.ValidateSourceContainment(sources, protected)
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

// validateSourcePathsAgainstDreyState additionally protects every configured
// local repository path, so a source cannot be saved pointing at a repository
// before any backup references it.
func (s *Server) validateSourcePathsAgainstDreyState(ctx context.Context, paths []string) error {
	protected := protectedDreyPaths(nil, s.dataDir, s.repoDir)
	if s.store != nil {
		repositories, err := s.store.ListRepositories(ctx)
		if err != nil {
			return fmt.Errorf("list repositories: %w", err)
		}
		for i := range repositories {
			if repositories[i].Type == store.RepoTypeLocal && strings.TrimSpace(repositories[i].Location) != "" {
				protected = append(protected, repositories[i].Location)
			}
		}
	}
	return validateSourceContainment(paths, protected)
}
