package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const jobStepRunColumns = `id, job_run_id, step_id, action, status, attempt, run_id, output_json, approval_deadline, approved_by, error_msg, started_at, finished_at`

// CreateJobStepRun records one step of a job run. Status defaults
// to pending and Attempt defaults to 1.
func (s *Store) CreateJobStepRun(ctx context.Context, params CreateJobStepRunParams) (*JobStepRun, error) {
	jobRunID, err := validateText("job step run job run id", params.JobRunID)
	if err != nil {
		return nil, err
	}
	stepID, err := validateText("job step run step id", params.StepID)
	if err != nil {
		return nil, err
	}
	if !params.Action.valid() {
		return nil, fmt.Errorf("%w: job step action %q is not supported", ErrInvalid, string(params.Action))
	}
	status := params.Status
	if status == "" {
		status = JobStepPending
	}
	if !status.valid() {
		return nil, fmt.Errorf("%w: job step status %q is not supported", ErrInvalid, string(status))
	}
	attempt := params.Attempt
	if attempt == 0 {
		attempt = 1
	}
	if attempt < 0 {
		return nil, fmt.Errorf("%w: job step attempt must be positive", ErrInvalid)
	}
	runID, err := optionalCreateID("job step run id", params.RunID)
	if err != nil {
		return nil, err
	}
	output, err := normalizeObject("job step output", params.Output)
	if err != nil {
		return nil, err
	}
	outputJSON, err := marshalObject("job step output", output)
	if err != nil {
		return nil, err
	}
	finishedAt := params.FinishedAt
	if finishedAt == nil && status.Terminal() {
		finished := toTime(s.nowMillis())
		finishedAt = &finished
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO job_step_runs (`+jobStepRunColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, jobRunID, stepID, string(params.Action), string(status), attempt, runID, outputJSON,
		timePtrMillis(params.ApprovalDeadline), strings.TrimSpace(params.ApprovedBy), "",
		timePtrMillis(params.StartedAt), timePtrMillis(finishedAt),
	); err != nil {
		return nil, fmt.Errorf("store: create job step run: %w", classifyError(err))
	}
	return s.GetJobStepRun(ctx, id)
}

// GetJobStepRun loads a step run by id.
func (s *Store) GetJobStepRun(ctx context.Context, id string) (*JobStepRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobStepRunColumns+` FROM job_step_runs WHERE id = ?`, id)
	return scanJobStepRun(row, id)
}

// GetJobStepRunByStep loads a step by its job run and step id.
func (s *Store) GetJobStepRunByStep(ctx context.Context, jobRunID, stepID string) (*JobStepRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobStepRunColumns+`
		FROM job_step_runs WHERE job_run_id = ? AND step_id = ?`,
		strings.TrimSpace(jobRunID), strings.TrimSpace(stepID))
	return scanJobStepRun(row, strings.TrimSpace(jobRunID)+"/"+strings.TrimSpace(stepID))
}

// ListJobStepRuns returns the steps of a job run in creation order.
func (s *Store) ListJobStepRuns(ctx context.Context, jobRunID string, limit ...int) ([]JobStepRun, error) {
	query := `SELECT ` + jobStepRunColumns + ` FROM job_step_runs
		WHERE job_run_id = ? ORDER BY rowid`
	return s.queryJobStepRuns(ctx, query, firstLimit(limit), strings.TrimSpace(jobRunID))
}

// ListJobStepRunsByRun is an explicit alias for callers that prefer the
// longer name.
func (s *Store) ListJobStepRunsByRun(ctx context.Context, jobRunID string, limit ...int) ([]JobStepRun, error) {
	return s.ListJobStepRuns(ctx, jobRunID, limit...)
}

// ListJobStepRunsByJobRun is an alias for ListJobStepRuns.
func (s *Store) ListJobStepRunsByJobRun(ctx context.Context, jobRunID string, limit ...int) ([]JobStepRun, error) {
	return s.ListJobStepRuns(ctx, jobRunID, limit...)
}

// ListJobStepRunsByStatus returns step runs in one lifecycle state.
func (s *Store) ListJobStepRunsByStatus(ctx context.Context, status JobStepStatus, limit ...int) ([]JobStepRun, error) {
	if !status.valid() {
		return nil, fmt.Errorf("%w: job step status %q is not supported", ErrInvalid, string(status))
	}
	query := `SELECT ` + jobStepRunColumns + ` FROM job_step_runs
		WHERE status = ? ORDER BY rowid`
	return s.queryJobStepRuns(ctx, query, firstLimit(limit), string(status))
}

// UpdateJobStepRun applies the non-nil fields and returns the stored row.
// An empty RunID clears the link to the underlying restic run.
func (s *Store) UpdateJobStepRun(ctx context.Context, id string, params UpdateJobStepRunParams) (*JobStepRun, error) {
	var updated *JobStepRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		step, err := scanJobStepRun(tx.QueryRowContext(ctx,
			`SELECT `+jobStepRunColumns+` FROM job_step_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Status != nil && step.Status.Terminal() && !params.Status.Terminal() {
			return fmt.Errorf("%w: job step %q is already terminal (status %q)", ErrConflict, id, step.Status)
		}
		statusChanged := params.Status != nil
		if params.Status != nil {
			if !params.Status.valid() {
				return fmt.Errorf("%w: job step status %q is not supported", ErrInvalid, string(*params.Status))
			}
			step.Status = *params.Status
		}
		if params.Attempt != nil {
			if *params.Attempt <= 0 {
				return fmt.Errorf("%w: job step attempt must be positive", ErrInvalid)
			}
			step.Attempt = *params.Attempt
		}
		if params.RunID != nil {
			step.RunID, err = optionalUpdateID("job step run id", *params.RunID)
			if err != nil {
				return err
			}
		}
		if params.Output != nil {
			if step.Output, err = normalizeObject("job step output", *params.Output); err != nil {
				return err
			}
		}
		if params.ApprovalDeadline != nil {
			deadline := *params.ApprovalDeadline
			step.ApprovalDeadline = &deadline
		}
		if params.ApprovedBy != nil {
			step.ApprovedBy = strings.TrimSpace(*params.ApprovedBy)
		}
		if params.ErrorMsg != nil {
			step.ErrorMsg = strings.TrimSpace(*params.ErrorMsg)
		}
		if params.StartedAt != nil {
			started := *params.StartedAt
			step.StartedAt = &started
		}
		switch {
		case params.FinishedAt != nil:
			finished := *params.FinishedAt
			step.FinishedAt = &finished
		case statusChanged && step.Status.Terminal():
			finished := toTime(s.nowMillis())
			step.FinishedAt = &finished
		case statusChanged:
			step.FinishedAt = nil
		}
		outputJSON, err := marshalObject("job step output", step.Output)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_step_runs
			SET status = ?, attempt = ?, run_id = ?, output_json = ?, approval_deadline = ?,
				approved_by = ?, error_msg = ?, started_at = ?, finished_at = ?
			WHERE id = ?`,
			string(step.Status), step.Attempt, nullableID(step.RunID), outputJSON,
			timePtrMillis(step.ApprovalDeadline), step.ApprovedBy, step.ErrorMsg,
			timePtrMillis(step.StartedAt), timePtrMillis(step.FinishedAt), id,
		); err != nil {
			return fmt.Errorf("store: update job step run %q: %w", id, classifyError(err))
		}
		updated, err = scanJobStepRun(tx.QueryRowContext(ctx,
			`SELECT `+jobStepRunColumns+` FROM job_step_runs WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// MarkWaitingApproval atomically transitions a running job run and its
// pending/running step to waiting_approval. Late or out-of-order calls after
// the step or run has already left the expected state are no-ops: they return
// applied=false without modifying either table.
func (s *Store) MarkWaitingApproval(ctx context.Context, runID, stepID string, deadline time.Time) (bool, error) {
	runID = strings.TrimSpace(runID)
	stepID = strings.TrimSpace(stepID)
	var applied bool
	rollbackNotRunning := errors.New("job run is no longer running")
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanJobRun(tx.QueryRowContext(ctx,
			`SELECT `+jobRunColumns+` FROM job_runs WHERE id = ?`, runID), runID)
		if err != nil {
			return err
		}
		if run.Status != JobRunRunning {
			return nil
		}

		step, err := scanJobStepRun(tx.QueryRowContext(ctx,
			`SELECT `+jobStepRunColumns+` FROM job_step_runs WHERE job_run_id = ? AND step_id = ?`,
			runID, stepID), runID+"/"+stepID)
		switch {
		case err == nil:
			if step.Status != JobStepPending && step.Status != JobStepRunning {
				return nil
			}
			result, err := tx.ExecContext(ctx, `UPDATE job_step_runs
				SET status = ?, approval_deadline = ?
				WHERE id = ? AND status IN (?, ?)`,
				string(JobStepWaitingApproval), toMillis(deadline), step.ID,
				string(JobStepPending), string(JobStepRunning),
			)
			if err != nil {
				return fmt.Errorf("store: mark job step %q waiting for approval: %w", step.ID, classifyError(err))
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("store: mark job step %q waiting for approval: %w", step.ID, err)
			}
			if affected == 0 {
				return nil
			}
		case errors.Is(err, ErrNotFound):
			id, err := newID()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO job_step_runs (`+jobStepRunColumns+`)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, runID, stepID, string(JobStepApproval), string(JobStepWaitingApproval),
				1, nil, "{}", toMillis(deadline), "", "", nil, nil,
			); err != nil {
				return fmt.Errorf("store: create approval job step run: %w", classifyError(err))
			}
		default:
			return err
		}

		result, err := tx.ExecContext(ctx, `UPDATE job_runs
			SET status = ? WHERE id = ? AND status = ?`,
			string(JobRunWaitingApproval), runID, string(JobRunRunning))
		if err != nil {
			return fmt.Errorf("store: mark job run %q waiting for approval: %w", runID, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: mark job run %q waiting for approval: %w", runID, err)
		}
		if affected == 0 {
			return rollbackNotRunning
		}
		applied = true
		return nil
	})
	if errors.Is(err, rollbackNotRunning) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return applied, nil
}

// FinishJobStepRun closes a step run with a terminal status.
func (s *Store) FinishJobStepRun(ctx context.Context, id string, params FinishJobStepRunParams) (*JobStepRun, error) {
	if !params.Status.valid() || !params.Status.Terminal() {
		return nil, fmt.Errorf("%w: finish requires a terminal job step status, got %q",
			ErrInvalid, string(params.Status))
	}
	status := params.Status
	errorMsg := params.ErrorMsg
	return s.UpdateJobStepRun(ctx, id, UpdateJobStepRunParams{
		Status:   &status,
		RunID:    params.RunID,
		ErrorMsg: &errorMsg,
	})
}

// DeleteJobStepRun removes a step run.
func (s *Store) DeleteJobStepRun(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM job_step_runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete job step run %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete job step run %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: job step run %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryJobStepRuns(ctx context.Context, query string, limit int, args ...any) ([]JobStepRun, error) {
	query = strings.TrimSpace(query)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list job step runs: %w", classifyError(err))
	}
	defer rows.Close()

	steps := make([]JobStepRun, 0, 8)
	for rows.Next() {
		step, err := scanJobStepRun(rows, "")
		if err != nil {
			return nil, err
		}
		steps = append(steps, *step)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list job step runs: %w", err)
	}
	return steps, nil
}

func scanJobStepRun(row scanner, id string) (*JobStepRun, error) {
	var (
		step                  JobStepRun
		action, status        string
		runID                 sql.NullString
		output                string
		approvalDeadline      sql.NullInt64
		startedAt, finishedAt sql.NullInt64
	)
	if err := row.Scan(&step.ID, &step.JobRunID, &step.StepID, &action, &status,
		&step.Attempt, &runID, &output, &approvalDeadline, &step.ApprovedBy,
		&step.ErrorMsg, &startedAt, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: job step run %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan job step run: %w", err)
	}
	step.Action = JobStepAction(action)
	step.Status = JobStepStatus(status)
	if runID.Valid {
		value := runID.String
		step.RunID = &value
	}
	var err error
	if step.Output, err = parseObject("job step output", output); err != nil {
		return nil, err
	}
	if approvalDeadline.Valid {
		value := toTime(approvalDeadline.Int64)
		step.ApprovalDeadline = &value
	}
	if startedAt.Valid {
		value := toTime(startedAt.Int64)
		step.StartedAt = &value
	}
	if finishedAt.Valid {
		value := toTime(finishedAt.Int64)
		step.FinishedAt = &value
	}
	return &step, nil
}

func timePtrMillis(value *time.Time) any {
	if value == nil {
		return nil
	}
	return toMillis(*value)
}
