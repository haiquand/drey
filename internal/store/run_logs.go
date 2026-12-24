package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// RunLogSizeWarnThreshold is the size above which callers emit a structured
	// warning. Logs are still stored in full, never truncated.
	RunLogSizeWarnThreshold = 262144
	// DefaultNoSnapshotRunLogRetention is how many logs are kept for terminal
	// non-maintenance runs that have no snapshot_id, grouped per backup_id.
	DefaultNoSnapshotRunLogRetention = 20
	// DefaultMaintenanceRunLogRetention is how many maintenance-type run logs
	// (check/forget/unlock) are kept per repository.
	DefaultMaintenanceRunLogRetention = 50
	// RunLogProtectionWindow protects recent run logs from cleanup even when
	// they appear stale relative to a snapshot listing.
	RunLogProtectionWindow = 10 * time.Minute
	// RunLogNonSnapshotMaxAge is the hard 30-day fallback age for non-snapshot
	// run logs (failed backups, check/forget/restore operations, ...), so those
	// logs cannot grow without bound even when their retention cap is large.
	RunLogNonSnapshotMaxAge = 30 * 24 * time.Hour
)

const runLogColumns = `run_id, content, size_bytes, created_at`

// RunLog is the complete process log captured for one run.
type RunLog struct {
	RunID     string
	Content   string
	SizeBytes int
	CreatedAt time.Time
}

// PutRunLog stores or replaces the complete process log for a run. The entry
// is never truncated; SizeBytes is the byte length of content.
func (s *Store) PutRunLog(ctx context.Context, runID, content string) (*RunLog, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, fmt.Errorf("%w: run log run_id must not be empty", ErrInvalid)
	}
	if err := s.ensureRunExists(ctx, runID); err != nil {
		return nil, err
	}
	sizeBytes := len([]byte(content))
	now := formatTextTimestamp(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO run_logs (`+runLogColumns+`)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET
			content = excluded.content,
			size_bytes = excluded.size_bytes,
			created_at = excluded.created_at`,
		runID, content, sizeBytes, now); err != nil {
		return nil, fmt.Errorf("store: put run log %q: %w", runID, classifyError(err))
	}
	return s.GetRunLog(ctx, runID)
}

// UpsertRunLog is an alias for PutRunLog.
func (s *Store) UpsertRunLog(ctx context.Context, runID, content string) (*RunLog, error) {
	return s.PutRunLog(ctx, runID, content)
}

// SaveRunLog is an alias for PutRunLog.
func (s *Store) SaveRunLog(ctx context.Context, runID, content string) (*RunLog, error) {
	return s.PutRunLog(ctx, runID, content)
}

// GetRunLog loads the stored log for a run.
func (s *Store) GetRunLog(ctx context.Context, runID string) (*RunLog, error) {
	runID = strings.TrimSpace(runID)
	var (
		entry     RunLog
		createdAt string
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+runLogColumns+` FROM run_logs WHERE run_id = ?`, runID).
		Scan(&entry.RunID, &entry.Content, &entry.SizeBytes, &createdAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: run log %q: %w", runID, ErrNotFound)
		}
		return nil, fmt.Errorf("store: get run log %q: %w", runID, classifyError(err))
	}
	parsed, err := parseTextTimestamp("run log", "created_at", createdAt)
	if err != nil {
		return nil, err
	}
	entry.CreatedAt = parsed
	return &entry, nil
}

// DeleteRunLog removes the stored log for a run.
func (s *Store) DeleteRunLog(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	result, err := s.db.ExecContext(ctx, `DELETE FROM run_logs WHERE run_id = ?`, runID)
	if err != nil {
		return fmt.Errorf("store: delete run log %q: %w", runID, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete run log %q: %w", runID, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: run log %q: %w", runID, ErrNotFound)
	}
	return nil
}

// ListRunLogs returns stored run logs newest first.
func (s *Store) ListRunLogs(ctx context.Context, limit int) ([]RunLog, error) {
	if limit <= 0 {
		limit = DefaultRunListLimit
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+runLogColumns+`
		FROM run_logs ORDER BY created_at DESC, run_id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list run logs: %w", classifyError(err))
	}
	defer rows.Close()
	logs := make([]RunLog, 0, 8)
	for rows.Next() {
		var (
			entry     RunLog
			createdAt string
		)
		if err := rows.Scan(&entry.RunID, &entry.Content, &entry.SizeBytes, &createdAt); err != nil {
			return nil, fmt.Errorf("store: scan run log: %w", err)
		}
		parsed, err := parseTextTimestamp("run log", "created_at", createdAt)
		if err != nil {
			return nil, err
		}
		entry.CreatedAt = parsed
		logs = append(logs, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list run logs: %w", err)
	}
	return logs, nil
}

// CleanupRunLogsForRepo removes stale run logs for a repository:
//   - successful snapshot-producing backup runs whose snapshot_id is not in
//     liveSnapshotIDs (operation == "backup" and non-empty snapshot_id, matching
//     ListSnapshotRuns),
//   - maintenance-type runs (check/forget/unlock/restore/...) without a
//     snapshot_id beyond the latest DefaultMaintenanceRunLogRetention per
//     repo_id,
//   - other terminal non-snapshot runs beyond the newest keepNoSnapshot entries
//     per backup_id, and
//   - any terminal non-snapshot run (failed backup, check, forget, restore,
//     even when it carries a snapshot_id) whose run and log are older than
//     RunLogNonSnapshotMaxAge (30 days).
//
// Every run/log newer than RunLogProtectionWindow is protected and never
// deleted, regardless of the live snapshot list. In-flight running runs are
// left untouched. It returns the number of deleted log rows.
func (s *Store) CleanupRunLogsForRepo(ctx context.Context, repoID string, liveSnapshotIDs []string, keepNoSnapshot int) (int64, error) {
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return 0, fmt.Errorf("%w: cleanup repository id must not be empty", ErrInvalid)
	}
	if keepNoSnapshot <= 0 {
		keepNoSnapshot = DefaultNoSnapshotRunLogRetention
	}
	live := make(map[string]struct{}, len(liveSnapshotIDs))
	for _, id := range liveSnapshotIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			live[trimmed] = struct{}{}
		}
	}
	nowMillis := s.nowMillis()
	cutoffMillis := nowMillis - RunLogProtectionWindow.Milliseconds()
	cutoffText := formatTextTimestamp(toTime(cutoffMillis))
	maxAgeCutoffMillis := nowMillis - RunLogNonSnapshotMaxAge.Milliseconds()
	maxAgeCutoffText := formatTextTimestamp(toTime(maxAgeCutoffMillis))

	var deleted int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT rl.run_id, COALESCE(r.backup_id, ''), r.operation, r.status, r.snapshot_id, r.started_at, r.finished_at, rl.created_at
			FROM run_logs rl
			JOIN runs r ON r.id = rl.run_id
			WHERE r.repo_id = ?
			ORDER BY r.started_at DESC, r.id DESC`, repoID)
		if err != nil {
			return fmt.Errorf("store: query run logs for cleanup: %w", classifyError(err))
		}
		var ids []string
		noSnapshotCounts := make(map[string]int)
		maintenanceCount := 0
		for rows.Next() {
			var (
				logRunID, backupID, operation, snapshotID string
				status                                    string
				startedAt                                 int64
				finishedAt                                sql.NullInt64
				logCreatedAt                              string
			)
			if err := rows.Scan(&logRunID, &backupID, &operation, &status, &snapshotID, &startedAt, &finishedAt, &logCreatedAt); err != nil {
				_ = rows.Close()
				return fmt.Errorf("store: scan run log cleanup candidate: %w", err)
			}
			// Never delete logs for runs or log rows inside the protection
			// window, including any unparseable timestamp (fail closed). They
			// still count toward retention so protected recent entries do not
			// extend the kept set beyond the cap.
			protected := startedAt >= cutoffMillis || (finishedAt.Valid && finishedAt.Int64 >= cutoffMillis)
			if _, err := parseTextTimestamp("run log", "created_at", logCreatedAt); err != nil || logCreatedAt >= cutoffText {
				protected = true
			}
			// Non-snapshot logs expire unconditionally after 30 days (beyond the
			// protection window). The log row must also be old so a freshly
			// written log for an old run is never swept.
			expiredByAge := startedAt < maxAgeCutoffMillis &&
				(!finishedAt.Valid || finishedAt.Int64 < maxAgeCutoffMillis) &&
				logCreatedAt < maxAgeCutoffText
			// Only snapshot-producing backup runs participate in snapshot-linked
			// retention. Restore/check/forget/failed runs keep a snapshot_id for
			// provenance but must use the non-snapshot retention rules and the
			// 30-day fallback below.
			isSnapshotBackup := strings.EqualFold(strings.TrimSpace(operation), "backup") &&
				strings.TrimSpace(snapshotID) != "" && isSuccessfulRunStatus(status)
			if isSnapshotBackup {
				if !protected {
					if _, ok := live[strings.TrimSpace(snapshotID)]; !ok {
						ids = append(ids, logRunID)
					}
				}
				continue
			}
			if isRetainedNoSnapshotStatus(status) {
				if isMaintenanceRunOperation(operation) {
					maintenanceCount++
					if !protected && (expiredByAge || maintenanceCount > DefaultMaintenanceRunLogRetention) {
						ids = append(ids, logRunID)
					}
					continue
				}
				noSnapshotCounts[backupID]++
				if !protected && (expiredByAge || noSnapshotCounts[backupID] > keepNoSnapshot) {
					ids = append(ids, logRunID)
				}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: iterate run log cleanup candidates: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("store: close run log cleanup candidates: %w", err)
		}
		for _, id := range ids {
			result, err := tx.ExecContext(ctx, `DELETE FROM run_logs WHERE run_id = ?`, id)
			if err != nil {
				return fmt.Errorf("store: cleanup delete run log %q: %w", id, classifyError(err))
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("store: cleanup delete run log %q: %w", id, err)
			}
			deleted += affected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func isMaintenanceRunOperation(operation string) bool {
	switch strings.ToLower(strings.TrimSpace(operation)) {
	case "check", "forget", "unlock", "prune", "restore", "snapshots", "verify_existing", "ls", "dump":
		return true
	default:
		return false
	}
}

// CleanupRunLogs is an alias for CleanupRunLogsForRepo using the default
// no-snapshot retention.
func (s *Store) CleanupRunLogs(ctx context.Context, repoID string, liveSnapshotIDs []string) (int64, error) {
	return s.CleanupRunLogsForRepo(ctx, repoID, liveSnapshotIDs, DefaultNoSnapshotRunLogRetention)
}

func isSuccessfulRunStatus(status string) bool {
	switch RunStatus(status) {
	case RunStatusCompleted, RunStatusCompletedWithWarnings:
		return true
	default:
		return false
	}
}

func isRetainedNoSnapshotStatus(status string) bool {
	switch RunStatus(status) {
	case RunStatusCompleted, RunStatusCompletedWithWarnings,
		RunStatusFailed, RunStatusInterrupted, RunStatusCanceled:
		return true
	default:
		return false
	}
}

func (s *Store) ensureRunExists(ctx context.Context, runID string) error {
	var existing string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM runs WHERE id = ?`, runID).Scan(&existing)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: run %q: %w", runID, ErrNotFound)
		}
		return fmt.Errorf("store: check run %q: %w", runID, classifyError(err))
	}
	return nil
}
