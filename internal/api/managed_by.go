package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

const gitManagedPrefix = "git:"

func isGitManaged(managedBy string) bool {
	return strings.HasPrefix(strings.TrimSpace(managedBy), gitManagedPrefix)
}

// validateUICreateManagedBy rejects client-supplied managed_by ownership on UI
// create endpoints. Only the empty default and the UI owner are accepted;
// Git-owned entities are created exclusively by internal GitOps sync apply.
func validateUICreateManagedBy(raw string) (string, error) {
	managedBy := strings.TrimSpace(raw)
	if managedBy == "" || managedBy == store.DefaultManagedBy {
		return managedBy, nil
	}
	return "", huma.Error400BadRequest(fmt.Sprintf(
		"managed_by %q is not allowed; UI-created resources must be %q or omitted",
		managedBy, store.DefaultManagedBy,
	))
}

// validateUIUpdateManagedBy prevents UI updates from claiming Git ownership
// while preserving existing non-Git legacy managed_by values.
func validateUIUpdateManagedBy(raw string) (string, error) {
	managedBy := strings.TrimSpace(raw)
	if isGitManaged(managedBy) {
		return "", huma.Error400BadRequest(fmt.Sprintf(
			"managed_by %q is not allowed; UI resources cannot claim Git ownership", managedBy,
		))
	}
	return managedBy, nil
}

func gitSyncOwner(managedBy string) string {
	trimmed := strings.TrimSpace(managedBy)
	if !strings.HasPrefix(trimmed, gitManagedPrefix) {
		return trimmed
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, gitManagedPrefix))
}

// gitManagedConflict reports the 409 read-only lock for a git:<sync> entity.
// The message names the owning Sync and guides the caller to Detach or edit in
// Git.
func gitManagedConflict(kind, name, managedBy string) error {
	owner := gitSyncOwner(managedBy)
	if owner == "" {
		owner = "unknown"
	}
	return huma.Error409Conflict(fmt.Sprintf(
		"%s %q is read-only because it is managed by Git sync %q (managed_by=%q); detach it to UI management or edit it in Git",
		kind, name, owner, strings.TrimSpace(managedBy),
	))
}

func rejectGitManaged(kind, name, managedBy string) error {
	if isGitManaged(managedBy) {
		return gitManagedConflict(kind, name, managedBy)
	}
	return nil
}

func (s *Server) registerDetachOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "detachRepository",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/repos/{repoID}/detach",
		Summary:     "Detach a repository from GitOps management (managed_by=ui)",
		Tags:        []string{"repositories"},
	}, s.detachRepository)
	huma.Register(api, huma.Operation{
		OperationID: "detachSource",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/sources/{id}/detach",
		Summary:     "Detach a source from GitOps management (managed_by=ui)",
		Tags:        []string{"sources"},
	}, s.detachSource)
	huma.Register(api, huma.Operation{
		OperationID: "detachBackup",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/backups/{backupID}/detach",
		Summary:     "Detach a backup from GitOps management (managed_by=ui)",
		Tags:        []string{"backups"},
	}, s.detachBackup)
	huma.Register(api, huma.Operation{
		OperationID: "detachHook",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/hooks/{id}/detach",
		Summary:     "Detach a hook from GitOps management (managed_by=ui)",
		Tags:        []string{"hooks"},
	}, s.detachHook)
	huma.Register(api, huma.Operation{
		OperationID: "detachJob",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/jobs/{id}/detach",
		Summary:     "Detach a job from GitOps management (managed_by=ui)",
		Tags:        []string{"jobs"},
	}, s.detachJob)
}

func (s *Server) detachRepository(ctx context.Context, in *repositoryIDInput) (*repositoryOutput, error) {
	current, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	ui := store.DefaultManagedBy
	updated, err := s.store.UpdateRepository(ctx, in.RepoID, store.UpdateRepositoryParams{ManagedBy: &ui})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordEntityDetach(ctx, "repository", updated.ID, updated.Name, current.ManagedBy, updated.ManagedBy)
	return &repositoryOutput{Body: toRepositoryResponse(updated)}, nil
}

func (s *Server) detachSource(ctx context.Context, in *sourceIDInput) (*sourceOutput, error) {
	current, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	ui := store.DefaultManagedBy
	updated, err := s.store.UpdateSource(ctx, in.ID, store.UpdateSourceParams{ManagedBy: &ui})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordEntityDetach(ctx, "source", updated.ID, updated.Name, current.ManagedBy, updated.ManagedBy)
	return &sourceOutput{Body: toSourceResponse(updated)}, nil
}

func (s *Server) detachBackup(ctx context.Context, in *backupIDInput) (*backupOutput, error) {
	current, err := s.store.GetBackup(ctx, in.BackupID)
	if err != nil {
		return nil, apiError(err)
	}
	ui := store.DefaultManagedBy
	updated, err := s.store.UpdateBackup(ctx, in.BackupID, store.UpdateBackupParams{ManagedBy: &ui})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordEntityDetach(ctx, "backup", updated.ID, updated.Name, current.ManagedBy, updated.ManagedBy)
	return &backupOutput{Body: toBackupResponse(updated)}, nil
}

func (s *Server) detachHook(ctx context.Context, in *hookIDInput) (*hookOutput, error) {
	current, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	ui := store.DefaultManagedBy
	updated, err := s.store.UpdateHook(ctx, in.ID, store.UpdateHookParams{ManagedBy: &ui})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordEntityDetach(ctx, "hook", updated.ID, updated.Name, current.ManagedBy, updated.ManagedBy)
	return &hookOutput{Body: toHookResponse(updated)}, nil
}

func (s *Server) detachJob(ctx context.Context, in *jobIDInput) (*jobOutput, error) {
	current, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	ui := store.DefaultManagedBy
	updated, err := s.store.UpdateJob(ctx, in.ID, store.UpdateJobParams{ManagedBy: &ui})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordEntityDetach(ctx, "job", updated.ID, updated.Name, current.ManagedBy, updated.ManagedBy)
	return &jobOutput{Body: toJobResponse(updated)}, nil
}

func (s *Server) recordEntityDetach(ctx context.Context, entityType, id, name, previous, current string) {
	s.recordAdminAudit(ctx, "entity.detach", entityType, id, name, map[string]any{
		"entity_type":         entityType,
		"previous_managed_by": previous,
		"managed_by":          current,
	})
}
