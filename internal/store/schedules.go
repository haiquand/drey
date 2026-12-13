package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const scheduleColumns = `id, name, procedure_id, cron_expr, timezone, overlap_policy, enabled, last_run_at, next_run_at, created_at, updated_at`

// CreateSchedule inserts a schedule for a procedure. Timezone defaults to UTC
// and the overlap policy defaults to skip.
func (s *Store) CreateSchedule(ctx context.Context, params CreateScheduleParams) (*Schedule, error) {
	name, err := validateName("schedule", params.Name)
	if err != nil {
		return nil, err
	}
	procedureID, err := validateText("schedule procedure id", params.ProcedureID)
	if err != nil {
		return nil, err
	}
	cronExpr, err := validateText("schedule cron expression", params.CronExpr)
	if err != nil {
		return nil, err
	}
	timezone := strings.TrimSpace(params.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	overlap := params.OverlapPolicy
	if overlap == "" {
		overlap = ScheduleOverlapSkip
	}
	if !overlap.valid() {
		return nil, fmt.Errorf("%w: schedule overlap policy %q must be %q or %q",
			ErrInvalid, string(overlap), ScheduleOverlapSkip, ScheduleOverlapQueue)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO schedules (`+scheduleColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, procedureID, cronExpr, timezone, string(overlap), boolInt(params.Enabled),
		timePtrMillis(params.LastRunAt), timePtrMillis(params.NextRunAt), now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create schedule %q: %w", name, classifyError(err))
	}
	return s.GetSchedule(ctx, id)
}

// GetSchedule loads a schedule by id.
func (s *Store) GetSchedule(ctx context.Context, id string) (*Schedule, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM schedules WHERE id = ?`, id)
	return scanSchedule(row, id)
}

// GetScheduleByName loads a schedule by its unique name.
func (s *Store) GetScheduleByName(ctx context.Context, name string) (*Schedule, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM schedules WHERE name = ?`, trimmed)
	return scanSchedule(row, trimmed)
}

// ListSchedules returns every schedule ordered by name.
func (s *Store) ListSchedules(ctx context.Context) ([]Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleColumns+` FROM schedules ORDER BY name`)
}

// ListSchedulesByProcedure returns the schedules of one procedure ordered by name.
func (s *Store) ListSchedulesByProcedure(ctx context.Context, procedureID string) ([]Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleColumns+` FROM schedules
		WHERE procedure_id = ? ORDER BY name`, strings.TrimSpace(procedureID))
}

// ListEnabledSchedules returns enabled schedules ordered by their next run.
func (s *Store) ListEnabledSchedules(ctx context.Context) ([]Schedule, error) {
	return s.querySchedules(ctx, `SELECT `+scheduleColumns+` FROM schedules
		WHERE enabled = 1 ORDER BY next_run_at, name`)
}

// UpdateSchedule applies the non-nil fields and returns the stored row.
func (s *Store) UpdateSchedule(ctx context.Context, id string, params UpdateScheduleParams) (*Schedule, error) {
	var updated *Schedule
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		schedule, err := scanSchedule(tx.QueryRowContext(ctx,
			`SELECT `+scheduleColumns+` FROM schedules WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if schedule.Name, err = validateName("schedule", *params.Name); err != nil {
				return err
			}
		}
		if params.ProcedureID != nil {
			if schedule.ProcedureID, err = validateText("schedule procedure id", *params.ProcedureID); err != nil {
				return err
			}
		}
		if params.CronExpr != nil {
			if schedule.CronExpr, err = validateText("schedule cron expression", *params.CronExpr); err != nil {
				return err
			}
		}
		if params.Timezone != nil {
			schedule.Timezone = strings.TrimSpace(*params.Timezone)
			if schedule.Timezone == "" {
				schedule.Timezone = "UTC"
			}
		}
		if params.OverlapPolicy != nil {
			if !params.OverlapPolicy.valid() {
				return fmt.Errorf("%w: schedule overlap policy %q must be %q or %q",
					ErrInvalid, string(*params.OverlapPolicy), ScheduleOverlapSkip, ScheduleOverlapQueue)
			}
			schedule.OverlapPolicy = *params.OverlapPolicy
		}
		if params.Enabled != nil {
			schedule.Enabled = *params.Enabled
		}
		if params.LastRunAt != nil {
			value := *params.LastRunAt
			schedule.LastRunAt = &value
		}
		if params.NextRunAt != nil {
			value := *params.NextRunAt
			schedule.NextRunAt = &value
		}
		schedule.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE schedules
			SET name = ?, procedure_id = ?, cron_expr = ?, timezone = ?, overlap_policy = ?,
				enabled = ?, last_run_at = ?, next_run_at = ?, updated_at = ?
			WHERE id = ?`,
			schedule.Name, schedule.ProcedureID, schedule.CronExpr, schedule.Timezone,
			string(schedule.OverlapPolicy), boolInt(schedule.Enabled),
			timePtrMillis(schedule.LastRunAt), timePtrMillis(schedule.NextRunAt),
			toMillis(schedule.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update schedule %q: %w", id, classifyError(err))
		}
		updated, err = scanSchedule(tx.QueryRowContext(ctx,
			`SELECT `+scheduleColumns+` FROM schedules WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteSchedule removes a schedule. Its procedure runs are kept and lose the
// schedule association.
func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM schedules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete schedule %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete schedule %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: schedule %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) querySchedules(ctx context.Context, query string, args ...any) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list schedules: %w", classifyError(err))
	}
	defer rows.Close()

	schedules := make([]Schedule, 0, 8)
	for rows.Next() {
		schedule, err := scanSchedule(rows, "")
		if err != nil {
			return nil, err
		}
		schedules = append(schedules, *schedule)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list schedules: %w", err)
	}
	return schedules, nil
}

func scanSchedule(row scanner, id string) (*Schedule, error) {
	var (
		schedule             Schedule
		overlap              string
		enabled              int
		lastRunAt, nextRunAt sql.NullInt64
		createdAt, updated   int64
	)
	if err := row.Scan(&schedule.ID, &schedule.Name, &schedule.ProcedureID,
		&schedule.CronExpr, &schedule.Timezone, &overlap, &enabled,
		&lastRunAt, &nextRunAt, &createdAt, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: schedule %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan schedule: %w", err)
	}
	schedule.OverlapPolicy = ScheduleOverlapPolicy(overlap)
	schedule.Enabled = enabled != 0
	if lastRunAt.Valid {
		value := toTime(lastRunAt.Int64)
		schedule.LastRunAt = &value
	}
	if nextRunAt.Valid {
		value := toTime(nextRunAt.Int64)
		schedule.NextRunAt = &value
	}
	schedule.CreatedAt = toTime(createdAt)
	schedule.UpdatedAt = toTime(updated)
	return &schedule, nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
