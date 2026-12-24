package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ParentJobRun identifies the job run that triggered a legacy restic run via
// job_step_runs.run_id. JobID is nil when the job definition was deleted but
// the historical job run survives.
type ParentJobRun struct {
	JobID     *string
	JobName   string
	JobRunID  string
	RunNumber int
}

// GetRunParentJobRun returns the job run that owns runID, or nil when the run
// was not triggered by a job step. If multiple steps reference the same run,
// the newest job run wins deterministically.
func (s *Store) GetRunParentJobRun(ctx context.Context, runID string) (*ParentJobRun, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, fmt.Errorf("%w: run id must not be empty", ErrInvalid)
	}
	row := s.db.QueryRowContext(ctx, `SELECT jr.job_id, COALESCE(j.name, ''), jr.id, jr.run_number
		FROM job_step_runs jsr
		JOIN job_runs jr ON jr.id = jsr.job_run_id
		LEFT JOIN jobs j ON j.id = jr.job_id
		WHERE jsr.run_id = ?
		ORDER BY jr.started_at DESC, jr.id DESC, jsr.rowid DESC
		LIMIT 1`, runID)
	parent, err := scanParentJobRun(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parent, nil
}

// ListRunParentJobRuns resolves parent job runs for a batch of run ids in one
// query. Runs that were not triggered by a job step are absent from the map.
func (s *Store) ListRunParentJobRuns(ctx context.Context, runIDs []string) (map[string]ParentJobRun, error) {
	out := make(map[string]ParentJobRun, len(runIDs))
	ids := make([]string, 0, len(runIDs))
	seen := make(map[string]struct{}, len(runIDs))
	for _, id := range runIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		ids = append(ids, trimmed)
	}
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT jsr.run_id, jr.job_id, COALESCE(j.name, ''), jr.id, jr.run_number
		FROM job_step_runs jsr
		JOIN job_runs jr ON jr.id = jsr.job_run_id
		LEFT JOIN jobs j ON j.id = jr.job_id
		WHERE jsr.run_id IN (`+placeholders+`)
		ORDER BY jr.started_at DESC, jr.id DESC, jsr.rowid DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list parent job runs: %w", classifyError(err))
	}
	defer rows.Close()
	for rows.Next() {
		var (
			runID     string
			jobID     sql.NullString
			jobName   string
			jobRunID  string
			runNumber int
		)
		if err := rows.Scan(&runID, &jobID, &jobName, &jobRunID, &runNumber); err != nil {
			return nil, fmt.Errorf("store: scan parent job run: %w", err)
		}
		if _, exists := out[runID]; exists {
			continue
		}
		parent := ParentJobRun{
			JobName:   jobName,
			JobRunID:  jobRunID,
			RunNumber: runNumber,
		}
		if jobID.Valid {
			value := jobID.String
			parent.JobID = &value
		}
		out[runID] = parent
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate parent job runs: %w", err)
	}
	return out, nil
}

func scanParentJobRun(row scanner) (*ParentJobRun, error) {
	var (
		parent   ParentJobRun
		jobID    sql.NullString
		jobName  string
		jobRunID string
		runNum   int
	)
	if err := row.Scan(&jobID, &jobName, &jobRunID, &runNum); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("store: scan parent job run: %w", classifyError(err))
	}
	if jobID.Valid {
		value := jobID.String
		parent.JobID = &value
	}
	parent.JobName = jobName
	parent.JobRunID = jobRunID
	parent.RunNumber = runNum
	return &parent, nil
}
