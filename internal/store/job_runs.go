package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	jobRunColumns = `id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at, run_number`

	jobRunInterruptedMessage  = "job run interrupted: server restarted before the run finished"
	jobStepInterruptedMessage = "job step interrupted: server restarted before the step finished"
)

// CreateJobRun records a new job execution. Status defaults to
// running; Trigger defaults to manual.
func (s *Store) CreateJobRun(ctx context.Context, params CreateJobRunParams) (*JobRun, error) {
	jobID, err := optionalCreateID("job run job id", params.JobID)
	if err != nil {
		return nil, err
	}
	scheduleID, err := optionalCreateID("job run schedule id", params.ScheduleID)
	if err != nil {
		return nil, err
	}
	trigger := params.Trigger
	if trigger == "" {
		trigger = JobTriggerManual
	}
	if !trigger.valid() {
		return nil, fmt.Errorf("%w: job run trigger %q must be %q or %q",
			ErrInvalid, string(trigger), JobTriggerManual, JobTriggerSchedule)
	}
	status := params.Status
	if status == "" {
		status = JobRunRunning
	}
	if !status.valid() {
		return nil, fmt.Errorf("%w: job run status %q is not supported", ErrInvalid, string(status))
	}
	startedAt := params.StartedAt
	if startedAt.IsZero() {
		startedAt = toTime(s.nowMillis())
	}
	var finishedAt any
	if status.Terminal() {
		finishedAt = toMillis(startedAt)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	if err := s.inTx(ctx, func(tx *sql.Tx) error {
		// Allocate the next per-job run number inside the same immediate
		// transaction as the INSERT so concurrent creates never collide.
		var runNumber int
		var query string
		args := []any{}
		if jobID == nil {
			query = `SELECT COALESCE(MAX(run_number), 0) + 1 FROM job_runs WHERE job_id IS NULL`
		} else {
			query = `SELECT COALESCE(MAX(run_number), 0) + 1 FROM job_runs WHERE job_id = ?`
			args = append(args, jobID)
		}
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&runNumber); err != nil {
			return fmt.Errorf("store: allocate job run number: %w", classifyError(err))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO job_runs (`+jobRunColumns+`)
			VALUES (?, ?, ?, ?, ?, '', '[]', ?, ?, ?)`,
			id, jobID, scheduleID, string(trigger), string(status), toMillis(startedAt), finishedAt, runNumber,
		); err != nil {
			return fmt.Errorf("store: create job run: %w", classifyError(err))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return s.GetJobRun(ctx, id)
}

// GetJobRun loads a job run by id.
func (s *Store) GetJobRun(ctx context.Context, id string) (*JobRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id)
	return scanJobRun(row, id)
}

// ListJobRuns returns job runs newest first. An optional positive
// limit bounds the result.
func (s *Store) ListJobRuns(ctx context.Context, limit ...int) ([]JobRun, error) {
	query := `SELECT ` + jobRunColumns + ` FROM job_runs ORDER BY started_at DESC, id DESC`
	return s.queryJobRuns(ctx, query, firstLimit(limit))
}

// ListJobRunsByJob returns runs of one job, newest first.
func (s *Store) ListJobRunsByJob(ctx context.Context, jobID string, limit ...int) ([]JobRun, error) {
	query := `SELECT ` + jobRunColumns + ` FROM job_runs WHERE job_id = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryJobRuns(ctx, query, firstLimit(limit), strings.TrimSpace(jobID))
}

// ListJobRunsBySchedule returns runs of one schedule, newest first.
func (s *Store) ListJobRunsBySchedule(ctx context.Context, scheduleID string, limit ...int) ([]JobRun, error) {
	query := `SELECT ` + jobRunColumns + ` FROM job_runs WHERE schedule_id = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryJobRuns(ctx, query, firstLimit(limit), strings.TrimSpace(scheduleID))
}

// ListRunningJobRuns returns job runs still marked running, oldest
// first. It is useful for diagnostics; crash recovery uses MarkInterruptedJobRuns.
func (s *Store) ListRunningJobRuns(ctx context.Context) ([]JobRun, error) {
	return s.queryJobRuns(ctx, `SELECT `+jobRunColumns+` FROM job_runs
		WHERE status = ? ORDER BY started_at, id`, 0, string(JobRunRunning))
}

// ListActiveJobRuns returns runs that are either running or waiting for
// approval, oldest first.
func (s *Store) ListActiveJobRuns(ctx context.Context) ([]JobRun, error) {
	return s.queryJobRuns(ctx, `SELECT `+jobRunColumns+` FROM job_runs
		WHERE status IN (?, ?) ORDER BY started_at, id`, 0,
		string(JobRunRunning), string(JobRunWaitingApproval))
}

// ListJobRunsByStatus returns runs in one lifecycle state, newest first.
func (s *Store) ListJobRunsByStatus(ctx context.Context, status JobRunStatus, limit ...int) ([]JobRun, error) {
	if !status.valid() {
		return nil, fmt.Errorf("%w: job run status %q is not supported", ErrInvalid, string(status))
	}
	query := `SELECT ` + jobRunColumns + ` FROM job_runs WHERE status = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryJobRuns(ctx, query, firstLimit(limit), string(status))
}

// UpdateJobRun applies the non-nil fields and returns the stored row.
// Empty JobID or ScheduleID values clear the association.
func (s *Store) UpdateJobRun(ctx context.Context, id string, params UpdateJobRunParams) (*JobRun, error) {
	var updated *JobRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Status != nil && run.Status.Terminal() && !params.Status.Terminal() {
			return fmt.Errorf("%w: job run %q is already terminal (status %q)", ErrConflict, id, run.Status)
		}
		if params.JobID != nil {
			run.JobID, err = optionalUpdateID("job run job id", *params.JobID)
			if err != nil {
				return err
			}
		}
		if params.ScheduleID != nil {
			run.ScheduleID, err = optionalUpdateID("job run schedule id", *params.ScheduleID)
			if err != nil {
				return err
			}
		}
		if params.Trigger != nil {
			if !params.Trigger.valid() {
				return fmt.Errorf("%w: job run trigger %q must be %q or %q",
					ErrInvalid, string(*params.Trigger), JobTriggerManual, JobTriggerSchedule)
			}
			run.Trigger = *params.Trigger
		}
		statusChanged := params.Status != nil
		if params.Status != nil {
			if !params.Status.valid() {
				return fmt.Errorf("%w: job run status %q is not supported", ErrInvalid, string(*params.Status))
			}
			run.Status = *params.Status
		}
		if params.ErrorMsg != nil {
			run.ErrorMsg = strings.TrimSpace(*params.ErrorMsg)
		}
		if params.Warnings != nil {
			run.Warnings = append([]JobRunWarning(nil), (*params.Warnings)...)
		}
		warningsJSON, err := marshalJobRunWarnings(run.Warnings)
		if err != nil {
			return err
		}
		switch {
		case params.FinishedAt != nil:
			finished := *params.FinishedAt
			run.FinishedAt = &finished
		case statusChanged && run.Status.Terminal():
			finished := toTime(s.nowMillis())
			run.FinishedAt = &finished
		case statusChanged:
			run.FinishedAt = nil
		}
		var finishedAt any
		if run.FinishedAt != nil {
			finishedAt = toMillis(*run.FinishedAt)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_runs
			SET job_id = ?, schedule_id = ?, trigger = ?, status = ?, error_msg = ?, warnings_json = ?, finished_at = ?
			WHERE id = ?`,
			nullableID(run.JobID), nullableID(run.ScheduleID), string(run.Trigger),
			string(run.Status), run.ErrorMsg, warningsJSON, finishedAt, id,
		); err != nil {
			return fmt.Errorf("store: update job run %q: %w", id, classifyError(err))
		}
		updated, err = scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UpdateJobRunStatusUnlessTerminal updates a run's status and error message
// only while it is still active. It returns the stored row and whether the
// update was applied; a late write after the run already reached a terminal
// state is an idempotent no-op (applied=false, err=nil).
func (s *Store) UpdateJobRunStatusUnlessTerminal(ctx context.Context, id string, status JobRunStatus, errorMsg *string) (*JobRun, bool, error) {
	if !status.valid() {
		return nil, false, fmt.Errorf("%w: job run status %q is not supported", ErrInvalid, string(status))
	}
	var (
		updated *JobRun
		applied bool
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if run.Status.Terminal() {
			updated = run
			return nil
		}
		run.Status = status
		if errorMsg != nil {
			run.ErrorMsg = strings.TrimSpace(*errorMsg)
		}
		var finishedAt any
		if status.Terminal() {
			finished := toTime(s.nowMillis())
			run.FinishedAt = &finished
			finishedAt = toMillis(finished)
		} else {
			run.FinishedAt = nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_runs
			SET status = ?, error_msg = ?, finished_at = ?
			WHERE id = ?`,
			string(run.Status), run.ErrorMsg, finishedAt, id,
		); err != nil {
			return fmt.Errorf("store: update job run status %q: %w", id, classifyError(err))
		}
		updated, err = scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return updated, applied, nil
}

// AppendJobRunWarnings atomically appends warnings to a job run and
// returns the stored row. It works on terminal runs too, because a hook failure
// can be reported after the run itself finished.
func (s *Store) AppendJobRunWarnings(ctx context.Context, id string, warnings ...JobRunWarning) (*JobRun, error) {
	if len(warnings) == 0 {
		return s.GetJobRun(ctx, id)
	}
	var updated *JobRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		run.Warnings = append(run.Warnings, warnings...)
		warningsJSON, err := marshalJobRunWarnings(run.Warnings)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE job_runs SET warnings_json = ? WHERE id = ?`, warningsJSON, id); err != nil {
			return fmt.Errorf("store: append job run warnings %q: %w", id, classifyError(err))
		}
		stored, err := scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		updated = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// AppendJobRunWarning appends exactly one warning.
func (s *Store) AppendJobRunWarning(ctx context.Context, id string, warning JobRunWarning) (*JobRun, error) {
	return s.AppendJobRunWarnings(ctx, id, warning)
}

// AddJobRunWarning is a convenience wrapper around AppendJobRunWarnings.
func (s *Store) AddJobRunWarning(ctx context.Context, id string, warning JobRunWarning) (*JobRun, error) {
	return s.AppendJobRunWarnings(ctx, id, warning)
}

// FinishJobRun closes a job run with a terminal status.
func (s *Store) FinishJobRun(ctx context.Context, id string, params FinishJobRunParams) (*JobRun, error) {
	if !params.Status.valid() || !params.Status.Terminal() {
		return nil, fmt.Errorf("%w: finish requires a terminal job run status, got %q",
			ErrInvalid, string(params.Status))
	}
	status := params.Status
	errorMsg := params.ErrorMsg
	return s.UpdateJobRun(ctx, id, UpdateJobRunParams{
		Status:   &status,
		ErrorMsg: &errorMsg,
	})
}

// DeleteJobRun removes a job run and its step runs.
func (s *Store) DeleteJobRun(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM job_runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete job run %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete job run %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: job run %q: %w", id, ErrNotFound)
	}
	return nil
}

// MarkInterruptedJobRuns recovers job runs left active by a crash.
// Active job runs and their non-terminal steps become interrupted, and
// count is the number of job runs updated. Calling it again is a no-op.
func (s *Store) MarkInterruptedJobRuns(ctx context.Context) (int64, error) {
	var affected int64
	now := s.nowMillis()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE job_runs
			SET status = ?, finished_at = ?,
				error_msg = CASE WHEN length(trim(error_msg)) = 0 THEN ? ELSE error_msg END
			WHERE status IN (?, ?)`,
			string(JobRunInterrupted), now, jobRunInterruptedMessage,
			string(JobRunRunning), string(JobRunWaitingApproval),
		)
		if err != nil {
			return fmt.Errorf("store: mark interrupted job runs: %w", classifyError(err))
		}
		affected, err = result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: mark interrupted job runs: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_step_runs
			SET status = ?, finished_at = ?,
				error_msg = CASE WHEN length(trim(error_msg)) = 0 THEN ? ELSE error_msg END
			WHERE status IN (?, ?, ?)`,
			string(JobStepInterrupted), now, jobStepInterruptedMessage,
			string(JobStepPending), string(JobStepRunning), string(JobStepWaitingApproval),
		); err != nil {
			return fmt.Errorf("store: mark interrupted job steps: %w", classifyError(err))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

func firstLimit(limits []int) int {
	if len(limits) > 0 && limits[0] > 0 {
		return limits[0]
	}
	return 0
}

func (s *Store) queryJobRuns(ctx context.Context, query string, limit int, args ...any) ([]JobRun, error) {
	query = strings.TrimSpace(query)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list job runs: %w", classifyError(err))
	}
	defer rows.Close()

	runs := make([]JobRun, 0, 8)
	for rows.Next() {
		run, err := scanJobRun(rows, "")
		if err != nil {
			return nil, err
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list job runs: %w", err)
	}
	return runs, nil
}

func scanJobRun(row scanner, id string) (*JobRun, error) {
	var (
		run               JobRun
		jobID, scheduleID sql.NullString
		trigger, status   string
		warningsJSON      string
		startedAt         int64
		finishedAt        sql.NullInt64
	)
	if err := row.Scan(&run.ID, &jobID, &scheduleID, &trigger, &status, &run.ErrorMsg,
		&warningsJSON, &startedAt, &finishedAt, &run.RunNumber); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: job run %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan job run: %w", err)
	}
	if jobID.Valid {
		value := jobID.String
		run.JobID = &value
	}
	if scheduleID.Valid {
		value := scheduleID.String
		run.ScheduleID = &value
	}
	run.Trigger = JobRunTrigger(trigger)
	run.Status = JobRunStatus(status)
	var err error
	if run.Warnings, err = parseJobRunWarnings(warningsJSON); err != nil {
		return nil, err
	}
	run.StartedAt = toTime(startedAt)
	if finishedAt.Valid {
		finished := toTime(finishedAt.Int64)
		run.FinishedAt = &finished
	}
	return &run, nil
}

func marshalJobRunWarnings(warnings []JobRunWarning) (string, error) {
	if warnings == nil {
		warnings = []JobRunWarning{}
	}
	encoded, err := json.Marshal(warnings)
	if err != nil {
		return "", fmt.Errorf("%w: job run warnings are not encodable: %v", ErrInvalid, err)
	}
	return string(encoded), nil
}

func parseJobRunWarnings(raw string) ([]JobRunWarning, error) {
	if strings.TrimSpace(raw) == "" {
		return []JobRunWarning{}, nil
	}
	var warnings []JobRunWarning
	if err := json.Unmarshal([]byte(raw), &warnings); err != nil {
		return nil, fmt.Errorf("store: stored job run warnings are not a JSON list: %w", err)
	}
	if warnings == nil {
		warnings = []JobRunWarning{}
	}
	return warnings, nil
}

func optionalCreateID(kind string, raw *string) (any, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: %s must not be empty", ErrInvalid, kind)
	}
	return trimmed, nil
}

func optionalUpdateID(kind, raw string) (*string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	return &trimmed, nil
}

func nullableID(value *string) any {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil
	}
	return strings.TrimSpace(*value)
}
