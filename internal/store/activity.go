package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Activity run kind/status filter values exposed by GET /api/v1/activity/runs.
const (
	ActivityKindAll         = "all"
	ActivityKindBackups     = "backups"
	ActivityKindJobs        = "jobs"
	ActivityKindMaintenance = "maintenance"

	ActivityStatusAll      = "all"
	ActivityStatusRunning  = "running"
	ActivityStatusFailed   = "failed"
	ActivityStatusWarnings = "warnings"
)

// ActivityRunFilter narrows the unified top-level activity stream.
type ActivityRunFilter struct {
	Kind     string
	Status   string
	Query    string
	Page     int
	PageSize int
}

// ActivityRun is one top-level run row: either a run not referenced by a job
// step or a job run. TargetType/TargetID/TargetName identify the navigable
// resource. StepsCount/StepOperations carry the ordered job step summary.
type ActivityRun struct {
	ID             string
	Kind           string
	Operation      string
	Status         string
	TargetType     string
	TargetID       string
	TargetName     string
	BackupID       *string
	JobID          *string
	RunNumber      *int
	HasLog         bool
	StartedAt      time.Time
	FinishedAt     *time.Time
	ErrorMsg       string
	StepsCount     int
	StepOperations []string
}

const activityBaseCTE = `WITH base AS (
	SELECT
		r.id AS id,
		r.operation AS operation,
		r.operation AS kind,
		r.status AS status,
		CASE WHEN r.backup_id IS NOT NULL THEN 'backup' ELSE 'repository' END AS target_type,
		CASE WHEN r.backup_id IS NOT NULL THEN r.backup_id ELSE r.repo_id END AS target_id,
		CASE WHEN r.backup_id IS NOT NULL THEN COALESCE(b.name, r.backup_id) ELSE COALESCE(repo.name, r.repo_id) END AS target_name,
		r.backup_id AS backup_id,
		NULL AS job_id,
		NULL AS run_number,
		CASE WHEN EXISTS (SELECT 1 FROM run_logs rl WHERE rl.run_id = r.id) THEN 1 ELSE 0 END AS has_log,
		r.started_at AS started_at,
		r.finished_at AS finished_at,
		r.error_msg AS error_msg,
		CASE WHEN r.operation IN ('backup', 'restore') THEN 'backups' ELSE 'maintenance' END AS category,
		'run' AS row_source
	FROM runs r
	LEFT JOIN backups b ON b.id = r.backup_id
	LEFT JOIN repositories repo ON repo.id = r.repo_id
	WHERE NOT EXISTS (SELECT 1 FROM job_step_runs jsr WHERE jsr.run_id = r.id)
	UNION ALL
	SELECT
		jr.id AS id,
		'job' AS operation,
		'job' AS kind,
		jr.status AS status,
		'job' AS target_type,
		COALESCE(jr.job_id, '') AS target_id,
		COALESCE(j.name, 'Ad-hoc job') AS target_name,
		NULL AS backup_id,
		jr.job_id AS job_id,
		jr.run_number AS run_number,
		0 AS has_log,
		jr.started_at AS started_at,
		jr.finished_at AS finished_at,
		jr.error_msg AS error_msg,
		'jobs' AS category,
		'job' AS row_source
	FROM job_runs jr
	LEFT JOIN jobs j ON j.id = jr.job_id
)`

// ListActivityRuns returns one page of the unified activity stream plus the
// total number of matching rows. Filtering and pagination are pushed down to
// SQL; step summaries for the page's job runs are fetched in one follow-up
// query.
func (s *Store) ListActivityRuns(ctx context.Context, filter ActivityRunFilter) ([]ActivityRun, int, error) {
	kind := strings.TrimSpace(filter.Kind)
	if kind == "" {
		kind = ActivityKindAll
	}
	status := strings.TrimSpace(filter.Status)
	if status == "" {
		status = ActivityStatusAll
	}
	page := filter.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}

	var conditions []string
	var whereArgs []any
	switch kind {
	case ActivityKindAll:
	case ActivityKindBackups, ActivityKindJobs, ActivityKindMaintenance:
		conditions = append(conditions, "category = ?")
		whereArgs = append(whereArgs, kind)
	default:
		return nil, 0, fmt.Errorf("%w: activity kind %q must be all, backups, jobs or maintenance",
			ErrInvalid, kind)
	}
	switch status {
	case ActivityStatusAll:
	case ActivityStatusRunning:
		conditions = append(conditions, "status IN ('running', 'waiting_approval')")
	case ActivityStatusFailed:
		conditions = append(conditions, "status = 'failed'")
	case ActivityStatusWarnings:
		conditions = append(conditions, "status = 'completed_with_warnings'")
	default:
		return nil, 0, fmt.Errorf("%w: activity status %q must be all, running, failed or warnings",
			ErrInvalid, status)
	}
	if query := strings.ToLower(strings.TrimSpace(filter.Query)); query != "" {
		conditions = append(conditions, `(instr(lower(target_name), ?) > 0 OR instr(lower(target_id), ?) > 0 OR instr(lower(operation), ?) > 0)`)
		whereArgs = append(whereArgs, query, query, query)
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	countQuery := activityBaseCTE + ` SELECT COUNT(*) FROM base` + where
	var total int
	if err := s.db.QueryRowContext(ctx, countQuery, whereArgs...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count activity runs: %w", classifyError(err))
	}

	listArgs := append([]any(nil), whereArgs...)
	listQuery := activityBaseCTE + `
		SELECT id, operation, kind, status, target_type, target_id, target_name,
			backup_id, job_id, run_number, has_log, started_at, finished_at, error_msg, row_source
		FROM base` + where + `
		ORDER BY started_at DESC, id DESC
		LIMIT ? OFFSET ?`
	listArgs = append(listArgs, pageSize, (page-1)*pageSize)

	rows, err := s.db.QueryContext(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: list activity runs: %w", classifyError(err))
	}
	items := make([]ActivityRun, 0, pageSize)
	jobIDs := make([]string, 0, 8)
	for rows.Next() {
		var (
			item            ActivityRun
			backupID, jobID sql.NullString
			runNumber       sql.NullInt64
			hasLog          int
			startedAt       int64
			finishedAt      sql.NullInt64
			rowSource       string
		)
		if err := rows.Scan(&item.ID, &item.Operation, &item.Kind, &item.Status,
			&item.TargetType, &item.TargetID, &item.TargetName,
			&backupID, &jobID, &runNumber, &hasLog, &startedAt, &finishedAt,
			&item.ErrorMsg, &rowSource); err != nil {
			_ = rows.Close()
			return nil, 0, fmt.Errorf("store: scan activity run: %w", err)
		}
		if backupID.Valid {
			value := backupID.String
			item.BackupID = &value
		}
		if jobID.Valid {
			value := jobID.String
			item.JobID = &value
		}
		if runNumber.Valid {
			value := int(runNumber.Int64)
			item.RunNumber = &value
		}
		item.HasLog = hasLog != 0
		item.StartedAt = toTime(startedAt)
		if finishedAt.Valid {
			value := toTime(finishedAt.Int64)
			item.FinishedAt = &value
		}
		item.StepOperations = []string{}
		if rowSource == "job" {
			jobIDs = append(jobIDs, item.ID)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, 0, fmt.Errorf("store: iterate activity runs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, fmt.Errorf("store: close activity runs: %w", err)
	}
	if len(jobIDs) > 0 {
		summaries, err := s.loadActivityJobSteps(ctx, jobIDs)
		if err != nil {
			return nil, 0, err
		}
		for i := range items {
			if steps, ok := summaries[items[i].ID]; ok {
				items[i].StepOperations = steps
				items[i].StepsCount = len(steps)
			}
		}
	}
	return items, total, nil
}

func (s *Store) loadActivityJobSteps(ctx context.Context, jobRunIDs []string) (map[string][]string, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(jobRunIDs)), ",")
	args := make([]any, 0, len(jobRunIDs))
	for _, id := range jobRunIDs {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT job_run_id, action FROM job_step_runs
		WHERE job_run_id IN (`+placeholders+`)
		ORDER BY job_run_id, rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: load activity job steps: %w", classifyError(err))
	}
	defer rows.Close()
	out := make(map[string][]string, len(jobRunIDs))
	for rows.Next() {
		var runID, action string
		if err := rows.Scan(&runID, &action); err != nil {
			return nil, fmt.Errorf("store: scan activity job step: %w", err)
		}
		out[runID] = append(out[runID], action)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate activity job steps: %w", err)
	}
	return out, nil
}
