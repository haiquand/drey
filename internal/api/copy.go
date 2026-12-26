package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

var snapshotIDRE = regexp.MustCompile(`^[0-9a-fA-F]{8,64}$`)

type copyRepositoryRequest struct {
	FromRepo    string   `json:"from_repo" doc:"Source repository name or id"`
	SnapshotIDs []string `json:"snapshot_ids,omitempty" doc:"Optional snapshot IDs to copy (hex, 8-64 characters)"`
	Hosts       []string `json:"hosts,omitempty" doc:"Optional host filter"`
	Tags        []string `json:"tags,omitempty" doc:"Optional tag filter"`
	Paths       []string `json:"paths,omitempty" doc:"Optional path filter"`
}

type copyRepositoryInput struct {
	RepoID string `path:"repoID" doc:"Target repository id"`
	Body   copyRepositoryRequest
}

type copyRepositoryResponse struct {
	ID              string          `json:"id"`
	RepoID          string          `json:"repo_id"`
	Operation       string          `json:"operation"`
	Status          string          `json:"status"`
	ExitCode        *int            `json:"exit_code,omitempty"`
	Summary         json.RawMessage `json:"summary"`
	Error           string          `json:"error,omitempty"`
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
	Cancelable      bool            `json:"cancelable"`
	CopiedSnapshots int             `json:"copied_snapshots"`
	SnapshotIDs     []string        `json:"snapshot_ids,omitempty"`
}

type copyRepositoryOutput struct{ Body copyRepositoryResponse }

func (s *Server) registerCopyOperation(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "copyRepository",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/{repoID}/copy",
		Summary:       "Copy snapshots from another repository into this repository (restic copy)",
		Tags:          []string{"repositories", "maintenance"},
		MaxBodyBytes:  MaxRequestBodyBytes,
		DefaultStatus: http.StatusOK,
	}, s.copyRepository)
}

func (s *Server) resolveRepositoryByIDOrName(ctx context.Context, ref string) (*store.Repository, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, huma.Error400BadRequest("from_repo must not be empty")
	}
	repo, err := s.store.GetRepository(ctx, trimmed)
	if err == nil {
		return repo, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(err)
	}
	repo, err = s.store.GetRepositoryByName(ctx, trimmed)
	if err != nil {
		return nil, apiError(err)
	}
	return repo, nil
}

func validateCopyFilters(req copyRepositoryRequest) (snapshotIDs, hosts, tags, paths []string, err error) {
	for _, raw := range req.SnapshotIDs {
		trimmed := strings.TrimSpace(raw)
		if !snapshotIDRE.MatchString(trimmed) {
			return nil, nil, nil, nil, huma.Error400BadRequest("snapshot_ids entries must be 8-64 hex characters")
		}
		snapshotIDs = append(snapshotIDs, trimmed)
	}
	validateList := func(name string, values []string) ([]string, error) {
		var out []string
		for _, raw := range values {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return nil, huma.Error400BadRequest(name + " must not contain empty entries")
			}
			if strings.ContainsAny(trimmed, "\r\n\x00") {
				return nil, huma.Error400BadRequest(name + " must not contain control characters")
			}
			out = append(out, trimmed)
		}
		return out, nil
	}
	if hosts, err = validateList("hosts", req.Hosts); err != nil {
		return nil, nil, nil, nil, err
	}
	if tags, err = validateList("tags", req.Tags); err != nil {
		return nil, nil, nil, nil, err
	}
	if paths, err = validateList("paths", req.Paths); err != nil {
		return nil, nil, nil, nil, err
	}
	return snapshotIDs, hosts, tags, paths, nil
}

func (s *Server) resolveInitOptions(ctx context.Context, targetRepoName, copyFromRef string) (core.InitOptions, [][]byte, error) {
	trimmed := strings.TrimSpace(copyFromRef)
	if trimmed == "" {
		return core.InitOptions{}, nil, nil
	}
	if trimmed == strings.TrimSpace(targetRepoName) {
		return core.InitOptions{}, nil, huma.Error400BadRequest("copy_chunker_params_from cannot reference the repository being created")
	}
	srcRepo, err := s.store.GetRepositoryByName(ctx, trimmed)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return core.InitOptions{}, nil, huma.Error404NotFound("copy_chunker_params_from repository not found")
		}
		return core.InitOptions{}, nil, apiError(err)
	}
	srcPassword, err := s.store.DecryptRepositoryPassword(srcRepo)
	if err != nil {
		return core.InitOptions{}, nil, apiError(err)
	}
	srcTarget, srcRestSecret, err := BuildResticRepository(s.store, srcRepo, srcPassword)
	if err != nil {
		return core.InitOptions{}, nil, apiError(err)
	}
	return core.InitOptions{CopyChunkerParamsFrom: &srcTarget}, [][]byte{srcPassword, srcRestSecret}, nil
}

func (s *Server) copyRepository(ctx context.Context, in *copyRepositoryInput) (*copyRepositoryOutput, error) {
	if strings.TrimSpace(in.Body.FromRepo) == "" {
		return nil, huma.Error400BadRequest("from_repo must not be empty")
	}
	snapshotIDs, hosts, tags, paths, err := validateCopyFilters(in.Body)
	if err != nil {
		return nil, err
	}

	destRepo, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	srcRepo, err := s.resolveRepositoryByIDOrName(ctx, in.Body.FromRepo)
	if err != nil {
		return nil, err
	}
	if srcRepo.ID == destRepo.ID {
		return nil, huma.Error400BadRequest("from_repo must differ from target repository")
	}

	destPassword, err := s.store.DecryptRepositoryPassword(destRepo)
	if err != nil {
		return nil, apiError(err)
	}
	destTarget, destRestSecret, err := BuildResticRepository(s.store, destRepo, destPassword)
	if err != nil {
		return nil, apiError(err)
	}
	srcPassword, err := s.store.DecryptRepositoryPassword(srcRepo)
	if err != nil {
		return nil, apiError(err)
	}
	srcTarget, srcRestSecret, err := BuildResticRepository(s.store, srcRepo, srcPassword)
	if err != nil {
		return nil, apiError(err)
	}
	secrets := [][]byte{destPassword, destRestSecret, srcPassword, srcRestSecret}

	run, err := s.store.CreateRun(ctx, store.CreateRunParams{
		RepoID:    destRepo.ID,
		Operation: string(core.OperationCopy),
	})
	if err != nil {
		return nil, apiError(err)
	}

	s.logger.Info("copy started",
		"run_id", run.ID,
		"repo_id", destRepo.ID,
		"repo_name", destRepo.Name,
		"from_repo_id", srcRepo.ID,
		"from_repo_name", srcRepo.Name,
	)

	result, runErr := s.executeCopy(ctx, core.CopyOptions{
		RunID:       run.ID,
		From:        srcTarget,
		To:          destTarget,
		SnapshotIDs: snapshotIDs,
		Hosts:       hosts,
		Tags:        tags,
		Paths:       paths,
	}, secrets...)

	logContent := ""
	if result != nil {
		logContent = result.Output
	}
	if logContent == "" && runErr != nil {
		logContent = sanitizeSecret(runErr.Error(), secrets...)
	}
	if logContent == "" {
		logContent = "restic copy completed"
	}
	s.persistRunLog(run.ID, "", logContent, secrets...)

	params, copiedCount, copiedIDs := copyFinishParams(ctx, srcRepo, result, runErr, secrets...)
	if params.Status == store.RunStatusCompleted || params.Status == store.RunStatusCompletedWithWarnings {
		s.invalidateSnapshots(destRepo.ID)
	}
	finished, err := s.finishRun(context.Background(), run.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(finished.Status), "copy finished",
		"run_id", run.ID,
		"repo_id", destRepo.ID,
		"repo_name", destRepo.Name,
		"from_repo_id", srcRepo.ID,
		"from_repo_name", srcRepo.Name,
		"copied_snapshots", copiedCount,
		"status", string(finished.Status),
	)
	s.recordAdminAudit(ctx, "repo.copy", "repository", destRepo.ID, destRepo.Name, map[string]any{
		"from_repo_id":     srcRepo.ID,
		"from_repo":        srcRepo.Name,
		"copied_snapshots": copiedCount,
		"status":           string(finished.Status),
	})
	runResp := toRunResponse(finished, false)
	return &copyRepositoryOutput{
		Body: copyRepositoryResponse{
			ID:              runResp.ID,
			RepoID:          runResp.RepoID,
			Operation:       runResp.Operation,
			Status:          runResp.Status,
			ExitCode:        runResp.ExitCode,
			Summary:         runResp.Summary,
			Error:           runResp.Error,
			StartedAt:       runResp.StartedAt,
			FinishedAt:      runResp.FinishedAt,
			Cancelable:      runResp.Cancelable,
			CopiedSnapshots: copiedCount,
			SnapshotIDs:     copiedIDs,
		},
	}, nil
}

func (s *Server) executeCopy(ctx context.Context, opts core.CopyOptions, secrets ...[]byte) (result *core.CopyResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail := sanitizeRepositoryError(fmt.Sprint(recovered), secrets...)
			err = fmt.Errorf("copy runner panicked: %s", detail)
			if s.logger != nil {
				s.logger.Error("copy runner panicked", "run_id", opts.RunID, "panic", detail)
			}
			result = &core.CopyResult{CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationCopy,
				Status:    core.StatusFailed,
				ExitCode:  -1,
			}}
		}
	}()
	return s.restic.Copy(ctx, opts)
}

func copyFinishParams(ctx context.Context, srcRepo *store.Repository, result *core.CopyResult, runErr error, secrets ...[]byte) (store.FinishRunParams, int, []string) {
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	copiedCount := 0
	var copiedIDs []string
	summary := map[string]any{}
	if srcRepo != nil {
		summary["from_repo_id"] = srcRepo.ID
		summary["from_repo"] = srcRepo.Name
	}
	if result != nil {
		if result.ExitCode >= 0 {
			code := result.ExitCode
			params.ExitCode = &code
		}
		if result.Summary != nil {
			copiedCount = result.Summary.CopiedSnapshots
			if len(result.Summary.SnapshotIDs) > 0 {
				copiedIDs = append([]string(nil), result.Summary.SnapshotIDs...)
			}
		}
		if len(result.Warnings) > 0 {
			summary["warnings"] = result.Warnings
		}
	}
	summary["copied_snapshots"] = copiedCount
	if len(copiedIDs) > 0 {
		summary["snapshot_ids"] = copiedIDs
	}
	if encoded, err := json.Marshal(summary); err == nil {
		params.Summary = json.RawMessage(sanitizeSecret(string(encoded), secrets...))
	}
	if runErr != nil {
		if ctx != nil && ctx.Err() != nil {
			params.Status = store.RunStatusCanceled
			params.ErrorMsg = "run canceled"
		} else {
			params.Status = store.RunStatusFailed
			params.ErrorMsg = sanitizeRepositoryError(runErr.Error(), secrets...)
		}
		return params, copiedCount, copiedIDs
	}
	if result != nil && result.Status == core.StatusCompletedWithWarnings {
		params.Status = store.RunStatusCompletedWithWarnings
		return params, copiedCount, copiedIDs
	}
	if result != nil && result.Status == core.StatusCompleted {
		params.Status = store.RunStatusCompleted
		return params, copiedCount, copiedIDs
	}
	params.Status = store.RunStatusFailed
	if result == nil {
		params.ErrorMsg = "copy produced no result"
	}
	return params, copiedCount, copiedIDs
}
