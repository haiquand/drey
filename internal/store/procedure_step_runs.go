package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const procedureStepRunColumns = `id, procedure_run_id, step_id, action, status, attempt, run_id, output_json, approval_deadline, approved_by, error_msg, started_at, finished_at`

// CreateProcedureStepRun records one step of a procedure run. Status defaults
// to pending and Attempt defaults to 1.
func (s *Store) CreateProcedureStepRun(ctx context.Context, params CreateProcedureStepRunParams) (*ProcedureStepRun, error) {
	procedureRunID, err := validateText("procedure step run procedure run id", params.ProcedureRunID)
	if err != nil {
		return nil, err
	}
	stepID, err := validateText("procedure step run step id", params.StepID)
	if err != nil {
		return nil, err
	}
	if !params.Action.valid() {
		return nil, fmt.Errorf("%w: procedure step action %q is not supported", ErrInvalid, string(params.Action))
	}
	status := params.Status
	if status == "" {
		status = ProcedureStepPending
	}
	if !status.valid() {
		return nil, fmt.Errorf("%w: procedure step status %q is not supported", ErrInvalid, string(status))
	}
	attempt := params.Attempt
	if attempt == 0 {
		attempt = 1
	}
	if attempt < 0 {
		return nil, fmt.Errorf("%w: procedure step attempt must be positive", ErrInvalid)
	}
	runID, err := optionalCreateID("procedure step run id", params.RunID)
	if err != nil {
		return nil, err
	}
	output, err := normalizeObject("procedure step output", params.Output)
	if err != nil {
		return nil, err
	}
	outputJSON, err := marshalObject("procedure step output", output)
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
	if _, err := s.db.ExecContext(ctx, `INSERT INTO procedure_step_runs (`+procedureStepRunColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, procedureRunID, stepID, string(params.Action), string(status), attempt, runID, outputJSON,
		timePtrMillis(params.ApprovalDeadline), strings.TrimSpace(params.ApprovedBy), "",
		timePtrMillis(params.StartedAt), timePtrMillis(finishedAt),
	); err != nil {
		return nil, fmt.Errorf("store: create procedure step run: %w", classifyError(err))
	}
	return s.GetProcedureStepRun(ctx, id)
}

// GetProcedureStepRun loads a step run by id.
func (s *Store) GetProcedureStepRun(ctx context.Context, id string) (*ProcedureStepRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+procedureStepRunColumns+` FROM procedure_step_runs WHERE id = ?`, id)
	return scanProcedureStepRun(row, id)
}

// GetProcedureStepRunByStep loads a step by its procedure run and step id.
func (s *Store) GetProcedureStepRunByStep(ctx context.Context, procedureRunID, stepID string) (*ProcedureStepRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+procedureStepRunColumns+`
		FROM procedure_step_runs WHERE procedure_run_id = ? AND step_id = ?`,
		strings.TrimSpace(procedureRunID), strings.TrimSpace(stepID))
	return scanProcedureStepRun(row, strings.TrimSpace(procedureRunID)+"/"+strings.TrimSpace(stepID))
}

// ListProcedureStepRuns returns the steps of a procedure run in creation order.
func (s *Store) ListProcedureStepRuns(ctx context.Context, procedureRunID string, limit ...int) ([]ProcedureStepRun, error) {
	query := `SELECT ` + procedureStepRunColumns + ` FROM procedure_step_runs
		WHERE procedure_run_id = ? ORDER BY rowid`
	return s.queryProcedureStepRuns(ctx, query, firstLimit(limit), strings.TrimSpace(procedureRunID))
}

// ListProcedureStepRunsByRun is an explicit alias for callers that prefer the
// longer name.
func (s *Store) ListProcedureStepRunsByRun(ctx context.Context, procedureRunID string, limit ...int) ([]ProcedureStepRun, error) {
	return s.ListProcedureStepRuns(ctx, procedureRunID, limit...)
}

// ListProcedureStepRunsByProcedureRun is an alias for ListProcedureStepRuns.
func (s *Store) ListProcedureStepRunsByProcedureRun(ctx context.Context, procedureRunID string, limit ...int) ([]ProcedureStepRun, error) {
	return s.ListProcedureStepRuns(ctx, procedureRunID, limit...)
}

// ListProcedureStepRunsByStatus returns step runs in one lifecycle state.
func (s *Store) ListProcedureStepRunsByStatus(ctx context.Context, status ProcedureStepStatus, limit ...int) ([]ProcedureStepRun, error) {
	if !status.valid() {
		return nil, fmt.Errorf("%w: procedure step status %q is not supported", ErrInvalid, string(status))
	}
	query := `SELECT ` + procedureStepRunColumns + ` FROM procedure_step_runs
		WHERE status = ? ORDER BY rowid`
	return s.queryProcedureStepRuns(ctx, query, firstLimit(limit), string(status))
}

// UpdateProcedureStepRun applies the non-nil fields and returns the stored row.
// An empty RunID clears the link to the underlying restic run.
func (s *Store) UpdateProcedureStepRun(ctx context.Context, id string, params UpdateProcedureStepRunParams) (*ProcedureStepRun, error) {
	var updated *ProcedureStepRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		step, err := scanProcedureStepRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureStepRunColumns+` FROM procedure_step_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		statusChanged := params.Status != nil
		if params.Status != nil {
			if !params.Status.valid() {
				return fmt.Errorf("%w: procedure step status %q is not supported", ErrInvalid, string(*params.Status))
			}
			step.Status = *params.Status
		}
		if params.Attempt != nil {
			if *params.Attempt <= 0 {
				return fmt.Errorf("%w: procedure step attempt must be positive", ErrInvalid)
			}
			step.Attempt = *params.Attempt
		}
		if params.RunID != nil {
			step.RunID, err = optionalUpdateID("procedure step run id", *params.RunID)
			if err != nil {
				return err
			}
		}
		if params.Output != nil {
			if step.Output, err = normalizeObject("procedure step output", *params.Output); err != nil {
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
		outputJSON, err := marshalObject("procedure step output", step.Output)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE procedure_step_runs
			SET status = ?, attempt = ?, run_id = ?, output_json = ?, approval_deadline = ?,
				approved_by = ?, error_msg = ?, started_at = ?, finished_at = ?
			WHERE id = ?`,
			string(step.Status), step.Attempt, nullableID(step.RunID), outputJSON,
			timePtrMillis(step.ApprovalDeadline), step.ApprovedBy, step.ErrorMsg,
			timePtrMillis(step.StartedAt), timePtrMillis(step.FinishedAt), id,
		); err != nil {
			return fmt.Errorf("store: update procedure step run %q: %w", id, classifyError(err))
		}
		updated, err = scanProcedureStepRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureStepRunColumns+` FROM procedure_step_runs WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// FinishProcedureStepRun closes a step run with a terminal status.
func (s *Store) FinishProcedureStepRun(ctx context.Context, id string, params FinishProcedureStepRunParams) (*ProcedureStepRun, error) {
	if !params.Status.valid() || !params.Status.Terminal() {
		return nil, fmt.Errorf("%w: finish requires a terminal procedure step status, got %q",
			ErrInvalid, string(params.Status))
	}
	status := params.Status
	errorMsg := params.ErrorMsg
	return s.UpdateProcedureStepRun(ctx, id, UpdateProcedureStepRunParams{
		Status:   &status,
		RunID:    params.RunID,
		ErrorMsg: &errorMsg,
	})
}

// DeleteProcedureStepRun removes a step run.
func (s *Store) DeleteProcedureStepRun(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM procedure_step_runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete procedure step run %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete procedure step run %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: procedure step run %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryProcedureStepRuns(ctx context.Context, query string, limit int, args ...any) ([]ProcedureStepRun, error) {
	query = strings.TrimSpace(query)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list procedure step runs: %w", classifyError(err))
	}
	defer rows.Close()

	steps := make([]ProcedureStepRun, 0, 8)
	for rows.Next() {
		step, err := scanProcedureStepRun(rows, "")
		if err != nil {
			return nil, err
		}
		steps = append(steps, *step)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list procedure step runs: %w", err)
	}
	return steps, nil
}

func scanProcedureStepRun(row scanner, id string) (*ProcedureStepRun, error) {
	var (
		step                  ProcedureStepRun
		action, status        string
		runID                 sql.NullString
		output                string
		approvalDeadline      sql.NullInt64
		startedAt, finishedAt sql.NullInt64
	)
	if err := row.Scan(&step.ID, &step.ProcedureRunID, &step.StepID, &action, &status,
		&step.Attempt, &runID, &output, &approvalDeadline, &step.ApprovedBy,
		&step.ErrorMsg, &startedAt, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: procedure step run %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan procedure step run: %w", err)
	}
	step.Action = ProcedureStepAction(action)
	step.Status = ProcedureStepStatus(status)
	if runID.Valid {
		value := runID.String
		step.RunID = &value
	}
	var err error
	if step.Output, err = parseObject("procedure step output", output); err != nil {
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
