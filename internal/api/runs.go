package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

type runResponse struct {
	ID         string          `json:"id"`
	PlanID     *string         `json:"plan_id,omitempty"`
	RepoID     string          `json:"repo_id"`
	Operation  string          `json:"operation"`
	Status     string          `json:"status"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Summary    json.RawMessage `json:"summary"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Cancelable bool            `json:"cancelable"`
}

type runListResponse struct {
	Runs []runResponse `json:"runs"`
}

func toRunResponse(run *store.Run, cancelable bool) runResponse {
	summary := run.Summary
	if len(summary) == 0 {
		summary = json.RawMessage("{}")
	}
	return runResponse{
		ID:         run.ID,
		PlanID:     run.PlanID,
		RepoID:     run.RepoID,
		Operation:  run.Operation,
		Status:     string(run.Status),
		ExitCode:   run.ExitCode,
		SnapshotID: run.SnapshotID,
		Summary:    summary,
		Error:      run.ErrorMsg,
		StartedAt:  run.StartedAt,
		FinishedAt: run.FinishedAt,
		Cancelable: cancelable,
	}
}

// handleStartBackup starts an asynchronous backup for a plan.
//
// The run row is created in "running" state before restic starts, so a crash
// leaves a run that startup recovery (MarkInterruptedRuns) can close. The
// goroutine runs the backup under a cancelable context and the per-repository
// lock owned by core.Runner, then persists the terminal status.
func (s *Server) handleStartBackup(w http.ResponseWriter, r *http.Request) {
	plan, err := s.store.GetPlan(r.Context(), chi.URLParam(r, "planID"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if len(plan.Sources) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "plan has no sources to back up")
		return
	}
	// Plans can pre-date the validation rules or be inserted directly through the
	// store, so the stored paths are re-checked before restic runs them.
	sources, err := validatePlanSources(plan.Sources)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "stored plan has invalid sources: "+err.Error())
		return
	}
	excludes, err := validatePlanExcludes(plan.Excludes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "stored plan has invalid excludes: "+err.Error())
		return
	}
	repository, err := s.store.GetRepository(r.Context(), plan.RepoID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		writeError(w, http.StatusServiceUnavailable, "shutting_down", "server is shutting down")
		return
	}

	run, err := s.store.CreateRun(r.Context(), store.CreateRunParams{
		PlanID:    &plan.ID,
		RepoID:    plan.RepoID,
		Operation: string(core.OperationBackup),
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	runCtx, cancel := context.WithCancel(s.baseCtx)
	if !s.registerRun(run.ID, cancel) {
		cancel()
		_, _ = s.finishRun(context.Background(), run.ID, store.FinishRunParams{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "server is shutting down",
		})
		writeError(w, http.StatusServiceUnavailable, "shutting_down", "server is shutting down")
		return
	}

	// Run with the validated (cleaned) paths rather than the raw stored values.
	validatedPlan := *plan
	validatedPlan.Sources = sources
	validatedPlan.Excludes = excludes
	go s.runBackup(runCtx, cancel, run.ID, repository, password, &validatedPlan)

	writeJSON(w, http.StatusAccepted, toRunResponse(run, true))
}

// runBackup executes the restic backup and persists its outcome.
func (s *Server) runBackup(ctx context.Context, cancel context.CancelFunc, runID string, repository *store.Repository, password []byte, plan *store.Plan) {
	defer s.wg.Done()
	defer cancel()
	defer s.unregisterRun(runID)

	result, runErr := s.executeBackup(ctx, runID, repository, password, plan)
	params := finishParams(ctx, result, runErr, password)
	if _, err := s.finishRun(context.Background(), runID, params); err != nil {
		// The error carries no secret (store messages name columns only).
		s.logger.Error("persist run result", "run_id", runID, "error", err)
	}
}

func (s *Server) executeBackup(ctx context.Context, runID string, repository *store.Repository, password []byte, plan *store.Plan) (result *core.BackupResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// A panic may embed the repository password (restic errors do), so
			// sanitize it before it reaches the log or the persisted run error.
			detail := sanitizeSecret(fmt.Sprint(recovered), password)
			err = fmt.Errorf("backup runner panicked: %s", detail)
			s.logger.Error("backup runner panicked", "run_id", runID, "panic", detail)
		}
	}()
	return s.restic.Backup(ctx, core.Repository{
		Location: repository.Location,
		Password: string(password),
	}, core.BackupOptions{
		RunID:    runID,
		Paths:    plan.Sources,
		Tags:     plan.Tags,
		Excludes: plan.Excludes,
	})
}

// finishRun persists the terminal state of a run with its own timeout, decoupled
// from the (possibly canceled) run context.
func (s *Server) finishRun(ctx context.Context, runID string, params store.FinishRunParams) (*store.Run, error) {
	writeCtx, cancel := context.WithTimeout(ctx, runPersistTimeout)
	defer cancel()
	return s.store.FinishRun(writeCtx, runID, params)
}

// finishParams translates a runner outcome into a stored terminal state.
// Cancellation of the run context always wins: restic reports it as a failure,
// but from the control plane's point of view the run was canceled.
func finishParams(ctx context.Context, result *core.BackupResult, runErr error, secrets ...[]byte) store.FinishRunParams {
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
		params.SnapshotID = result.SnapshotID
		params.Summary = backupSummary(result, secrets...)
	}
	if runErr != nil {
		params.ErrorMsg = sanitizeSecret(runErr.Error(), secrets...)
	}
	return params
}

func storeStatus(status core.Status) store.RunStatus {
	switch status {
	case core.StatusCompleted:
		return store.RunStatusCompleted
	case core.StatusCompletedWithWarnings:
		return store.RunStatusCompletedWithWarnings
	default:
		return store.RunStatusFailed
	}
}

func coreStatus(status store.RunStatus) core.Status {
	switch status {
	case store.RunStatusCompleted:
		return core.StatusCompleted
	case store.RunStatusCompletedWithWarnings:
		return core.StatusCompletedWithWarnings
	default:
		return core.StatusFailed
	}
}

// backupSummary builds the summary document persisted with the run. Values come
// from core, which has already replaced the repository password with "***".
func backupSummary(result *core.BackupResult, secrets ...[]byte) json.RawMessage {
	doc := map[string]any{}
	if result.Summary != nil {
		doc["restic"] = result.Summary
	}
	if result.SnapshotID != "" {
		doc["snapshot_id"] = result.SnapshotID
	}
	if len(result.Warnings) > 0 {
		doc["warnings"] = result.Warnings
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(sanitizeSecret(string(encoded), secrets...))
}

// registerRun records a background run and adds it to the wait group in one
// critical section. Close sets closed and copies the cancel functions under the
// same mutex before calling wg.Wait, so a run can never be added after Wait has
// started (which would race and could leave the shutdown waiting for nothing).
func (s *Server) registerRun(runID string, cancel context.CancelFunc) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.cancels[runID] = cancel
	s.wg.Add(1)
	return true
}

func (s *Server) unregisterRun(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cancels, runID)
}

func (s *Server) isCancelable(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.cancels[runID]
	return ok
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "runID")
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRunResponse(run, s.isCancelable(runID)))
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var (
		runs []store.Run
		err  error
	)
	planID := strings.TrimSpace(r.URL.Query().Get("plan_id"))
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	switch {
	case planID != "":
		runs, err = s.store.ListRunsByPlan(ctx, planID)
	case repoID != "":
		runs, err = s.store.ListRunsByRepo(ctx, repoID)
	default:
		limit, limitErr := parseIntQuery(r, "limit", defaultRunListLimit, 1, maxRunListLimit)
		if limitErr != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", limitErr.Error())
			return
		}
		runs, err = s.store.ListRuns(ctx, limit)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	out := make([]runResponse, 0, len(runs))
	for i := range runs {
		if status != "" && string(runs[i].Status) != status {
			continue
		}
		out = append(out, toRunResponse(&runs[i], s.isCancelable(runs[i].ID)))
	}
	writeJSON(w, http.StatusOK, runListResponse{Runs: out})
}

// handleCancelRun cancels a run started by this server. Runs recovered from a
// previous process (or already finished) cannot be canceled and report 409.
func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "runID")
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if run.Status != store.RunStatusRunning {
		writeError(w, http.StatusConflict, "conflict", "run is not running")
		return
	}
	s.mu.Lock()
	cancel, ok := s.cancels[runID]
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusConflict, "conflict", "run is not managed by this server")
		return
	}
	cancel()
	s.logger.Info("run cancel requested", "run_id", runID)
	writeJSON(w, http.StatusAccepted, toRunResponse(run, false))
}
