package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// repositoryResponse is the only representation of a repository that leaves the
// process. Password is always masked and the sealed ciphertext is never exposed.
// rest_auth_enabled is derived from a non-empty REST username plus a sealed
// REST password on a rest repository; the REST password itself is never emitted.
type repositoryResponse struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Type            string     `json:"type"`
	Location        string     `json:"location"`
	ManagedBy       string     `json:"managed_by"`
	Origin          string     `json:"origin"`
	Password        string     `json:"password"`
	RestAuthEnabled bool       `json:"rest_auth_enabled,omitempty"`
	RestUsername    string     `json:"rest_username,omitempty"`
	UsedBytes       int64      `json:"used_bytes,omitempty"`
	SnapshotCount   int        `json:"snapshot_count,omitempty"`
	LastStatus      string     `json:"last_status,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type repositoryListResponse struct {
	Repositories []repositoryResponse `json:"repositories"`
}

func toRepositoryResponse(repository *store.Repository) repositoryResponse {
	restEnabled := restAuthEnabled(repository)
	restUsername := ""
	if repository.Type == store.RepoTypeREST {
		restUsername = repository.RestUsername
	}
	return repositoryResponse{
		ID:              repository.ID,
		Name:            repository.Name,
		Type:            string(repository.Type),
		Location:        repository.Location,
		ManagedBy:       repository.ManagedBy,
		Origin:          string(repository.Origin),
		Password:        maskedPassword,
		RestAuthEnabled: restEnabled,
		RestUsername:    restUsername,
		UsedBytes:       repository.UsedBytes,
		SnapshotCount:   repository.SnapshotCount,
		LastStatus:      repository.LastStatus,
		LastError:       repository.LastError,
		LastCheckedAt:   repository.LastCheckedAt,
		CreatedAt:       repository.CreatedAt,
		UpdatedAt:       repository.UpdatedAt,
	}
}

type createRepositoryRequest struct {
	Name                  string  `json:"name"`
	Type                  string  `json:"type"`
	Location              string  `json:"location"`
	ManagedBy             string  `json:"managed_by,omitempty"`
	Origin                string  `json:"origin"`
	Password              string  `json:"password"`
	CopyChunkerParamsFrom *string `json:"copy_chunker_params_from,omitempty" doc:"Existing source repository name to reuse chunker parameters from during restic init"`
	RestAuthEnabled       *bool   `json:"rest_auth_enabled,omitempty"`
	RestUsername          *string `json:"rest_username,omitempty"`
	RestPassword          *string `json:"rest_password,omitempty"`
}

type updateRepositoryRequest struct {
	Name            *string `json:"name,omitempty"`
	Location        *string `json:"location,omitempty"`
	ManagedBy       *string `json:"managed_by,omitempty"`
	Password        *string `json:"password,omitempty"`
	RestAuthEnabled *bool   `json:"rest_auth_enabled,omitempty"`
	RestUsername    *string `json:"rest_username,omitempty"`
	RestPassword    *string `json:"rest_password,omitempty"`
}

func requiredText(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New(field + " must not be empty")
	}
	return trimmed, nil
}

func trimmedPointer(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	return &trimmed
}

// updateRepositoryRecord persists repository metadata and, when a new password
// is supplied, rotates the restic key first with `restic key passwd`. A restic
// failure leaves the stored password untouched; a DB failure attempts a
// best-effort key rollback so disk and DB do not silently diverge.
func (s *Server) updateRepositoryRecord(ctx context.Context, current *store.Repository, params store.UpdateRepositoryParams, newPassword []byte) (*store.Repository, error) {
	if len(newPassword) == 0 {
		updated, err := s.store.UpdateRepository(ctx, current.ID, params)
		if err != nil {
			return nil, apiError(err)
		}
		return updated, nil
	}
	oldPassword, err := s.store.DecryptRepositoryPassword(current)
	if err != nil {
		return nil, apiError(err)
	}
	target, restSecret, err := BuildResticRepository(s.store, current, oldPassword)
	if err != nil {
		return nil, apiError(err)
	}
	if _, err := s.restic.KeyPasswd(ctx, target, core.KeyPasswdOptions{NewPassword: string(newPassword)}); err != nil {
		return nil, apiResticError(err, oldPassword, newPassword, restSecret)
	}
	updated, err := s.store.UpdateRepository(ctx, current.ID, params)
	if err != nil {
		// Best-effort rollback: restore the old key at the original location.
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		rollbackTarget := target
		rollbackTarget.Password = string(newPassword)
		if _, rollbackErr := s.restic.KeyPasswd(rollbackCtx, rollbackTarget, core.KeyPasswdOptions{NewPassword: string(oldPassword)}); rollbackErr != nil {
			s.logger.Error("repository password rollback failed after store update failure",
				"repo_id", current.ID, "error", sanitizeSecret(rollbackErr.Error(), oldPassword, newPassword, restSecret))
		}
		cancel()
		return nil, apiError(err)
	}
	return updated, nil
}
