package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestScheduleCRUDAndValidation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "scheduled")

	next := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	schedule, err := s.CreateSchedule(ctx, CreateScheduleParams{
		Name:        "nightly",
		ProcedureID: procedure.ID,
		CronExpr:    "0 2 * * *",
		NextRunAt:   &next,
	})
	if err != nil {
		t.Fatalf("CreateSchedule() error = %v", err)
	}
	if schedule.Timezone != "UTC" || schedule.OverlapPolicy != ScheduleOverlapSkip {
		t.Fatalf("schedule defaults = %+v, want UTC/skip", schedule)
	}
	if schedule.Enabled {
		t.Fatal("Enabled = true, want the zero-value false")
	}
	if schedule.NextRunAt == nil || !schedule.NextRunAt.Equal(next) {
		t.Fatalf("NextRunAt = %v, want %v", schedule.NextRunAt, next)
	}

	second := createTestSchedule(t, s, procedure, "weekly")
	if !second.Enabled {
		t.Fatal("createTestSchedule should persist Enabled=true")
	}
	byName, err := s.GetScheduleByName(ctx, "  nightly ")
	if err != nil || byName.ID != schedule.ID {
		t.Fatalf("GetScheduleByName() = %+v, %v", byName, err)
	}
	list, err := s.ListSchedules(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "nightly" || list[1].Name != "weekly" {
		t.Fatalf("ListSchedules() = %+v, %v", list, err)
	}
	enabled, err := s.ListEnabledSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != second.ID {
		t.Fatalf("ListEnabledSchedules() = %+v, %v", enabled, err)
	}
	byProcedure, err := s.ListSchedulesByProcedure(ctx, procedure.ID)
	if err != nil || len(byProcedure) != 2 {
		t.Fatalf("ListSchedulesByProcedure() = %+v, %v", byProcedure, err)
	}

	renamed := "nightly-v2"
	cron := "30 1 * * *"
	tz := "America/New_York"
	overlap := ScheduleOverlapQueue
	enabledValue := true
	last := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	updated, err := s.UpdateSchedule(ctx, schedule.ID, UpdateScheduleParams{
		Name:          &renamed,
		CronExpr:      &cron,
		Timezone:      &tz,
		OverlapPolicy: &overlap,
		Enabled:       &enabledValue,
		LastRunAt:     &last,
	})
	if err != nil {
		t.Fatalf("UpdateSchedule() error = %v", err)
	}
	if updated.Name != renamed || updated.CronExpr != cron || updated.Timezone != tz ||
		updated.OverlapPolicy != overlap || !updated.Enabled || updated.LastRunAt == nil {
		t.Fatalf("updated schedule = %+v", updated)
	}

	if _, err := s.CreateSchedule(ctx, CreateScheduleParams{
		Name: "bad-policy", ProcedureID: procedure.ID, CronExpr: "* * * * *",
		OverlapPolicy: "parallel",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateSchedule(bad overlap) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateSchedule(ctx, CreateScheduleParams{
		Name: renamed, ProcedureID: procedure.ID, CronExpr: "* * * * *",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSchedule(duplicate) error = %v, want ErrConflict", err)
	}
	if _, err := s.CreateSchedule(ctx, CreateScheduleParams{
		Name: "dangling", ProcedureID: "missing-procedure", CronExpr: "* * * * *",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSchedule(dangling procedure) error = %v, want ErrConflict", err)
	}

	if err := s.DeleteSchedule(ctx, schedule.ID); err != nil {
		t.Fatalf("DeleteSchedule() error = %v", err)
	}
	if _, err := s.GetSchedule(ctx, schedule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSchedule(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteSchedule(ctx, schedule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteSchedule(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestDeletingProcedureCascadesSchedules(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	procedure := createTestProcedure(t, s, "cascade")
	schedule := createTestSchedule(t, s, procedure, "cascade-schedule")

	if err := s.DeleteProcedure(ctx, procedure.ID); err != nil {
		t.Fatalf("DeleteProcedure() error = %v", err)
	}
	if _, err := s.GetSchedule(ctx, schedule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSchedule() after procedure cascade error = %v, want ErrNotFound", err)
	}
}
