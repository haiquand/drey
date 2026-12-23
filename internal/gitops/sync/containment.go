package sync

import (
	"context"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

// sourceProtectedPaths lists DREY_DATA_DIR and every configured local repository
// location. Bundle-declared repositories are added by callers that have a parsed
// bundle so preflight catches them before any mutation.
func (e *Engine) sourceProtectedPaths(ctx context.Context) ([]string, error) {
	protected := make([]string, 0, 2)
	if e != nil && strings.TrimSpace(e.dataDir) != "" {
		protected = append(protected, e.dataDir)
	}
	if e != nil && e.store != nil {
		repositories, err := e.store.ListRepositories(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot list repositories: %v", ErrValidation, err)
		}
		for i := range repositories {
			if repositories[i].Type == store.RepoTypeLocal && strings.TrimSpace(repositories[i].Location) != "" {
				protected = append(protected, repositories[i].Location)
			}
		}
	}
	return protected, nil
}

func bundleLocalRepositoryLocations(bundle *declarative.Bundle) []string {
	if bundle == nil {
		return nil
	}
	locations := make([]string, 0, len(bundle.Repositories))
	for i := range bundle.Repositories {
		spec := bundle.Repositories[i]
		if store.RepoType(strings.TrimSpace(spec.Type)) == store.RepoTypeLocal && strings.TrimSpace(spec.Location) != "" {
			locations = append(locations, spec.Location)
		}
	}
	return locations
}

// validateSourceContainment guards GitOps-declared sources against including
// DREY_DATA_DIR or any configured local repository path.
func (e *Engine) validateSourceContainment(ctx context.Context, paths []string) error {
	protected, err := e.sourceProtectedPaths(ctx)
	if err != nil {
		return err
	}
	if err := core.ValidateSourceContainment(paths, protected); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return nil
}

// validateBundleSourceContainment also protects local repository locations
// declared in the same bundle, even before those repositories are persisted.
func (e *Engine) validateBundleSourceContainment(ctx context.Context, bundle *declarative.Bundle, paths []string) error {
	protected, err := e.sourceProtectedPaths(ctx)
	if err != nil {
		return err
	}
	protected = append(protected, bundleLocalRepositoryLocations(bundle)...)
	if err := core.ValidateSourceContainment(paths, protected); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return nil
}

func (e *Engine) backupProtectedPaths(ctx context.Context, bundle *declarative.Bundle, spec declarative.BackupSpec, remote bool) []string {
	if remote {
		return nil
	}
	protected := make([]string, 0, 2)
	if e != nil && strings.TrimSpace(e.dataDir) != "" {
		protected = append(protected, e.dataDir)
	}
	protected = append(protected, bundleLocalRepositoryLocations(bundle)...)
	var (
		repoType store.RepoType
		location string
		found    bool
	)
	if bundle != nil {
		for i := range bundle.Repositories {
			if bundle.Repositories[i].Name == spec.RepoName {
				repoType = store.RepoType(bundle.Repositories[i].Type)
				location = bundle.Repositories[i].Location
				found = true
				break
			}
		}
	}
	if !found && e != nil && e.store != nil {
		if repo, err := e.store.GetRepositoryByName(ctx, spec.RepoName); err == nil {
			repoType = repo.Type
			location = repo.Location
			found = true
		}
	}
	if found && repoType == store.RepoTypeLocal && strings.TrimSpace(location) != "" {
		protected = append(protected, location)
	}
	return protected
}

func (e *Engine) validateBackupContainment(ctx context.Context, bundle *declarative.Bundle, spec declarative.BackupSpec, paths []string, remote bool) error {
	protected := e.backupProtectedPaths(ctx, bundle, spec, remote)
	if err := core.ValidateSourceContainment(paths, protected); err != nil {
		return fmt.Errorf("%w: backup %q: %v", ErrValidation, spec.Name, err)
	}
	return nil
}

func (e *Engine) validateAppliedBackupContainment(repository *store.Repository, paths []string, remote bool) error {
	if remote {
		return nil
	}
	protected := make([]string, 0, 2)
	if e != nil && strings.TrimSpace(e.dataDir) != "" {
		protected = append(protected, e.dataDir)
	}
	if repository != nil && repository.Type == store.RepoTypeLocal && strings.TrimSpace(repository.Location) != "" {
		protected = append(protected, repository.Location)
	}
	if err := core.ValidateSourceContainment(paths, protected); err != nil {
		return fmt.Errorf("%w: %v", ErrValidation, err)
	}
	return nil
}
