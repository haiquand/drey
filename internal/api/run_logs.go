package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

type runLogResponse struct {
	RunID     string `json:"run_id"`
	Content   string `json:"content"`
	SizeBytes int    `json:"size_bytes"`
	Available bool   `json:"available"`
}

type runLogOutput struct{ Body runLogResponse }

func (s *Server) registerRunLogOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getRunLog",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/runs/{runID}/log",
		Summary:     "Get the persisted process log of a run",
		Tags:        []string{"runs"},
	}, s.getRunLog)
}

func (s *Server) getRunLog(ctx context.Context, in *runIDInput) (*runLogOutput, error) {
	run, err := s.store.GetRun(ctx, in.RunID)
	if err != nil {
		return nil, apiError(err)
	}
	entry, err := s.store.GetRunLog(ctx, run.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return &runLogOutput{Body: runLogResponse{
				RunID:     run.ID,
				Content:   "",
				SizeBytes: 0,
				Available: false,
			}}, nil
		}
		return nil, apiError(err)
	}
	return &runLogOutput{Body: runLogResponse{
		RunID:     entry.RunID,
		Content:   entry.Content,
		SizeBytes: entry.SizeBytes,
		Available: true,
	}}, nil
}

// persistRunLog stores a complete restic process log for a run. Content is
// sanitized defensively, never truncated, and emits a structured warning when
// it exceeds the 256 KB threshold.
func (s *Server) persistRunLog(runID, backupID, content string, secrets ...[]byte) {
	content = sanitizeSecret(content, secrets...)
	if content == "" {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), runPersistTimeout)
	defer cancel()
	if _, err := s.store.PutRunLog(writeCtx, runID, content); err != nil {
		s.logger.Error("persist run log", "run_id", runID, "error", err)
		return
	}
	size := len([]byte(content))
	if size > store.RunLogSizeWarnThreshold {
		s.logger.Warn("run log exceeds 256KB threshold",
			"run_id", runID,
			"backup_id", backupID,
			"bytes", size,
		)
	}
}

// cleanupRunLogsForSnapshots reconciles persisted run logs against the live
// snapshot list of a repository.
func (s *Server) cleanupRunLogsForSnapshots(ctx context.Context, repoID string, snapshots []core.Snapshot) {
	live := make([]string, 0, len(snapshots))
	for i := range snapshots {
		if id := snapshots[i].ID; id != "" {
			live = append(live, id)
		}
	}
	deleted, err := s.store.CleanupRunLogsForRepo(ctx, repoID, live, store.DefaultNoSnapshotRunLogRetention)
	if err != nil {
		s.logger.Warn("cleanup run logs failed", "repo_id", repoID, "error", err)
		return
	}
	if deleted > 0 {
		s.logger.Debug("cleaned up stale run logs", "repo_id", repoID, "deleted", deleted)
	}
}

// snapshotsCleanupEligible reports whether a direct restic snapshots --json
// result is safe to drive run_logs diff cleanup: clean exit and parsed output.
func snapshotsCleanupEligible(result *core.SnapshotsResult) bool {
	return result != nil &&
		result.Status != core.StatusFailed &&
		result.Status != core.StatusCompletedWithWarnings &&
		result.ExitCode == 0
}
