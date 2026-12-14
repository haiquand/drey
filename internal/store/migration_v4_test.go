package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrationV4EmbeddsSchedulesAndKeepsRuns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v3.db")

	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	applyMigrationForTest(t, raw, migrations[0])
	applyMigrationForTest(t, raw, migrations[1])
	applyMigrationForTest(t, raw, migrations[2])

	if _, err := raw.ExecContext(ctx, `INSERT INTO repositories
		(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		VALUES ('repo-v3', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy repository error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO plans (id, name, repo_id, created_at, updated_at)
		VALUES ('plan-v3', 'legacy-plan', 'repo-v3', 1, 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy plan error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO procedures
		(id, name, mode, definition_json, hooks_json, managed_by, created_at, updated_at)
		VALUES ('proc-v3', 'legacy-procedure', 'graph', '{"steps":[]}', '{}', 'ui', 1, 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy procedure error = %v", err)
	}

	lastRun := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	nextRun := lastRun.Add(24 * time.Hour)
	if _, err := raw.ExecContext(ctx, `INSERT INTO schedules
		(id, name, procedure_id, cron_expr, timezone, overlap_policy, enabled, last_run_at, next_run_at, created_at, updated_at)
		VALUES ('sched-v3', 'legacy-schedule', 'proc-v3', '0 3 * * *', 'Europe/Berlin', 'queue', 1, ?, ?, 1, 1)`,
		lastRun.UnixMilli(), nextRun.UnixMilli()); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy schedule error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO procedure_runs
		(id, procedure_id, schedule_id, trigger, status, error_msg, started_at, finished_at)
		VALUES ('prun-v3', 'proc-v3', 'sched-v3', 'schedule', 'completed', '', 10, 20)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy procedure run error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO procedure_step_runs
		(id, procedure_run_id, step_id, action, status, attempt, output_json)
		VALUES ('pstep-v3', 'prun-v3', 'backup', 'backup', 'completed', 1, '{}')`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert legacy procedure step run error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v3 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != 4 {
		t.Fatalf("SchemaVersion() = %d, %v, want 4", version, err)
	}
	procedure, err := s.GetProcedure(ctx, "proc-v3")
	if err != nil {
		t.Fatalf("GetProcedure() error = %v", err)
	}
	schedule := procedure.Schedule
	if !schedule.Enabled || schedule.CronExpr != "0 3 * * *" || schedule.Timezone != "Europe/Berlin" ||
		schedule.OverlapPolicy != ScheduleOverlapQueue {
		t.Fatalf("migrated schedule = %+v", schedule)
	}
	if schedule.LastRunAt == nil || !schedule.LastRunAt.Equal(lastRun) {
		t.Fatalf("migrated last_run_at = %v, want %v", schedule.LastRunAt, lastRun)
	}
	if schedule.NextRunAt == nil || !schedule.NextRunAt.Equal(nextRun) {
		t.Fatalf("migrated next_run_at = %v, want %v", schedule.NextRunAt, nextRun)
	}

	var schedulesTable int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schedules'`).Scan(&schedulesTable); err != nil {
		t.Fatalf("count schedules table error = %v", err)
	}
	if schedulesTable != 0 {
		t.Fatal("schedules table still exists after migration v4")
	}

	run, err := s.GetProcedureRun(ctx, "prun-v3")
	if err != nil {
		t.Fatalf("GetProcedureRun() error = %v", err)
	}
	if run.ScheduleID == nil || *run.ScheduleID != "sched-v3" {
		t.Fatalf("historical schedule id = %v, want sched-v3", run.ScheduleID)
	}
	if run.Warnings == nil || len(run.Warnings) != 0 {
		t.Fatalf("migrated warnings = %v, want empty list", run.Warnings)
	}
	step, err := s.GetProcedureStepRun(ctx, "pstep-v3")
	if err != nil {
		t.Fatalf("GetProcedureStepRun() error = %v", err)
	}
	if step.ProcedureRunID != "prun-v3" || step.Status != ProcedureStepCompleted {
		t.Fatalf("migrated step = %+v", step)
	}

	// The legacy procedure is still schedulable through the embedded schedule.
	enabled, err := s.ListEnabledProcedureSchedules(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].ID != "proc-v3" {
		t.Fatalf("ListEnabledProcedureSchedules() = %+v, %v", enabled, err)
	}
}
