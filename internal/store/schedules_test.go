package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPlanEmbeddedScheduleCRUDAndValidation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "schedule-repo")

	next := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	plan, err := s.CreatePlan(ctx, CreatePlanParams{
		Name: "nightly", RepoID: repository.ID,
		Sources:  []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "0 2 * * *", NextRunAt: &next},
	})
	if err != nil {
		t.Fatalf("CreatePlan(schedule) error = %v", err)
	}
	if !plan.Schedule.Enabled {
		t.Fatal("schedule Enabled = false, want true")
	}
	if plan.Schedule.Timezone != "UTC" || plan.Schedule.OverlapPolicy != ScheduleOverlapSkip {
		t.Fatalf("schedule defaults = %+v, want UTC/skip", plan.Schedule)
	}
	if plan.Schedule.NextRunAt == nil || !plan.Schedule.NextRunAt.Equal(next) {
		t.Fatalf("NextRunAt = %v, want %v", plan.Schedule.NextRunAt, next)
	}

	enabled, err := s.ListEnabledPlanSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != plan.ID {
		t.Fatalf("ListEnabledPlanSchedules() = %+v, %v", enabled, err)
	}

	renamed := "nightly-v2"
	cron := "30 1 * * *"
	tz := "America/New_York"
	overlap := ScheduleOverlapQueue
	last := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	schedule := Schedule{Enabled: true, CronExpr: cron, Timezone: tz, OverlapPolicy: overlap, LastRunAt: &last}
	updated, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{Name: &renamed, Schedule: &schedule})
	if err != nil {
		t.Fatalf("UpdatePlan(schedule) error = %v", err)
	}
	if updated.Name != renamed || updated.Schedule.CronExpr != cron || updated.Schedule.Timezone != tz ||
		updated.Schedule.OverlapPolicy != overlap || updated.Schedule.LastRunAt == nil {
		t.Fatalf("updated plan schedule = %+v", updated.Schedule)
	}

	if _, err := s.CreatePlan(ctx, CreatePlanParams{
		Name: "bad-policy", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "* * * * *", OverlapPolicy: "parallel"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreatePlan(bad overlap) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreatePlan(ctx, CreatePlanParams{
		Name: "bad-cron", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "not a cron"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreatePlan(bad cron) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreatePlan(ctx, CreatePlanParams{
		Name: "bad-tz", RepoID: repository.ID, Sources: []string{"/data"},
		Schedule: &Schedule{Enabled: true, CronExpr: "0 2 * * *", Timezone: "Mars/Olympus"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreatePlan(bad timezone) error = %v, want ErrInvalid", err)
	}
}

func TestProcedureEmbeddedScheduleAndRunTimes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "scheduled")

	enabled, err := s.ListEnabledProcedureSchedules(ctx)
	if err != nil || len(enabled) != 0 {
		t.Fatalf("ListEnabledProcedureSchedules(initial) = %+v, %v", enabled, err)
	}

	scheduled := createTestSchedule(t, s, procedure, "nightly")
	if !scheduled.Schedule.Enabled || scheduled.Schedule.CronExpr != "0 2 * * *" {
		t.Fatalf("procedure schedule = %+v", scheduled.Schedule)
	}
	enabled, err = s.ListEnabledProcedureSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != procedure.ID {
		t.Fatalf("ListEnabledProcedureSchedules() = %+v, %v", enabled, err)
	}

	last := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	next := time.Date(2026, 5, 7, 7, 8, 9, 0, time.UTC)
	updated, err := s.UpdateProcedureScheduleRunTimes(ctx, procedure.ID, &last, &next)
	if err != nil {
		t.Fatalf("UpdateProcedureScheduleRunTimes() error = %v", err)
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

	// Disabling removes the procedure from the scheduler scan.
	disabled := Schedule{Enabled: false, CronExpr: "0 2 * * *", Timezone: "UTC", OverlapPolicy: ScheduleOverlapSkip}
	if _, err := s.UpdateProcedure(ctx, procedure.ID, UpdateProcedureParams{Schedule: &disabled}); err != nil {
		t.Fatalf("UpdateProcedure(disable) error = %v", err)
	}
	enabled, err = s.ListEnabledProcedureSchedules(ctx)
	if err != nil || len(enabled) != 0 {
		t.Fatalf("ListEnabledProcedureSchedules(disabled) = %+v, %v", enabled, err)
	}

	// An empty embedded schedule is accepted and clears the trigger.
	if _, err := s.UpdateProcedure(ctx, procedure.ID, UpdateProcedureParams{Schedule: &Schedule{}}); err != nil {
		t.Fatalf("UpdateProcedure(clear) error = %v", err)
	}
	cleared, err := s.GetProcedure(ctx, procedure.ID)
	if err != nil || cleared.Schedule.Enabled || cleared.Schedule.CronExpr != "" {
		t.Fatalf("cleared schedule = %+v, %v", cleared, err)
	}
}

func TestProcedureRunWarningsAppendAndRead(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "warnings")
	run, err := s.CreateProcedureRun(ctx, CreateProcedureRunParams{ProcedureID: &procedure.ID})
	if err != nil {
		t.Fatalf("CreateProcedureRun() error = %v", err)
	}
	if run.Warnings == nil || len(run.Warnings) != 0 {
		t.Fatalf("initial warnings = %v, want empty non-nil list", run.Warnings)
	}

	at := time.Date(2026, 6, 1, 2, 3, 4, 0, time.UTC)
	updated, err := s.AppendProcedureRunWarnings(ctx, run.ID, ProcedureRunWarning{
		HookID: "hook-1", HookName: "notify", Trigger: "on_success",
		StatusCode: 500, Message: "hook returned 500", At: at,
	})
	if err != nil {
		t.Fatalf("AppendProcedureRunWarnings() error = %v", err)
	}
	if len(updated.Warnings) != 1 || updated.Warnings[0].HookID != "hook-1" ||
		updated.Warnings[0].Message != "hook returned 500" || !updated.Warnings[0].At.Equal(at) {
		t.Fatalf("warnings = %+v", updated.Warnings)
	}
	if _, err := s.AddProcedureRunWarning(ctx, run.ID, ProcedureRunWarning{Message: "second"}); err != nil {
		t.Fatalf("AddProcedureRunWarning() error = %v", err)
	}
	stored, err := s.GetProcedureRun(ctx, run.ID)
	if err != nil || len(stored.Warnings) != 2 || stored.Warnings[1].Message != "second" {
		t.Fatalf("GetProcedureRun() warnings = %+v, %v", stored, err)
	}

	// Warnings can be attached after the run finished.
	if _, err := s.FinishProcedureRun(ctx, run.ID, FinishProcedureRunParams{Status: ProcedureRunCompleted}); err != nil {
		t.Fatalf("FinishProcedureRun() error = %v", err)
	}
	if _, err := s.AppendProcedureRunWarnings(ctx, run.ID, ProcedureRunWarning{Message: "late hook failure"}); err != nil {
		t.Fatalf("AppendProcedureRunWarnings(terminal) error = %v", err)
	}
	stored, _ = s.GetProcedureRun(ctx, run.ID)
	if len(stored.Warnings) != 3 {
		t.Fatalf("terminal warnings = %+v, want 3", stored.Warnings)
	}
}
