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

// ListEnabledBackupSchedules returns the backups whose embedded schedule is active.
func (s *Store) ListEnabledBackupSchedules(ctx context.Context) ([]Backup, error) {
	backups, err := s.ListBackups(ctx)
	if err != nil {
		return nil, err
	}
	enabled := make([]Backup, 0, len(backups))
	for _, backup := range backups {
		if backup.Schedule.Active() {
			enabled = append(enabled, backup)
		}
	}
	return enabled, nil
}

// ListEnabledJobSchedules returns the jobs whose embedded schedule
// is active.
func (s *Store) ListEnabledJobSchedules(ctx context.Context) ([]Job, error) {
	jobs, err := s.ListJobs(ctx)
	if err != nil {
		return nil, err
	}
	enabled := make([]Job, 0, len(jobs))
	for _, job := range jobs {
		if job.Schedule.Active() {
			enabled = append(enabled, job)
		}
	}
	return enabled, nil
}

// UpdateBackupScheduleRunTimes persists last_run_at/next_run_at without touching
// the rest of the backup or its audit timestamps. A nil value leaves that field
// unchanged.
func (s *Store) UpdateBackupScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*Backup, error) {
	var updated *Backup
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		backup, err := scanBackup(tx.QueryRowContext(ctx,
			`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if lastRunAt != nil {
			value := *lastRunAt
			backup.Schedule.LastRunAt = &value
		}
		if nextRunAt != nil {
			value := *nextRunAt
			backup.Schedule.NextRunAt = &value
		}
		scheduleJSON, err := marshalSchedule("backup", backup.Schedule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE backups SET schedule_json = ? WHERE id = ?`, scheduleJSON, id); err != nil {
			return fmt.Errorf("store: update backup schedule %q: %w", id, classifyError(err))
		}
		stored, err := scanBackup(tx.QueryRowContext(ctx,
			`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id), id)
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

// UpdateJobScheduleRunTimes persists last_run_at/next_run_at without
// touching the rest of the job or its audit timestamps.
func (s *Store) UpdateJobScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*Job, error) {
	var updated *Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		job, err := scanJob(tx.QueryRowContext(ctx,
			`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if lastRunAt != nil {
			value := *lastRunAt
			job.Schedule.LastRunAt = &value
		}
		if nextRunAt != nil {
			value := *nextRunAt
			job.Schedule.NextRunAt = &value
		}
		scheduleJSON, err := marshalSchedule("job", job.Schedule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET schedule_json = ? WHERE id = ?`, scheduleJSON, id); err != nil {
			return fmt.Errorf("store: update job schedule %q: %w", id, classifyError(err))
		}
		stored, err := scanJob(tx.QueryRowContext(ctx,
			`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id), id)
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
