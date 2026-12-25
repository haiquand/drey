package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const runColumns = `id, backup_id, repo_id, agent_id, source_name, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at`

// interruptedMessage is written into error_msg when a run is recovered after a
// crash, unless the run already carried an error.
const interruptedMessage = "run interrupted: server restarted before the run finished"

// CreateRun records the start of an operation. Status defaults to running;
// when BackupID is set the backup must exist and belong to RepoID.
func (s *Store) CreateRun(ctx context.Context, params CreateRunParams) (*Run, error) {
	repoID, err := validateText("run repository id", params.RepoID)
	if err != nil {
		return nil, err
	}
	operation, err := validateText("run operation", params.Operation)
	if err != nil {
		return nil, err
	}
	// A run is created in flight and closed later by FinishRun, which is what
	// stamps finished_at. Accepting a terminal status here would produce a
	// finished run with finished_at == NULL, so only running (the default) is
	// allowed.
	status := RunStatusRunning
	if params.Status != "" && params.Status != status {
		return nil, fmt.Errorf("%w: a new run must be running, got status %q", ErrInvalid, string(params.Status))
	}
	startedAt := params.StartedAt
	if startedAt.IsZero() {
		startedAt = toTime(s.nowMillis())
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}

	var backupID any
	if params.BackupID != nil {
		trimmed := strings.TrimSpace(*params.BackupID)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: run backup id must not be empty", ErrInvalid)
		}
		var owner string
		err := s.db.QueryRowContext(ctx, `SELECT repo_id FROM backups WHERE id = ?`, trimmed).Scan(&owner)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil, fmt.Errorf("store: backup %q: %w", trimmed, ErrNotFound)
		case err != nil:
			return nil, fmt.Errorf("store: load backup %q: %w", trimmed, err)
		case owner != repoID:
			return nil, fmt.Errorf("%w: backup %q belongs to repository %q, not %q",
				ErrInvalid, trimmed, owner, repoID)
		}
		backupID = trimmed
	} else {
		backupID = nil
	}

	if _, err := s.db.ExecContext(ctx, `INSERT INTO runs (`+runColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, '', '{}', '', ?, NULL)`,
		id, backupID, repoID, nullableStringID(params.AgentID), strings.TrimSpace(params.SourceName), operation, string(status), toMillis(startedAt),
	); err != nil {
		return nil, fmt.Errorf("store: create run: %w", classifyError(err))
	}
	return s.GetRun(ctx, id)
}

// GetRun loads a run by id.
func (s *Store) GetRun(ctx context.Context, id string) (*Run, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id)
	return scanRun(row, id)
}

// DefaultRunListLimit bounds ListRuns when the caller does not pass a limit.
const DefaultRunListLimit = 100

// ListRuns returns the most recent runs across all backups and repositories,
// newest first. A non-positive limit falls back to DefaultRunListLimit.
func (s *Store) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = DefaultRunListLimit
	}
	return s.queryRuns(ctx, `SELECT `+runColumns+` FROM runs
		ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
}

// ListRunsByBackup returns the runs of a backup, newest first.
func (s *Store) ListRunsByBackup(ctx context.Context, backupID string) ([]Run, error) {
	return s.queryRuns(ctx, `SELECT `+runColumns+` FROM runs WHERE backup_id = ?
		ORDER BY started_at DESC, id DESC`, strings.TrimSpace(backupID))
}

// ListRunsByRepo returns the runs of a repository, newest first.
func (s *Store) ListRunsByRepo(ctx context.Context, repoID string) ([]Run, error) {
	return s.queryRuns(ctx, `SELECT `+runColumns+` FROM runs WHERE repo_id = ?
		ORDER BY started_at DESC, id DESC`, strings.TrimSpace(repoID))
}

// ListSnapshotRuns returns backup runs that produced a snapshot, newest first
// (started_at desc, id desc) so callers can pick the most recent run per
// (repo_id, snapshot_id) with a single query.
func (s *Store) ListSnapshotRuns(ctx context.Context) ([]Run, error) {
	return s.queryRuns(ctx, `SELECT `+runColumns+` FROM runs
		WHERE operation = ? AND trim(snapshot_id) <> ''
		ORDER BY started_at DESC, id DESC`, "backup")
}

// ListRunningRuns returns the runs still marked running, oldest first.
func (s *Store) ListRunningRuns(ctx context.Context) ([]Run, error) {
	return s.queryRuns(ctx, `SELECT `+runColumns+` FROM runs WHERE status = ?
		ORDER BY started_at, id`, string(RunStatusRunning))
}

// RunCounts summarizes run totals across all statuses.
type RunCounts struct {
	Total                 int
	Running               int
	Completed             int
	CompletedWithWarnings int
	Failed                int
	Interrupted           int
	Canceled              int
}

// CountRuns returns the number of runs grouped by status and the overall total.
func (s *Store) CountRuns(ctx context.Context) (RunCounts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM runs GROUP BY status`)
	if err != nil {
		return RunCounts{}, fmt.Errorf("store: count runs: %w", classifyError(err))
	}
	defer rows.Close()

	var counts RunCounts
	for rows.Next() {
		var (
			status string
			n      int
		)
		if err := rows.Scan(&status, &n); err != nil {
			return RunCounts{}, fmt.Errorf("store: scan run count: %w", err)
		}
		counts.Total += n
		switch RunStatus(status) {
		case RunStatusRunning:
			counts.Running = n
		case RunStatusCompleted:
			counts.Completed = n
		case RunStatusCompletedWithWarnings:
			counts.CompletedWithWarnings = n
		case RunStatusFailed:
			counts.Failed = n
		case RunStatusInterrupted:
			counts.Interrupted = n
		case RunStatusCanceled:
			counts.Canceled = n
		}
	}
	if err := rows.Err(); err != nil {
		return RunCounts{}, fmt.Errorf("store: count runs: %w", err)
	}
	return counts, nil
}

// RunLast24hStats summarizes top-level runs started in the last 24 hours.
// Top-level means job_runs plus runs that are not referenced by a job step
// (job_step_runs.run_id), so a job's internal step runs are never double
// counted. Only completed, completed_with_warnings and failed contribute to the
// outcome buckets; every status contributes to Total.
type RunLast24hStats struct {
	Total     int
	Succeeded int
	Warnings  int
	Failed    int
}

// RunLast24hStats counts top-level runs started within the last 24 hours using
// the store clock.
func (s *Store) RunLast24hStats(ctx context.Context) (RunLast24hStats, error) {
	cutoff := s.now().Add(-24 * time.Hour).UnixMilli()
	var stats RunLast24hStats
	err := s.db.QueryRowContext(ctx, `SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'completed_with_warnings' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)
		FROM (
			SELECT status FROM job_runs WHERE started_at >= ?
			UNION ALL
			SELECT r.status FROM runs r
			WHERE r.started_at >= ?
			  AND NOT EXISTS (SELECT 1 FROM job_step_runs jsr WHERE jsr.run_id = r.id)
		)`, cutoff, cutoff).Scan(&stats.Total, &stats.Succeeded, &stats.Warnings, &stats.Failed)
	if err != nil {
		return RunLast24hStats{}, fmt.Errorf("store: run stats last 24h: %w", classifyError(err))
	}
	return stats, nil
}

// FinishRun closes a running run. Status must be terminal (completed,
// completed_with_warnings, failed, interrupted or canceled).
func (s *Store) FinishRun(ctx context.Context, id string, params FinishRunParams) (*Run, error) {
	return s.finishRun(ctx, id, params, nil)
}

// FinishRunWithLog closes a running run and stores its complete process log in
// the same transaction. Callers must sanitize logContent before calling; it is
// stored verbatim and never truncated. An empty logContent leaves run_logs
// untouched (no row is created), preserving the unavailable-log behavior for
// older agents that report no output. If any write fails the whole transition
// rolls back, so the run stays running for startup recovery instead of becoming
// terminal without its log.
func (s *Store) FinishRunWithLog(ctx context.Context, id string, params FinishRunParams, logContent string) (*Run, error) {
	return s.finishRun(ctx, id, params, &logContent)
}

func (s *Store) finishRun(ctx context.Context, id string, params FinishRunParams, logContent *string) (*Run, error) {
	if !params.Status.valid() || !params.Status.Terminal() {
		return nil, fmt.Errorf("%w: finish requires a terminal run status, got %q",
			ErrInvalid, string(params.Status))
	}
	summary, err := normalizeSummary(params.Summary)
	if err != nil {
		return nil, err
	}
	now := s.now()
	finishedAt := toMillis(now)
	logCreatedAt := ""
	writeLog := logContent != nil && *logContent != ""
	if writeLog {
		logCreatedAt = formatTextTimestamp(now)
	}
	snapshotID := strings.TrimSpace(params.SnapshotID)
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var (
			backupID  sql.NullString
			startedAt int64
		)
		err := tx.QueryRowContext(ctx,
			`SELECT backup_id, started_at FROM runs WHERE id = ? AND status = ?`,
			id, string(RunStatusRunning)).Scan(&backupID, &startedAt)
		if errors.Is(err, sql.ErrNoRows) {
			var status string
			currentErr := tx.QueryRowContext(ctx, `SELECT status FROM runs WHERE id = ?`, id).Scan(&status)
			switch {
			case errors.Is(currentErr, sql.ErrNoRows):
				return fmt.Errorf("store: run %q: %w", id, ErrNotFound)
			case currentErr != nil:
				return fmt.Errorf("store: finish run %q: %w", id, classifyError(currentErr))
			default:
				return fmt.Errorf("%w: run %q is not running (status %q)", ErrConflict, id, status)
			}
		}
		if err != nil {
			return fmt.Errorf("store: finish run %q: %w", id, classifyError(err))
		}
		result, err := tx.ExecContext(ctx, `UPDATE runs
			SET status = ?, exit_code = ?, snapshot_id = ?, summary_json = ?, error_msg = ?, finished_at = ?
			WHERE id = ? AND status = ?`,
			string(params.Status), params.ExitCode, snapshotID, summary,
			strings.TrimSpace(params.ErrorMsg), finishedAt, id, string(RunStatusRunning),
		)
		if err != nil {
			return fmt.Errorf("store: finish run %q: %w", id, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: finish run %q: %w", id, err)
		}
		if affected == 0 {
			return fmt.Errorf("%w: run %q is not running", ErrConflict, id)
		}
		if backupID.Valid {
			snapshotSize := int64(0)
			if snapshotID != "" {
				snapshotSize = summarySnapshotSize(summary)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE backups
				SET last_run_id = ?, last_run_status = ?, last_snapshot_id = ?, last_snapshot_size = ?, last_run_at = ?
				WHERE id = ? AND (last_run_at IS NULL OR last_run_at <= ?)`,
				id, string(params.Status), snapshotID, snapshotSize, startedAt, backupID.String, startedAt,
			); err != nil {
				return fmt.Errorf("store: update backup summary for run %q: %w", id, classifyError(err))
			}
		}
		if writeLog {
			sizeBytes := len([]byte(*logContent))
			if _, err := tx.ExecContext(ctx, `INSERT INTO run_logs (`+runLogColumns+`)
				VALUES (?, ?, ?, ?)
				ON CONFLICT(run_id) DO UPDATE SET
					content = excluded.content,
					size_bytes = excluded.size_bytes,
					created_at = excluded.created_at`,
				id, *logContent, sizeBytes, logCreatedAt); err != nil {
				return fmt.Errorf("store: put run log %q: %w", id, classifyError(err))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetRun(ctx, id)
}

// summarySnapshotSize extracts the logical snapshot size cached for a backup
// from a normalized run summary. total_bytes_processed wins over data_added,
// matching the snapshot browser's size semantics.
func summarySnapshotSize(summary string) int64 {
	if strings.TrimSpace(summary) == "" {
		return 0
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(summary), &doc); err != nil {
		return 0
	}
	candidates := []map[string]any{doc}
	if restic, ok := doc["restic"].(map[string]any); ok {
		candidates = append([]map[string]any{restic}, candidates...)
	}
	for _, source := range candidates {
		if value := int64FromJSON(source["total_bytes_processed"]); value > 0 {
			return value
		}
		if value := int64FromJSON(source["data_added"]); value > 0 {
			return value
		}
	}
	return 0
}

func int64FromJSON(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	default:
		return 0
	}
}

// MarkInterruptedRuns marks every run still in running state as interrupted and
// returns how many rows were updated. It is meant to run at startup to recover
// from a crash; calling it again is a no-op. The backups summary cache is
// refreshed in the same transaction using the same started_at guard as
// FinishRun, so older interrupted runs never clobber a newer run summary.
func (s *Store) MarkInterruptedRuns(ctx context.Context) (int64, error) {
	var affected int64
	finishedAt := s.nowMillis()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, backup_id, snapshot_id, summary_json, started_at
			FROM runs WHERE status = ? ORDER BY started_at, id`, string(RunStatusRunning))
		if err != nil {
			return fmt.Errorf("store: list running runs: %w", classifyError(err))
		}
		type runningRun struct {
			id         string
			backupID   sql.NullString
			snapshotID string
			summary    string
			startedAt  int64
		}
		var running []runningRun
		for rows.Next() {
			var run runningRun
			if err := rows.Scan(&run.id, &run.backupID, &run.snapshotID, &run.summary, &run.startedAt); err != nil {
				rows.Close()
				return fmt.Errorf("store: scan running run: %w", err)
			}
			running = append(running, run)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("store: list running runs: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("store: list running runs: %w", err)
		}
		if len(running) == 0 {
			return nil
		}
		result, err := tx.ExecContext(ctx, `UPDATE runs
			SET status = ?, finished_at = ?,
				error_msg = CASE WHEN length(trim(error_msg)) = 0 THEN ? ELSE error_msg END
			WHERE status = ?`,
			string(RunStatusInterrupted), finishedAt, interruptedMessage, string(RunStatusRunning),
		)
		if err != nil {
			return fmt.Errorf("store: mark interrupted runs: %w", classifyError(err))
		}
		affected, err = result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: mark interrupted runs: %w", err)
		}
		for _, run := range running {
			if !run.backupID.Valid {
				continue
			}
			snapshotID := strings.TrimSpace(run.snapshotID)
			snapshotSize := int64(0)
			if snapshotID != "" {
				snapshotSize = summarySnapshotSize(run.summary)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE backups
				SET last_run_id = ?, last_run_status = ?, last_snapshot_id = ?, last_snapshot_size = ?, last_run_at = ?
				WHERE id = ? AND (last_run_at IS NULL OR last_run_at <= ?)`,
				run.id, string(RunStatusInterrupted), snapshotID, snapshotSize, run.startedAt,
				run.backupID.String, run.startedAt,
			); err != nil {
				return fmt.Errorf("store: update backup summary for interrupted run %q: %w", run.id, classifyError(err))
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

func (s *Store) queryRuns(ctx context.Context, query string, args ...any) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list runs: %w", err)
	}
	defer rows.Close()

	runs := make([]Run, 0, 8)
	for rows.Next() {
		run, err := scanRun(rows, "")
		if err != nil {
			return nil, err
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list runs: %w", err)
	}
	return runs, nil
}

func scanRun(row scanner, id string) (*Run, error) {
	var (
		run        Run
		backupID   sql.NullString
		agentID    sql.NullString
		status     string
		exitCode   sql.NullInt64
		summary    string
		startedAt  int64
		finishedAt sql.NullInt64
	)
	if err := row.Scan(&run.ID, &backupID, &run.RepoID, &agentID, &run.SourceName, &run.Operation, &status, &exitCode,
		&run.SnapshotID, &summary, &run.ErrorMsg, &startedAt, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: run %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan run: %w", err)
	}
	run.Status = RunStatus(status)
	if backupID.Valid {
		backup := backupID.String
		run.BackupID = &backup
	}
	if agentID.Valid {
		run.AgentID = agentID.String
	}
	if exitCode.Valid {
		code := int(exitCode.Int64)
		run.ExitCode = &code
	}
	parsedSummary, err := parseSummary(summary)
	if err != nil {
		return nil, err
	}
	run.Summary = parsedSummary
	run.StartedAt = toTime(startedAt)
	if finishedAt.Valid {
		finished := toTime(finishedAt.Int64)
		run.FinishedAt = &finished
	}
	return &run, nil
}
