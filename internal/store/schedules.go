package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduleParser accepts the same 5-field cron dialect as the scheduler and the
// API: no seconds, no descriptors and no CRON_TZ prefix.
var scheduleParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// normalizeSchedule validates an embedded schedule and fills its defaults. A
// schedule that is neither enabled nor carries a cron expression is stored as
// an inactive placeholder and is not validated further.
func normalizeSchedule(kind string, schedule Schedule) (Schedule, error) {
	schedule.CronExpr = strings.TrimSpace(schedule.CronExpr)
	schedule.Timezone = strings.TrimSpace(schedule.Timezone)
	if !schedule.Enabled && schedule.CronExpr == "" {
		return schedule, nil
	}
	if schedule.CronExpr == "" {
		return Schedule{}, fmt.Errorf("%w: %s schedule cron_expr must not be empty", ErrInvalid, kind)
	}
	if strings.HasPrefix(strings.ToUpper(schedule.CronExpr), "CRON_TZ=") {
		return Schedule{}, fmt.Errorf("%w: %s schedule cron_expr must not contain CRON_TZ; use timezone", ErrInvalid, kind)
	}
	if _, err := scheduleParser.Parse(schedule.CronExpr); err != nil {
		return Schedule{}, fmt.Errorf("%w: %s schedule cron_expr %q must be a valid 5-field cron expression: %v",
			ErrInvalid, kind, schedule.CronExpr, err)
	}
	if schedule.Timezone == "" {
		schedule.Timezone = "UTC"
	}
	loc, err := time.LoadLocation(schedule.Timezone)
	if err != nil {
		return Schedule{}, fmt.Errorf("%w: %s schedule timezone %q is not a valid IANA timezone", ErrInvalid, kind, schedule.Timezone)
	}
	schedule.Timezone = loc.String()
	if schedule.OverlapPolicy == "" {
		schedule.OverlapPolicy = ScheduleOverlapSkip
	}
	if !schedule.OverlapPolicy.valid() {
		return Schedule{}, fmt.Errorf("%w: %s schedule overlap_policy %q must be %q or %q",
			ErrInvalid, kind, string(schedule.OverlapPolicy), ScheduleOverlapSkip, ScheduleOverlapQueue)
	}
	return schedule, nil
}

func marshalSchedule(kind string, schedule Schedule) (string, error) {
	normalized, err := normalizeSchedule(kind, schedule)
	if err != nil {
		return "", err
	}
	if !normalized.Enabled && normalized.CronExpr == "" && normalized.Timezone == "" &&
		normalized.OverlapPolicy == "" && normalized.LastRunAt == nil && normalized.NextRunAt == nil {
		return "{}", nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("%w: %s schedule is not encodable: %v", ErrInvalid, kind, err)
	}
	return string(encoded), nil
}

func parseSchedule(kind, raw string) (Schedule, error) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "{}" {
		return Schedule{}, nil
	}
	var schedule Schedule
	if err := json.Unmarshal([]byte(raw), &schedule); err != nil {
		return Schedule{}, fmt.Errorf("store: stored %s schedule is not a JSON object: %w", kind, err)
	}
	return schedule, nil
}

// ListEnabledPlanSchedules returns the plans whose embedded schedule is active.
func (s *Store) ListEnabledPlanSchedules(ctx context.Context) ([]Plan, error) {
	plans, err := s.ListPlans(ctx)
	if err != nil {
		return nil, err
	}
	enabled := make([]Plan, 0, len(plans))
	for _, plan := range plans {
		if plan.Schedule.Active() {
			enabled = append(enabled, plan)
		}
	}
	return enabled, nil
}

// ListEnabledProcedureSchedules returns the procedures whose embedded schedule
// is active.
func (s *Store) ListEnabledProcedureSchedules(ctx context.Context) ([]Procedure, error) {
	procedures, err := s.ListProcedures(ctx)
	if err != nil {
		return nil, err
	}
	enabled := make([]Procedure, 0, len(procedures))
	for _, procedure := range procedures {
		if procedure.Schedule.Active() {
			enabled = append(enabled, procedure)
		}
	}
	return enabled, nil
}

// UpdatePlanScheduleRunTimes persists last_run_at/next_run_at without touching
// the rest of the plan or its audit timestamps. A nil value leaves that field
// unchanged.
func (s *Store) UpdatePlanScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*Plan, error) {
	var updated *Plan
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		plan, err := scanPlan(tx.QueryRowContext(ctx,
			`SELECT `+planColumns+` FROM plans WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if lastRunAt != nil {
			value := *lastRunAt
			plan.Schedule.LastRunAt = &value
		}
		if nextRunAt != nil {
			value := *nextRunAt
			plan.Schedule.NextRunAt = &value
		}
		scheduleJSON, err := marshalSchedule("plan", plan.Schedule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE plans SET schedule_json = ? WHERE id = ?`, scheduleJSON, id); err != nil {
			return fmt.Errorf("store: update plan schedule %q: %w", id, classifyError(err))
		}
		stored, err := scanPlan(tx.QueryRowContext(ctx,
			`SELECT `+planColumns+` FROM plans WHERE id = ?`, id), id)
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

// UpdateProcedureScheduleRunTimes persists last_run_at/next_run_at without
// touching the rest of the procedure or its audit timestamps.
func (s *Store) UpdateProcedureScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*Procedure, error) {
	var updated *Procedure
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		procedure, err := scanProcedure(tx.QueryRowContext(ctx,
			`SELECT `+procedureColumns+` FROM procedures WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if lastRunAt != nil {
			value := *lastRunAt
			procedure.Schedule.LastRunAt = &value
		}
		if nextRunAt != nil {
			value := *nextRunAt
			procedure.Schedule.NextRunAt = &value
		}
		scheduleJSON, err := marshalSchedule("procedure", procedure.Schedule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE procedures SET schedule_json = ? WHERE id = ?`, scheduleJSON, id); err != nil {
			return fmt.Errorf("store: update procedure schedule %q: %w", id, classifyError(err))
		}
		stored, err := scanProcedure(tx.QueryRowContext(ctx,
			`SELECT `+procedureColumns+` FROM procedures WHERE id = ?`, id), id)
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
