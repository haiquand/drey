package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// parentJobRunResponse links a run back to the job run whose step triggered it,
// supporting the Backup detail "via Job <name> #<no>" label.
type parentJobRunResponse struct {
	JobID     *string `json:"job_id"`
	JobName   string  `json:"job_name"`
	JobRunID  string  `json:"job_run_id"`
	RunNumber int     `json:"run_number"`
}

type runResponse struct {
	ID           string                `json:"id"`
	BackupID     *string               `json:"backup_id,omitempty"`
	RepoID       string                `json:"repo_id"`
	AgentID      string                `json:"agent_id,omitempty"`
	Operation    string                `json:"operation"`
	Status       string                `json:"status"`
	ExitCode     *int                  `json:"exit_code,omitempty"`
	SnapshotID   string                `json:"snapshot_id,omitempty"`
	Summary      json.RawMessage       `json:"summary"`
	Error        string                `json:"error,omitempty"`
	StartedAt    time.Time             `json:"started_at"`
	FinishedAt   *time.Time            `json:"finished_at,omitempty"`
	Cancelable   bool                  `json:"cancelable"`
	ParentJobRun *parentJobRunResponse `json:"parent_job_run,omitempty"`
}

type runListResponse struct {
	Runs []runResponse `json:"runs"`
}

func toRunResponse(run *store.Run, cancelable bool) runResponse {
	return toRunResponseWithParent(run, cancelable, nil)
}

func toRunResponseWithParent(run *store.Run, cancelable bool, parent *store.ParentJobRun) runResponse {
	summary := run.Summary
	if len(summary) == 0 {
		summary = json.RawMessage("{}")
	}
	response := runResponse{
		ID:         run.ID,
		BackupID:   run.BackupID,
		RepoID:     run.RepoID,
		AgentID:    run.AgentID,
		Operation:  run.Operation,
		Status:     string(run.Status),
		ExitCode:   run.ExitCode,
		SnapshotID: run.SnapshotID,
		Summary:    summary,
		Error:      run.ErrorMsg,
		StartedAt:  run.StartedAt,
		FinishedAt: run.FinishedAt,
		Cancelable: cancelable && run.Status == store.RunStatusRunning,
	}
	response.ParentJobRun = toParentJobRunResponse(parent)
	return response
}

func toParentJobRunResponse(parent *store.ParentJobRun) *parentJobRunResponse {
	if parent == nil {
		return nil
	}
	return &parentJobRunResponse{
		JobID:     parent.JobID,
		JobName:   parent.JobName,
		JobRunID:  parent.JobRunID,
		RunNumber: parent.RunNumber,
	}
}

// runBackup executes the restic backup and persists its outcome.
func (s *Server) acquireBackupSlot(ctx context.Context) (func(), error) {
	if s.backupLimiter == nil {
		return func() {}, nil
	}
	return s.backupLimiter.Acquire(ctx)
}

func (s *Server) runBackup(ctx context.Context, cancel context.CancelFunc, runID string, repository *store.Repository, password, restSecret []byte, target core.Repository, backup *store.Backup) {
	defer s.wg.Done()
	defer cancel()
	defer s.unregisterRun(runID)
	releaseSlot, acquireErr := s.acquireBackupSlot(ctx)
	if acquireErr != nil {
		_, _ = s.finishRun(context.Background(), runID, store.FinishRunParams{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "run canceled",
		})
		return
	}
	defer releaseSlot()

	result, runErr := s.executeBackup(ctx, runID, repository, target, password, restSecret, backup)
	// Unregister before persisting the terminal status so observers that see a
	// completed row can never still see a stale cancelable=true flag.
	s.unregisterRun(runID)
	logContent := ""
	if result != nil {
		logContent = result.Output
	}
	if logContent == "" && runErr != nil {
		logContent = runErr.Error()
	}
	s.persistRunLog(runID, backup.ID, logContent, password, restSecret)
	params := finishParams(ctx, result, runErr, password, restSecret)
	// Invalidate snapshots before persisting the terminal status so observers
	// that see the completed run cannot read a stale cached snapshot list.
	s.invalidateSnapshots(repository.ID)
	if _, err := s.finishRun(context.Background(), runID, params); err != nil {
		// The error carries no secret (store messages name columns only).
		s.logger.Error("persist run result", "run_id", runID, "error", err)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(params.Status), "backup finished",
		"run_id", runID,
		"backup_id", backup.ID,
		"backup_name", backup.Name,
		"repo_id", repository.ID,
		"status", string(params.Status),
		"snapshot_id", params.SnapshotID,
		"remote", false,
	)
}

// runRemoteBackup dispatches a backup run to its bound remote Agent. The Hub
// owns persistence, ephemeral token revocation and repository lock release for
// the remote run.
func (s *Server) runRemoteBackup(ctx context.Context, cancel context.CancelFunc, runID string, backup *store.Backup) {
	defer s.wg.Done()
	defer cancel()
	defer s.unregisterRun(runID)
	releaseSlot, acquireErr := s.acquireBackupSlot(ctx)
	if acquireErr != nil {
		_, _ = s.finishRun(context.Background(), runID, store.FinishRunParams{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "run canceled",
		})
		return
	}
	defer releaseSlot()
	if s.agents == nil {
		_, _ = s.finishRun(context.Background(), runID, store.FinishRunParams{
			Status:   store.RunStatusFailed,
			ErrorMsg: "remote agent execution is not configured",
		})
		return
	}
	outcome, _ := s.agents.RunBackup(ctx, agenthub.RunRequest{
		RunID:             runID,
		BackupID:          backup.ID,
		BackupName:        backup.Name,
		AgentID:           backup.AgentID,
		RepoID:            backup.RepoID,
		Operation:         string(core.OperationBackup),
		Sources:           backup.Sources,
		Excludes:          backup.Excludes,
		IExcludes:         backup.IExcludes,
		ExcludeFiles:      backup.ExcludeFiles,
		ExcludeCaches:     backup.ExcludeCaches,
		ExcludeIfPresent:  backup.ExcludeIfPresent,
		ExcludeLargerThan: backup.ExcludeLargerThan,
		OneFileSystem:     backup.OneFileSystem,
		Host:              backup.Host,
		Compression:       backup.Compression,
		SkipIfUnchanged:   backup.SkipIfUnchanged,
		LimitUpload:       backup.LimitUpload,
		LimitDownload:     backup.LimitDownload,
		ReadConcurrency:   backup.ReadConcurrency,
		Tags:              backup.Tags,
	})
	// The Hub already persisted the sanitized log atomically with the terminal
	// run row (including the sanitized error fallback), so no post-return log
	// write is needed here.
	if outcome.PersistFailed {
		// The synchronous start endpoint already returned 202 Accepted, so the
		// persistence failure cannot change that HTTP response. Surface it as
		// an error notification/log instead of treating the attempted outcome
		// as a terminal success. The stored run remains running for startup
		// recovery (MarkInterruptedRuns), and no terminal event is published so
		// SSE subscribers never observe a false terminal transition.
		message := strings.TrimSpace(outcome.ErrorMsg)
		if message == "" {
			message = "run log persistence failed"
		}
		s.logger.Error("remote run persistence failed", "run_id", runID, "error", message)
		notifyCtx, notifyCancel := context.WithTimeout(context.Background(), runPersistTimeout)
		s.NotifyRunOutcome(notifyCtx, runID, backup.Name, store.RunStatusFailed, message)
		notifyCancel()
		return
	}
	if outcome.Status == store.RunStatusCompleted || outcome.Status == store.RunStatusCompletedWithWarnings {
		s.invalidateSnapshots(backup.RepoID)
	}
	s.logger.Log(context.Background(), runOutcomeLevel(outcome.Status), "backup finished",
		"run_id", runID,
		"backup_id", backup.ID,
		"backup_name", backup.Name,
		"repo_id", backup.RepoID,
		"status", string(outcome.Status),
		"snapshot_id", outcome.SnapshotID,
		"remote", true,
	)
	notifyCtx, notifyCancel := context.WithTimeout(context.Background(), runPersistTimeout)
	s.NotifyRunOutcome(notifyCtx, runID, backup.Name, outcome.Status, outcome.ErrorMsg)
	notifyCancel()
}

func (s *Server) executeBackup(ctx context.Context, runID string, repository *store.Repository, target core.Repository, password, restSecret []byte, backup *store.Backup) (result *core.BackupResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// A panic may embed a repository secret (restic errors do), so
			// sanitize it before it reaches the log or the persisted run error.
			detail := sanitizeSecret(fmt.Sprint(recovered), password, restSecret)
			err = fmt.Errorf("backup runner panicked: %s", detail)
			s.logger.Error("backup runner panicked", "run_id", runID, "panic", detail)
		}
	}()
	if strings.TrimSpace(backup.AgentID) != "" {
		// A backup bound to a remote Agent must never silently execute on the
		// Server host; callers route it through the AgentHub.
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID:     runID,
			Operation: core.OperationBackup,
			Status:    core.StatusFailed,
			ExitCode:  -1,
		}}, errors.New("remote agent execution is not configured")
	}
	failed := func(failure error) (*core.BackupResult, error) {
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID:     runID,
			Operation: core.OperationBackup,
			Status:    core.StatusFailed,
			ExitCode:  -1,
		}}, failure
	}
	validationSources := backup.Sources
	if strings.TrimSpace(backup.SourceID) != "" {
		source, sourceErr := s.store.GetSource(ctx, backup.SourceID)
		if sourceErr != nil {
			return failed(sourceErr)
		}
		validationSources = source.Paths
	}
	// Defense in depth: validate both the referenced Source paths and the exact
	// executed backup.Sources slice. A stale or mismatched SourceID must never
	// let a protected path bypass the self-backup guard.
	validationSources, normErr := validateBackupSourcesForAgent(validationSources, backup.AgentID)
	if normErr != nil {
		return failed(normErr)
	}
	executedSources, normErr := validateBackupSourcesForAgent(backup.Sources, backup.AgentID)
	if normErr != nil {
		return failed(normErr)
	}
	if guardErr := s.validateBackupSourcesNotSelf(repository, backup.AgentID, validationSources); guardErr != nil {
		return failed(guardErr)
	}
	if guardErr := s.validateBackupSourcesNotSelf(repository, backup.AgentID, executedSources); guardErr != nil {
		return failed(guardErr)
	}
	paths := executedSources
	pathStatus := core.CheckBackupPaths(executedSources)
	missingWarnings := core.MissingPathWarnings(pathStatus.Missing)
	if len(pathStatus.Existing) == 0 {
		// Never invoke restic without at least one existing path: an empty
		// snapshot would be created otherwise.
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID:     runID,
			Operation: core.OperationBackup,
			Status:    core.StatusFailed,
			ExitCode:  -1,
			Warnings:  missingWarnings,
		}}, core.NoExistingPathsError(pathStatus.Missing)
	}
	paths = pathStatus.Existing

	result, err = s.restic.Backup(ctx, target, core.BackupOptions{
		RunID:             runID,
		Paths:             paths,
		Tags:              backup.Tags,
		Excludes:          backup.Excludes,
		IExcludes:         backup.IExcludes,
		ExcludeFiles:      backup.ExcludeFiles,
		ExcludeCaches:     backup.ExcludeCaches,
		ExcludeIfPresent:  backup.ExcludeIfPresent,
		ExcludeLargerThan: backup.ExcludeLargerThan,
		OneFileSystem:     backup.OneFileSystem,
		Host:              core.ResolveHost(backup.Host, "", s.hostName),
		Compression:       backup.Compression,
		SkipIfUnchanged:   backup.SkipIfUnchanged,
		LimitUpload:       backup.LimitUpload,
		LimitDownload:     backup.LimitDownload,
		ReadConcurrency:   backup.ReadConcurrency,
	})
	if len(missingWarnings) > 0 {
		if result == nil {
			result = &core.BackupResult{CommandResult: core.CommandResult{
				RunID:     runID,
				Operation: core.OperationBackup,
				Status:    core.StatusFailed,
				ExitCode:  -1,
			}}
		}
		result.Warnings = append(missingWarnings, result.Warnings...)
		if err == nil && result.Status == core.StatusCompleted {
			result.Status = core.StatusCompletedWithWarnings
		}
	}
	return result, err
}

// finishRun persists the terminal state of a run with its own timeout, decoupled
// from the (possibly canceled) run context.
func (s *Server) finishRun(ctx context.Context, runID string, params store.FinishRunParams) (*store.Run, error) {
	writeCtx, cancel := context.WithTimeout(ctx, runPersistTimeout)
	defer cancel()
	run, err := s.store.FinishRun(writeCtx, runID, params)
	if err == nil && run != nil {
		// Global warning/error notifications are best-effort and never change
		// the persisted run outcome.
		notifyCtx, notifyCancel := context.WithTimeout(context.Background(), runPersistTimeout)
		s.NotifyRunFinalized(notifyCtx, run)
		notifyCancel()
	}
	return run, err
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

func runOutcomeLevel(status store.RunStatus) slog.Level {
	switch status {
	case store.RunStatusCompletedWithWarnings, store.RunStatusCanceled:
		return slog.LevelWarn
	case store.RunStatusFailed, store.RunStatusInterrupted:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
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
	if result.SkippedNoChanges {
		doc["skipped_no_changes"] = true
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
	_, ok := s.cancels[runID]
	s.mu.Unlock()
	if ok {
		return true
	}
	return s.agents != nil && s.agents.IsRunActive(runID)
}
