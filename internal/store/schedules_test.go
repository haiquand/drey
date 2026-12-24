package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackupEmbeddedScheduleCRUDAndValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "schedule-repo")

	next := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	backup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "nightly", RepoID: repository.ID,
		Sources:  []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "0 2 * * *", NextRunAt: &next},
	})
	if err != nil {
		t.Fatalf("CreateBackup(schedule) error = %v", err)
	}
	if !backup.Schedule.Enabled {
		t.Fatal("schedule Enabled = false, want true")
	}
	if backup.Schedule.Timezone != "UTC" || backup.Schedule.OverlapPolicy != ScheduleOverlapSkip {
		t.Fatalf("schedule defaults = %+v, want UTC/skip", backup.Schedule)
	}
	if backup.Schedule.NextRunAt == nil || !backup.Schedule.NextRunAt.Equal(next) {
		t.Fatalf("NextRunAt = %v, want %v", backup.Schedule.NextRunAt, next)
	}

	enabled, err := s.ListEnabledBackupSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != backup.ID {
		t.Fatalf("ListEnabledBackupSchedules() = %+v, %v", enabled, err)
	}

	renamed := "nightly-v2"
	cron := "30 1 * * *"
	tz := "America/New_York"
	overlap := ScheduleOverlapQueue
	last := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	schedule := Schedule{Enabled: true, CronExpr: cron, Timezone: tz, OverlapPolicy: overlap, LastRunAt: &last}
	updated, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{Name: &renamed, Schedule: &schedule})
	if err != nil {
		t.Fatalf("UpdateBackup(schedule) error = %v", err)
	}
	if updated.Name != renamed || updated.Schedule.CronExpr != cron || updated.Schedule.Timezone != tz ||
		updated.Schedule.OverlapPolicy != overlap || updated.Schedule.LastRunAt == nil {
		t.Fatalf("updated backup schedule = %+v", updated.Schedule)
	}

	if _, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bad-policy", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "* * * * *", OverlapPolicy: "parallel"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateBackup(bad overlap) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bad-cron", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "not a cron"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateBackup(bad cron) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bad-tz", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "0 2 * * *", Timezone: "Mars/Olympus"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateBackup(bad timezone) error = %v, want ErrInvalid", err)
	}
}

func TestJobEmbeddedScheduleAndRunTimes(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "scheduled")

	enabled, err := s.ListEnabledJobSchedules(ctx)
	if err != nil || len(enabled) != 0 {
		t.Fatalf("ListEnabledJobSchedules(initial) = %+v, %v", enabled, err)
	}

	scheduled := createTestSchedule(t, s, job, "nightly")
	if !scheduled.Schedule.Enabled || scheduled.Schedule.CronExpr != "0 2 * * *" {
		t.Fatalf("job schedule = %+v", scheduled.Schedule)
	}
	enabled, err = s.ListEnabledJobSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != job.ID {
		t.Fatalf("ListEnabledJobSchedules() = %+v, %v", enabled, err)
	}

	last := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	next := time.Date(2026, 5, 7, 7, 8, 9, 0, time.UTC)
	updated, err := s.UpdateJobScheduleRunTimes(ctx, job.ID, &last, &next)
	if err != nil {
		t.Fatalf("UpdateJobScheduleRunTimes() error = %v", err)
	}
	if updated.Schedule.LastRunAt == nil || !updated.Schedule.LastRunAt.Equal(last) {
		t.Fatalf("last_run_at = %v, want %v", updated.Schedule.LastRunAt, last)
	}
	if updated.Schedule.NextRunAt == nil || !updated.Schedule.NextRunAt.Equal(next) {
		t.Fatalf("next_run_at = %v, want %v", updated.Schedule.NextRunAt, next)
	}
	if updated.UpdatedAt != scheduled.UpdatedAt {
		t.Fatalf("schedule timestamp update changed UpdatedAt: %v != %v", updated.UpdatedAt, scheduled.UpdatedAt)
	}

	// Disabling removes the job from the scheduler scan.
	disabled := Schedule{Enabled: false, CronExpr: "0 2 * * *", Timezone: "UTC", OverlapPolicy: ScheduleOverlapSkip}
	if _, err := s.UpdateJob(ctx, job.ID, UpdateJobParams{Schedule: &disabled}); err != nil {
		t.Fatalf("UpdateJob(disable) error = %v", err)
	}
	enabled, err = s.ListEnabledJobSchedules(ctx)
	if err != nil || len(enabled) != 0 {
		t.Fatalf("ListEnabledJobSchedules(disabled) = %+v, %v", enabled, err)
	}

	// An empty embedded schedule is accepted and clears the trigger.
	if _, err := s.UpdateJob(ctx, job.ID, UpdateJobParams{Schedule: &Schedule{}}); err != nil {
		t.Fatalf("UpdateJob(clear) error = %v", err)
	}
	cleared, err := s.GetJob(ctx, job.ID)
	if err != nil || cleared.Schedule.Enabled || cleared.Schedule.CronExpr != "" {
		t.Fatalf("cleared schedule = %+v, %v", cleared, err)
	}
}

func TestJobRunWarningsAppendAndRead(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	job := createTestJob(t, s, "warnings")
	run, err := s.CreateJobRun(ctx, CreateJobRunParams{JobID: &job.ID})
	if err != nil {
		t.Fatalf("CreateJobRun() error = %v", err)
	}
	if run.Warnings == nil || len(run.Warnings) != 0 {
		t.Fatalf("initial warnings = %v, want empty non-nil list", run.Warnings)
	}

	at := time.Date(2026, 6, 1, 2, 3, 4, 0, time.UTC)
	updated, err := s.AppendJobRunWarnings(ctx, run.ID, JobRunWarning{
		HookID: "hook-1", HookName: "notify", Trigger: "on_success",
		StatusCode: 500, Message: "hook returned 500", At: at,
	})
	if err != nil {
		t.Fatalf("AppendJobRunWarnings() error = %v", err)
	}
	if len(updated.Warnings) != 1 || updated.Warnings[0].HookID != "hook-1" ||
		updated.Warnings[0].Message != "hook returned 500" || !updated.Warnings[0].At.Equal(at) {
		t.Fatalf("warnings = %+v", updated.Warnings)
	}
	if _, err := s.AddJobRunWarning(ctx, run.ID, JobRunWarning{Message: "second"}); err != nil {
		t.Fatalf("AddJobRunWarning() error = %v", err)
	}
	stored, err := s.GetJobRun(ctx, run.ID)
	if err != nil || len(stored.Warnings) != 2 || stored.Warnings[1].Message != "second" {
		t.Fatalf("GetJobRun() warnings = %+v, %v", stored, err)
	}

	// Warnings can be attached after the run finished.
	if _, err := s.FinishJobRun(ctx, run.ID, FinishJobRunParams{Status: JobRunCompleted}); err != nil {
		t.Fatalf("FinishJobRun() error = %v", err)
	}
	if _, err := s.AppendJobRunWarnings(ctx, run.ID, JobRunWarning{Message: "late hook failure"}); err != nil {
		t.Fatalf("AppendJobRunWarnings(terminal) error = %v", err)
	}
	stored, _ = s.GetJobRun(ctx, run.ID)
	if len(stored.Warnings) != 3 {
		t.Fatalf("terminal warnings = %+v, want 3", stored.Warnings)
	}
}
