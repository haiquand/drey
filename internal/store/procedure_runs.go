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
	procedureRunColumns = `id, procedure_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at`

	procedureRunInterruptedMessage  = "procedure run interrupted: server restarted before the run finished"
	procedureStepInterruptedMessage = "procedure step interrupted: server restarted before the step finished"
)

// CreateProcedureRun records a new procedure execution. Status defaults to
// running; Trigger defaults to manual.
func (s *Store) CreateProcedureRun(ctx context.Context, params CreateProcedureRunParams) (*ProcedureRun, error) {
	procedureID, err := optionalCreateID("procedure run procedure id", params.ProcedureID)
	if err != nil {
		return nil, err
	}
	scheduleID, err := optionalCreateID("procedure run schedule id", params.ScheduleID)
	if err != nil {
		return nil, err
	}
	trigger := params.Trigger
	if trigger == "" {
		trigger = ProcedureTriggerManual
	}
	if !trigger.valid() {
		return nil, fmt.Errorf("%w: procedure run trigger %q must be %q or %q",
			ErrInvalid, string(trigger), ProcedureTriggerManual, ProcedureTriggerSchedule)
	}
	status := params.Status
	if status == "" {
		status = ProcedureRunRunning
	}
	if !status.valid() {
		return nil, fmt.Errorf("%w: procedure run status %q is not supported", ErrInvalid, string(status))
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
	if _, err := s.db.ExecContext(ctx, `INSERT INTO procedure_runs (`+procedureRunColumns+`)
		VALUES (?, ?, ?, ?, ?, '', '[]', ?, ?)`,
		id, procedureID, scheduleID, string(trigger), string(status), toMillis(startedAt), finishedAt,
	); err != nil {
		return nil, fmt.Errorf("store: create procedure run: %w", classifyError(err))
	}
	return s.GetProcedureRun(ctx, id)
}

// GetProcedureRun loads a procedure run by id.
func (s *Store) GetProcedureRun(ctx context.Context, id string) (*ProcedureRun, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+procedureRunColumns+` FROM procedure_runs WHERE id = ?`, id)
	return scanProcedureRun(row, id)
}

// ListProcedureRuns returns procedure runs newest first. An optional positive
// limit bounds the result.
func (s *Store) ListProcedureRuns(ctx context.Context, limit ...int) ([]ProcedureRun, error) {
	query := `SELECT ` + procedureRunColumns + ` FROM procedure_runs ORDER BY started_at DESC, id DESC`
	return s.queryProcedureRuns(ctx, query, firstLimit(limit))
}

// ListProcedureRunsByProcedure returns runs of one procedure, newest first.
func (s *Store) ListProcedureRunsByProcedure(ctx context.Context, procedureID string, limit ...int) ([]ProcedureRun, error) {
	query := `SELECT ` + procedureRunColumns + ` FROM procedure_runs WHERE procedure_id = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryProcedureRuns(ctx, query, firstLimit(limit), strings.TrimSpace(procedureID))
}

// ListProcedureRunsBySchedule returns runs of one schedule, newest first.
func (s *Store) ListProcedureRunsBySchedule(ctx context.Context, scheduleID string, limit ...int) ([]ProcedureRun, error) {
	query := `SELECT ` + procedureRunColumns + ` FROM procedure_runs WHERE schedule_id = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryProcedureRuns(ctx, query, firstLimit(limit), strings.TrimSpace(scheduleID))
}

// ListRunningProcedureRuns returns procedure runs still marked running, oldest
// first. It is useful for diagnostics; crash recovery uses MarkInterruptedProcedureRuns.
func (s *Store) ListRunningProcedureRuns(ctx context.Context) ([]ProcedureRun, error) {
	return s.queryProcedureRuns(ctx, `SELECT `+procedureRunColumns+` FROM procedure_runs
		WHERE status = ? ORDER BY started_at, id`, 0, string(ProcedureRunRunning))
}

// ListActiveProcedureRuns returns runs that are either running or waiting for
// approval, oldest first.
func (s *Store) ListActiveProcedureRuns(ctx context.Context) ([]ProcedureRun, error) {
	return s.queryProcedureRuns(ctx, `SELECT `+procedureRunColumns+` FROM procedure_runs
		WHERE status IN (?, ?) ORDER BY started_at, id`, 0,
		string(ProcedureRunRunning), string(ProcedureRunWaitingApproval))
}

// ListProcedureRunsByStatus returns runs in one lifecycle state, newest first.
func (s *Store) ListProcedureRunsByStatus(ctx context.Context, status ProcedureRunStatus, limit ...int) ([]ProcedureRun, error) {
	if !status.valid() {
		return nil, fmt.Errorf("%w: procedure run status %q is not supported", ErrInvalid, string(status))
	}
	query := `SELECT ` + procedureRunColumns + ` FROM procedure_runs WHERE status = ?
		ORDER BY started_at DESC, id DESC`
	return s.queryProcedureRuns(ctx, query, firstLimit(limit), string(status))
}

// UpdateProcedureRun applies the non-nil fields and returns the stored row.
// Empty ProcedureID or ScheduleID values clear the association.
func (s *Store) UpdateProcedureRun(ctx context.Context, id string, params UpdateProcedureRunParams) (*ProcedureRun, error) {
	var updated *ProcedureRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanProcedureRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureRunColumns+` FROM procedure_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Status != nil && run.Status.Terminal() && !params.Status.Terminal() {
			return fmt.Errorf("%w: procedure run %q is already terminal (status %q)", ErrConflict, id, run.Status)
		}
		if params.ProcedureID != nil {
			run.ProcedureID, err = optionalUpdateID("procedure run procedure id", *params.ProcedureID)
			if err != nil {
				return err
			}
		}
		if params.ScheduleID != nil {
			run.ScheduleID, err = optionalUpdateID("procedure run schedule id", *params.ScheduleID)
			if err != nil {
				return err
			}
		}
		if params.Trigger != nil {
			if !params.Trigger.valid() {
				return fmt.Errorf("%w: procedure run trigger %q must be %q or %q",
					ErrInvalid, string(*params.Trigger), ProcedureTriggerManual, ProcedureTriggerSchedule)
			}
			run.Trigger = *params.Trigger
		}
		statusChanged := params.Status != nil
		if params.Status != nil {
			if !params.Status.valid() {
				return fmt.Errorf("%w: procedure run status %q is not supported", ErrInvalid, string(*params.Status))
			}
			run.Status = *params.Status
		}
		if params.ErrorMsg != nil {
			run.ErrorMsg = strings.TrimSpace(*params.ErrorMsg)
		}
		if params.Warnings != nil {
			run.Warnings = append([]ProcedureRunWarning(nil), (*params.Warnings)...)
		}
		warningsJSON, err := marshalProcedureRunWarnings(run.Warnings)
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
		if _, err := tx.ExecContext(ctx, `UPDATE procedure_runs
			SET procedure_id = ?, schedule_id = ?, trigger = ?, status = ?, error_msg = ?, warnings_json = ?, finished_at = ?
			WHERE id = ?`,
			nullableID(run.ProcedureID), nullableID(run.ScheduleID), string(run.Trigger),
			string(run.Status), run.ErrorMsg, warningsJSON, finishedAt, id,
		); err != nil {
			return fmt.Errorf("store: update procedure run %q: %w", id, classifyError(err))
		}
		updated, err = scanProcedureRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureRunColumns+` FROM procedure_runs WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// AppendProcedureRunWarnings atomically appends warnings to a procedure run and
// returns the stored row. It works on terminal runs too, because a hook failure
// can be reported after the run itself finished.
func (s *Store) AppendProcedureRunWarnings(ctx context.Context, id string, warnings ...ProcedureRunWarning) (*ProcedureRun, error) {
	if len(warnings) == 0 {
		return s.GetProcedureRun(ctx, id)
	}
	var updated *ProcedureRun
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		run, err := scanProcedureRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureRunColumns+` FROM procedure_runs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		run.Warnings = append(run.Warnings, warnings...)
		warningsJSON, err := marshalProcedureRunWarnings(run.Warnings)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE procedure_runs SET warnings_json = ? WHERE id = ?`, warningsJSON, id); err != nil {
			return fmt.Errorf("store: append procedure run warnings %q: %w", id, classifyError(err))
		}
		stored, err := scanProcedureRun(tx.QueryRowContext(ctx,
			`SELECT `+procedureRunColumns+` FROM procedure_runs WHERE id = ?`, id), id)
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

// AppendProcedureRunWarning appends exactly one warning.
func (s *Store) AppendProcedureRunWarning(ctx context.Context, id string, warning ProcedureRunWarning) (*ProcedureRun, error) {
	return s.AppendProcedureRunWarnings(ctx, id, warning)
}

// AddProcedureRunWarning is a convenience wrapper around AppendProcedureRunWarnings.
func (s *Store) AddProcedureRunWarning(ctx context.Context, id string, warning ProcedureRunWarning) (*ProcedureRun, error) {
	return s.AppendProcedureRunWarnings(ctx, id, warning)
}

// FinishProcedureRun closes a procedure run with a terminal status.
func (s *Store) FinishProcedureRun(ctx context.Context, id string, params FinishProcedureRunParams) (*ProcedureRun, error) {
	if !params.Status.valid() || !params.Status.Terminal() {
		return nil, fmt.Errorf("%w: finish requires a terminal procedure run status, got %q",
			ErrInvalid, string(params.Status))
	}
	status := params.Status
	errorMsg := params.ErrorMsg
	return s.UpdateProcedureRun(ctx, id, UpdateProcedureRunParams{
		Status:   &status,
		ErrorMsg: &errorMsg,
	})
}

// DeleteProcedureRun removes a procedure run and its step runs.
func (s *Store) DeleteProcedureRun(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM procedure_runs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete procedure run %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete procedure run %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: procedure run %q: %w", id, ErrNotFound)
	}
	return nil
}

// MarkInterruptedProcedureRuns recovers procedure runs left active by a crash.
// Active procedure runs and their non-terminal steps become interrupted, and
// count is the number of procedure runs updated. Calling it again is a no-op.
func (s *Store) MarkInterruptedProcedureRuns(ctx context.Context) (int64, error) {
	var affected int64
	now := s.nowMillis()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE procedure_runs
			SET status = ?, finished_at = ?,
				error_msg = CASE WHEN length(trim(error_msg)) = 0 THEN ? ELSE error_msg END
			WHERE status IN (?, ?)`,
			string(ProcedureRunInterrupted), now, procedureRunInterruptedMessage,
			string(ProcedureRunRunning), string(ProcedureRunWaitingApproval),
		)
		if err != nil {
			return fmt.Errorf("store: mark interrupted procedure runs: %w", classifyError(err))
		}
		affected, err = result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: mark interrupted procedure runs: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE procedure_step_runs
			SET status = ?, finished_at = ?,
				error_msg = CASE WHEN length(trim(error_msg)) = 0 THEN ? ELSE error_msg END
			WHERE status IN (?, ?, ?)`,
			string(ProcedureStepInterrupted), now, procedureStepInterruptedMessage,
			string(ProcedureStepPending), string(ProcedureStepRunning), string(ProcedureStepWaitingApproval),
		); err != nil {
			return fmt.Errorf("store: mark interrupted procedure steps: %w", classifyError(err))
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

func (s *Store) queryProcedureRuns(ctx context.Context, query string, limit int, args ...any) ([]ProcedureRun, error) {
	query = strings.TrimSpace(query)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list procedure runs: %w", classifyError(err))
	}
	defer rows.Close()

	runs := make([]ProcedureRun, 0, 8)
	for rows.Next() {
		run, err := scanProcedureRun(rows, "")
		if err != nil {
			return nil, err
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list procedure runs: %w", err)
	}
	return runs, nil
}

func scanProcedureRun(row scanner, id string) (*ProcedureRun, error) {
	var (
		run                     ProcedureRun
		procedureID, scheduleID sql.NullString
		trigger, status         string
		warningsJSON            string
		startedAt               int64
		finishedAt              sql.NullInt64
	)
	if err := row.Scan(&run.ID, &procedureID, &scheduleID, &trigger, &status, &run.ErrorMsg,
		&warningsJSON, &startedAt, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: procedure run %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan procedure run: %w", err)
	}
	if procedureID.Valid {
		value := procedureID.String
		run.ProcedureID = &value
	}
	if scheduleID.Valid {
		value := scheduleID.String
		run.ScheduleID = &value
	}
	run.Trigger = ProcedureRunTrigger(trigger)
	run.Status = ProcedureRunStatus(status)
	var err error
	if run.Warnings, err = parseProcedureRunWarnings(warningsJSON); err != nil {
		return nil, err
	}
	run.StartedAt = toTime(startedAt)
	if finishedAt.Valid {
		finished := toTime(finishedAt.Int64)
		run.FinishedAt = &finished
	}
	return &run, nil
}

func marshalProcedureRunWarnings(warnings []ProcedureRunWarning) (string, error) {
	if warnings == nil {
		warnings = []ProcedureRunWarning{}
	}
	encoded, err := json.Marshal(warnings)
	if err != nil {
		return "", fmt.Errorf("%w: procedure run warnings are not encodable: %v", ErrInvalid, err)
	}
	return string(encoded), nil
}

func parseProcedureRunWarnings(raw string) ([]ProcedureRunWarning, error) {
	if strings.TrimSpace(raw) == "" {
		return []ProcedureRunWarning{}, nil
	}
	var warnings []ProcedureRunWarning
	if err := json.Unmarshal([]byte(raw), &warnings); err != nil {
		return nil, fmt.Errorf("store: stored procedure run warnings are not a JSON list: %w", err)
	}
	if warnings == nil {
		warnings = []ProcedureRunWarning{}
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
