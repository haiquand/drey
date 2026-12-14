package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// TestMigrationV5RenamesSchemaAndPreservesRows builds a real v4 database with
// every affected table populated, applies migration v5 through Open, and checks
// both the data and the foreign-key semantics.
func TestMigrationV5RenamesSchemaAndPreservesRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v4.db")

	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 4; i++ {
		applyMigrationForTest(t, raw, migrations[i])
	}

	seedV4Data(t, raw)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v4 database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v4 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != 5 {
		t.Fatalf("SchemaVersion() = %d, %v, want 5", version, err)
	}

	// Old tables and indexes must be gone; the new names must exist.
	for _, oldTable := range []string{"plans", "procedures", "procedure_runs", "procedure_step_runs"} {
		var count int
		if err := s.db.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, oldTable).Scan(&count); err != nil {
			t.Fatalf("count old table %q error = %v", oldTable, err)
		}
		if count != 0 {
			t.Fatalf("old table %q still exists after migration v5", oldTable)
		}
	}
	for _, newTable := range []string{"backups", "jobs", "job_runs", "job_step_runs", "legacy_schedules"} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, newTable).Scan(&name); err != nil {
			t.Fatalf("new table %q missing: %v", newTable, err)
		}
	}

	for _, want := range []string{
		"idx_backups_repo_id",
		"idx_runs_backup_id",
		"idx_job_runs_status",
		"idx_job_runs_job_id",
		"idx_job_runs_schedule_id",
		"idx_job_step_runs_status",
		"idx_job_step_runs_run_id",
	} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, want).Scan(&name); err != nil {
			t.Fatalf("index %q missing: %v", want, err)
		}
	}
	for _, oldIndex := range []string{
		"idx_plans_repo_id",
		"idx_runs_plan_id",
		"idx_procedure_runs_status",
		"idx_procedure_runs_procedure_id",
		"idx_procedure_runs_schedule_id",
		"idx_procedure_step_runs_status",
		"idx_procedure_step_runs_run_id",
	} {
		var count int
		if err := s.db.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, oldIndex).Scan(&count); err != nil {
			t.Fatalf("count old index %q error = %v", oldIndex, err)
		}
		if count != 0 {
			t.Fatalf("old index %q still exists after migration v5", oldIndex)
		}
	}

	// Every pre-existing row must be readable through the new model.
	backup, err := s.GetBackup(ctx, "plan-v4")
	if err != nil {
		t.Fatalf("GetBackup(legacy) error = %v", err)
	}
	if backup.Name != "legacy-plan" || backup.RepoID != "repo-v4" ||
		len(backup.Sources) != 1 || backup.Sources[0] != "/srv/data" {
		t.Fatalf("migrated backup = %+v", backup)
	}
	if !backup.Schedule.Enabled || backup.Schedule.CronExpr != "0 2 * * *" {
		t.Fatalf("migrated backup schedule = %+v", backup.Schedule)
	}

	job, err := s.GetJob(ctx, "proc-v4")
	if err != nil {
		t.Fatalf("GetJob(legacy) error = %v", err)
	}
	if job.Name != "legacy-job" || job.Mode != JobModeGraph {
		t.Fatalf("migrated job = %+v", job)
	}
	if !job.Schedule.Enabled || job.Schedule.CronExpr != "0 3 * * *" {
		t.Fatalf("migrated job schedule = %+v", job.Schedule)
	}

	linkedRun, err := s.GetRun(ctx, "run-linked")
	if err != nil {
		t.Fatalf("GetRun(run-linked) error = %v", err)
	}
	if linkedRun.BackupID == nil || *linkedRun.BackupID != "plan-v4" {
		t.Fatalf("migrated run backup_id = %v, want plan-v4", linkedRun.BackupID)
	}
	adHocRun, err := s.GetRun(ctx, "run-adhoc")
	if err != nil {
		t.Fatalf("GetRun(run-adhoc) error = %v", err)
	}
	if adHocRun.BackupID != nil {
		t.Fatalf("migrated ad-hoc run backup_id = %v, want nil", adHocRun.BackupID)
	}

	jobRun, err := s.GetJobRun(ctx, "jobrun-v4")
	if err != nil {
		t.Fatalf("GetJobRun(legacy) error = %v", err)
	}
	if jobRun.JobID == nil || *jobRun.JobID != "proc-v4" {
		t.Fatalf("migrated job run job_id = %v, want proc-v4", jobRun.JobID)
	}
	if jobRun.ScheduleID == nil || *jobRun.ScheduleID != "sched-v4" {
		t.Fatalf("migrated job run schedule_id = %v, want sched-v4", jobRun.ScheduleID)
	}
	if len(jobRun.Warnings) != 1 || jobRun.Warnings[0].HookID != "hook-1" ||
		jobRun.Warnings[0].Message != "hook failed" {
		t.Fatalf("migrated job run warnings = %+v", jobRun.Warnings)
	}

	step, err := s.GetJobStepRun(ctx, "step-v4")
	if err != nil {
		t.Fatalf("GetJobStepRun(legacy) error = %v", err)
	}
	if step.JobRunID != "jobrun-v4" || step.RunID == nil || *step.RunID != "run-linked" ||
		step.Action != JobStepBackup || step.Status != JobStepCompleted {
		t.Fatalf("migrated job step = %+v", step)
	}

	// The recovery table keeps its rows and its renamed association column.
	var legacyJobID string
	if err := s.db.QueryRowContext(ctx,
		`SELECT job_id FROM legacy_schedules WHERE id = 'legacy-v4'`).Scan(&legacyJobID); err != nil {
		t.Fatalf("read legacy_schedules.job_id error = %v", err)
	}
	if legacyJobID != "proc-v4" {
		t.Fatalf("legacy_schedules.job_id = %q, want proc-v4", legacyJobID)
	}
	if tableHasColumn(t, s, "legacy_schedules", "procedure_id") {
		t.Fatal("legacy_schedules.procedure_id still exists after migration v5")
	}
	if tableHasColumn(t, s, "runs", "plan_id") {
		t.Fatal("runs.plan_id still exists after migration v5")
	}

	assertForeignKey(t, s, "backups", "repo_id", "repositories", "CASCADE")
	assertForeignKey(t, s, "runs", "backup_id", "backups", "SET NULL")
	assertForeignKey(t, s, "runs", "repo_id", "repositories", "CASCADE")
	assertForeignKey(t, s, "job_runs", "job_id", "jobs", "SET NULL")
	assertForeignKey(t, s, "job_step_runs", "job_run_id", "job_runs", "CASCADE")
	assertForeignKey(t, s, "job_step_runs", "run_id", "runs", "SET NULL")

	// Deleting a backup keeps its historical run and clears backup_id.
	if err := s.DeleteBackup(ctx, "plan-v4"); err != nil {
		t.Fatalf("DeleteBackup(legacy) error = %v", err)
	}
	preservedRun, err := s.GetRun(ctx, "run-linked")
	if err != nil {
		t.Fatalf("GetRun() after backup delete error = %v", err)
	}
	if preservedRun.BackupID != nil {
		t.Fatalf("run backup_id after backup delete = %v, want nil", preservedRun.BackupID)
	}

	// Deleting a job keeps its historical job run and clears job_id.
	if err := s.DeleteJob(ctx, "proc-v4"); err != nil {
		t.Fatalf("DeleteJob(legacy) error = %v", err)
	}
	preservedJobRun, err := s.GetJobRun(ctx, "jobrun-v4")
	if err != nil {
		t.Fatalf("GetJobRun() after job delete error = %v", err)
	}
	if preservedJobRun.JobID != nil {
		t.Fatalf("job run job_id after job delete = %v, want nil", preservedJobRun.JobID)
	}

	// Deleting a job run still cascades its step runs.
	if err := s.DeleteJobRun(ctx, "jobrun-v4"); err != nil {
		t.Fatalf("DeleteJobRun(legacy) error = %v", err)
	}
	if _, err := s.GetJobStepRun(ctx, "step-v4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJobStepRun() after job run delete error = %v, want ErrNotFound", err)
	}
}

func seedV4Data(t *testing.T, raw *sql.DB) {
	t.Helper()
	ctx := context.Background()
	statements := []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO repositories
				(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
				VALUES ('repo-v4', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
			nil,
		},
		{
			`INSERT INTO plans
				(id, name, repo_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
				VALUES ('plan-v4', 'legacy-plan', 'repo-v4', '["/srv/data"]', '[]', '["nightly"]',
					'{"keep_last":7}',
					'{"enabled":true,"cron_expr":"0 2 * * *","timezone":"UTC","overlap_policy":"skip"}',
					10, 20)`,
			nil,
		},
		{
			`INSERT INTO runs
				(id, plan_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
				VALUES ('run-linked', 'plan-v4', 'repo-v4', 'backup', 'completed', 0, 'snap-1', '{}', '', 100, 200)`,
			nil,
		},
		{
			`INSERT INTO runs
				(id, plan_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
				VALUES ('run-adhoc', NULL, 'repo-v4', 'check', 'completed', 0, '', '{}', '', 300, 400)`,
			nil,
		},
		{
			`INSERT INTO procedures
				(id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
				VALUES ('proc-v4', 'legacy-job', 'graph', '{"steps":[]}', '{}',
					'{"enabled":true,"cron_expr":"0 3 * * *","timezone":"UTC","overlap_policy":"skip"}',
					'ui', 30, 40)`,
			nil,
		},
		{
			`INSERT INTO procedure_runs
				(id, procedure_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
				VALUES ('jobrun-v4', 'proc-v4', 'sched-v4', 'schedule', 'completed_with_warnings', '',
					'[{"hook_id":"hook-1","hook_name":"notify","trigger":"on_success","status_code":500,"message":"hook failed","at":"2026-01-02T03:04:05Z"}]',
					500, 600)`,
			nil,
		},
		{
			`INSERT INTO procedure_step_runs
				(id, procedure_run_id, step_id, action, status, attempt, run_id, output_json, approved_by, error_msg, started_at, finished_at)
				VALUES ('step-v4', 'jobrun-v4', 'backup', 'backup', 'completed', 1, 'run-linked', '{}', '', '', 510, 590)`,
			nil,
		},
		{
			`INSERT INTO legacy_schedules
				(id, name, procedure_id, cron_expr, timezone, overlap_policy, enabled, last_run_at, next_run_at, created_at, updated_at)
				VALUES ('legacy-v4', 'overflow', 'proc-v4', '0 4 * * *', 'UTC', 'skip', 1, NULL, NULL, 70, 80)`,
			nil,
		},
	}
	for _, stmt := range statements {
		if _, err := raw.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed v4 data error = %v\nquery: %s", err, stmt.query)
		}
	}
}

func assertForeignKey(t *testing.T, s *Store, table, column, wantTable, wantOnDelete string) {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `PRAGMA foreign_key_list(`+table+`)`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_list(%s) error = %v", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, seq            int
			refTable, from, to string
			onUpdate, onDelete string
			match              string
		)
		if err := rows.Scan(&id, &seq, &refTable, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			t.Fatalf("scan foreign_key_list(%s) error = %v", table, err)
		}
		if from == column {
			if refTable != wantTable || onDelete != wantOnDelete {
				t.Fatalf("%s.%s foreign key = %s ON DELETE %s, want %s ON DELETE %s",
					table, column, refTable, onDelete, wantTable, wantOnDelete)
			}
			return
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate foreign_key_list(%s) error = %v", table, err)
	}
	t.Fatalf("foreign key %s.%s not found", table, column)
}
