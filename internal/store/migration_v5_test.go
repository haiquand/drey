package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrationV5RenamesSchemaAndPreservesRows builds a real v4 database with
// every affected table populated, applies migration v5 through Open, and checks
// both the data and the foreign-key semantics.
func TestMigrationV5RenamesSchemaAndPreservesRows(t *testing.T) {
	t.Parallel()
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

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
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
	steps, ok := job.Definition["steps"].([]any)
	if !ok || len(steps) != 3 {
		t.Fatalf("migrated job steps = %#v, want 3 steps", job.Definition["steps"])
	}
	for _, tc := range []struct {
		index int
		step  string
	}{
		{0, "backup"},
		{1, "forget"},
	} {
		step, ok := steps[tc.index].(map[string]any)
		if !ok {
			t.Fatalf("migrated job step %d = %#v", tc.index, steps[tc.index])
		}
		params, ok := step["params"].(map[string]any)
		if !ok {
			t.Fatalf("migrated job step %q params = %#v", tc.step, step["params"])
		}
		if params["backup_id"] != "plan-v4" {
			t.Fatalf("migrated job step %q backup_id = %v, want plan-v4", tc.step, params["backup_id"])
		}
		if _, exists := params["plan_id"]; exists {
			t.Fatalf("migrated job step %q still has plan_id: %#v", tc.step, params)
		}
		if _, err := s.GetBackup(ctx, params["backup_id"].(string)); err != nil {
			t.Fatalf("migrated job step %q backup_id does not resolve: %v", tc.step, err)
		}
	}
	backupStepParams := steps[0].(map[string]any)["params"].(map[string]any)
	if backupStepParams["repo_id"] != "repo-v4" {
		t.Fatalf("migrated backup step lost repo_id: %#v", backupStepParams)
	}
	forgetStepParams := steps[1].(map[string]any)["params"].(map[string]any)
	if forgetStepParams["keep_last"] != float64(3) {
		t.Fatalf("migrated forget step lost keep_last: %#v", forgetStepParams)
	}
	checkStep := steps[2].(map[string]any)
	checkParams := checkStep["params"].(map[string]any)
	if checkParams["repo_id"] != "repo-v4" {
		t.Fatalf("migrated check step lost repo_id: %#v", checkParams)
	}
	if _, planKey := checkParams["plan_id"]; planKey {
		t.Fatalf("migrated check step unexpectedly gained plan_id: %#v", checkParams)
	}

	// The v4 hook body_template placeholder must be rewritten and all other
	// config/secret fields preserved.
	hook, err := s.GetHook(ctx, "hook-v4")
	if err != nil {
		t.Fatalf("GetHook(legacy) error = %v", err)
	}
	bodyTemplate, ok := hook.Config["body_template"].(string)
	if !ok {
		t.Fatalf("migrated hook body_template = %#v", hook.Config["body_template"])
	}
	if want := "job={{job_name}} run={{run_id}} status={{status}}"; bodyTemplate != want {
		t.Fatalf("migrated hook body_template = %q, want %q", bodyTemplate, want)
	}
	if strings.Contains(bodyTemplate, "procedure_name") {
		t.Fatalf("migrated hook body_template still references procedure_name: %q", bodyTemplate)
	}
	if hook.Config["method"] != "POST" || hook.Config["url"] != "https://hooks.example/legacy" {
		t.Fatalf("migrated hook config lost fields: %#v", hook.Config)
	}
	headers, ok := hook.Config["headers"].(map[string]any)
	if !ok || headers["Content-Type"] != "application/json" {
		t.Fatalf("migrated hook headers = %#v", hook.Config["headers"])
	}
	var secretCiphertext []byte
	if err := s.db.QueryRowContext(ctx,
		`SELECT secret_ciphertext FROM hooks WHERE id = 'hook-v4'`).Scan(&secretCiphertext); err != nil {
		t.Fatalf("read migrated hook secret_ciphertext error = %v", err)
	}
	if !bytes.Equal(secretCiphertext, []byte{0x01, 0x02}) {
		t.Fatalf("migrated hook secret_ciphertext = %x, want 0102", secretCiphertext)
	}
	if _, err := s.GetBackup(ctx, "plan-v4-cascade"); err != nil {
		t.Fatalf("GetBackup(cascade fixture) error = %v", err)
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
	assertForeignKeyCheckClean(t, s)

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

	// UNIQUE(job_run_id, step_id) still rejects duplicate steps.
	if _, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: "jobrun-v4", StepID: "backup", Action: JobStepBackup,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateJobStepRun(duplicate) error = %v, want ErrConflict", err)
	}

	// Deleting a job run still cascades its step runs.
	if err := s.DeleteJobRun(ctx, "jobrun-v4"); err != nil {
		t.Fatalf("DeleteJobRun(legacy) error = %v", err)
	}
	if _, err := s.GetJobStepRun(ctx, "step-v4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJobStepRun() after job run delete error = %v, want ErrNotFound", err)
	}

	// Deleting the repository is refused while a backup references it; once
	// the backup is removed the repository cascades its migrated runs.
	if err := s.DeleteRepository(ctx, "repo-v4"); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteRepository(referenced legacy) error = %v, want ErrConflict", err)
	}
	if err := s.DeleteBackup(ctx, "plan-v4-cascade"); err != nil {
		t.Fatalf("DeleteBackup(remaining) error = %v", err)
	}
	if err := s.DeleteRepository(ctx, "repo-v4"); err != nil {
		t.Fatalf("DeleteRepository(legacy) error = %v", err)
	}
	if _, err := s.GetBackup(ctx, "plan-v4-cascade"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackup() after repository delete error = %v, want ErrNotFound", err)
	}
	for _, runID := range []string{"run-linked", "run-adhoc"} {
		if _, err := s.GetRun(ctx, runID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetRun(%q) after repository delete error = %v, want ErrNotFound", runID, err)
		}
	}
	assertForeignKeyCheckClean(t, s)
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
			`INSERT INTO plans
				(id, name, repo_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
				VALUES ('plan-v4-cascade', 'legacy-cascade', 'repo-v4', '["/srv/cascade"]', '[]', '[]', '{}', '{}', 11, 21)`,
			nil,
		},
		{
			`INSERT INTO procedures
				(id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
				VALUES ('proc-v4', 'legacy-job', 'graph',
					'{"steps":[{"id":"backup","action":"backup","params":{"plan_id":"plan-v4","repo_id":"repo-v4"}},{"id":"forget","action":"forget","params":{"plan_id":"plan-v4","keep_last":3}},{"id":"check","action":"check","params":{"repo_id":"repo-v4"}}]}',
					'{}',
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
		{
			`INSERT INTO hooks
				(id, name, type, config_json, secret_ciphertext, enabled, created_at, updated_at)
				VALUES ('hook-v4', 'legacy-hook', 'http',
					'{"method":"POST","url":"https://hooks.example/legacy","headers":{"Content-Type":"application/json"},"body_template":"job={{ procedure_name }} run={{run_id}} status={{status}}"}',
					x'0102', 1, 5, 6)`,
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

func assertForeignKeyCheckClean(t *testing.T, s *Store) {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check error = %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		var (
			table  string
			rowid  int64
			parent string
			fkid   int
		)
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			t.Fatalf("scan foreign_key_check violation error = %v", err)
		}
		t.Fatalf("foreign_key_check violation: table=%s rowid=%d parent=%s fkid=%d",
			table, rowid, parent, fkid)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate foreign_key_check error = %v", err)
	}
}
