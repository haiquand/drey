package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

const defaultCheckSubset = "10%"

var checkSubsetRE = regexp.MustCompile(`^(100|[1-9]?[0-9])%$`)

type checkRepositoryRequest struct {
	Subset string `json:"subset,omitempty" doc:"Restricted read-data subset percentage (1-100%, default 10%)"`
}

type checkRepositoryInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	Body   *checkRepositoryRequest
}

type checkRepositoryOutput struct{ Body runResponse }

func (s *Server) registerCheckOperation(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "checkRepository",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/{repoID}/check",
		Summary:       "Quick-check repository integrity (restic check --read-data-subset=10%)",
		Tags:          []string{"repositories", "maintenance"},
		MaxBodyBytes:  MaxRequestBodyBytes,
		DefaultStatus: http.StatusOK,
	}, s.checkRepository)
}

func validateCheckSubset(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultCheckSubset, nil
	}
	if !checkSubsetRE.MatchString(trimmed) {
		return "", fmt.Errorf("subset must be a percentage between 1%% and 100%%")
	}
	value, err := strconv.Atoi(strings.TrimSuffix(trimmed, "%"))
	if err != nil || value < 1 || value > 100 {
		return "", fmt.Errorf("subset must be a percentage between 1%% and 100%%")
	}
	return trimmed, nil
}

func (s *Server) checkRepository(ctx context.Context, in *checkRepositoryInput) (*checkRepositoryOutput, error) {
	subset := defaultCheckSubset
	if in.Body != nil && strings.TrimSpace(in.Body.Subset) != "" {
		validated, err := validateCheckSubset(in.Body.Subset)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		subset = validated
	}
	repository, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		return nil, apiError(err)
	}
	target, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		return nil, apiError(err)
	}
	run, err := s.store.CreateRun(ctx, store.CreateRunParams{
		RepoID:    repository.ID,
		Operation: string(core.OperationCheck),
	})
	if err != nil {
		return nil, apiError(err)
	}

	s.logger.Info("check started", "run_id", run.ID, "repo_id", repository.ID, "repo_name", repository.Name, "subset", subset)
	result, runErr := s.executeCheck(ctx, run.ID, target, subset, password, restSecret)
	logContent := ""
	if result != nil {
		logContent = result.Output
	}
	if logContent == "" && runErr != nil {
		logContent = sanitizeSecret(runErr.Error(), password, restSecret)
	}
	if logContent == "" {
		logContent = "restic check completed"
	}
	s.persistRunLog(run.ID, "", logContent, password, restSecret)
	params := checkFinishParams(ctx, result, runErr, password, restSecret)
	// Invalidate snapshots before persisting the terminal status so observers
	// that see the completed run cannot read a stale cached snapshot list.
	s.invalidateSnapshots(repository.ID)
	finished, err := s.finishRun(context.Background(), run.ID, params)
	if err != nil {
		return nil, apiError(err)
	}

	if !statusUpdateSuppressed(ctx, runErr) && params.Status != store.RunStatusCanceled {
		now := time.Now().UTC()
		if params.Status == store.RunStatusCompleted || params.Status == store.RunStatusCompletedWithWarnings {
			status := store.RepoHealthHealthy
			empty := ""
			s.updateRepositoryStatusBestEffort(ctx, repository.ID, store.UpdateRepositoryStatusParams{
				LastStatus:    &status,
				LastError:     &empty,
				LastCheckedAt: &now,
			})
		} else {
			status := store.RepoHealthUnreachable
			message := params.ErrorMsg
			if strings.TrimSpace(message) == "" {
				message = "repository check failed"
			}
			message = sanitizeRepositoryError(message, password, restSecret)
			s.updateRepositoryStatusBestEffort(ctx, repository.ID, store.UpdateRepositoryStatusParams{
				LastStatus:    &status,
				LastError:     &message,
				LastCheckedAt: &now,
			})
		}
	}
	s.logger.Log(context.Background(), runOutcomeLevel(finished.Status), "check finished",
		"run_id", run.ID,
		"repo_id", repository.ID,
		"repo_name", repository.Name,
		"subset", subset,
		"status", string(finished.Status),
	)
	s.recordAdminAudit(ctx, "repo.check", "repository", repository.ID, repository.Name, map[string]any{
		"subset": subset,
		"status": string(finished.Status),
	})
	return &checkRepositoryOutput{Body: toRunResponse(finished, false)}, nil
}

func (s *Server) executeCheck(ctx context.Context, runID string, target core.Repository, subset string, secrets ...[]byte) (result *core.CheckResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail := sanitizeRepositoryError(fmt.Sprint(recovered), secrets...)
			err = fmt.Errorf("check runner panicked: %s", detail)
			if s.logger != nil {
				s.logger.Error("check runner panicked", "run_id", runID, "panic", detail)
			}
			result = &core.CheckResult{CommandResult: core.CommandResult{
				RunID:     runID,
				Operation: core.OperationCheck,
				Status:    core.StatusFailed,
				ExitCode:  -1,
			}}
		}
	}()
	return s.restic.Check(ctx, target, core.CheckOptions{
		RunID:          runID,
		ReadDataSubset: subset,
	})
}

func checkFinishParams(ctx context.Context, result *core.CheckResult, runErr error, secrets ...[]byte) store.FinishRunParams {
	if ctx.Err() != nil {
		return store.FinishRunParams{Status: store.RunStatusCanceled, ErrorMsg: "run canceled"}
	}
	params := store.FinishRunParams{Status: store.RunStatusFailed}
	if result != nil {
		params.Status = storeStatus(result.Status)
		if result.ExitCode >= 0 {
			exitCode := result.ExitCode
			params.ExitCode = &exitCode
		}
	}
	if runErr != nil {
		params.ErrorMsg = sanitizeRepositoryError(runErr.Error(), secrets...)
	}
	return params
}
