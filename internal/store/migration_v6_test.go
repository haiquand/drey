package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// TestMigrationV6CreatesSourcesAndPreservesBackups builds a real v5 database,
// applies migration v6 through Open, and checks data preservation, source
// backfill, indexes, foreign-key semantics and ON DELETE RESTRICT.
func TestMigrationV6CreatesSourcesAndPreservesBackups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v5.db")

	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 5; i++ {
		applyMigrationForTest(t, raw, migrations[i])
		if migrations[i].data != nil {
			tx, err := raw.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin v%d data hook: %v", migrations[i].version, err)
			}
			if err := migrations[i].data(ctx, tx); err != nil {
				_ = tx.Rollback()
				t.Fatalf("run v%d data hook: %v", migrations[i].version, err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("commit v%d data hook: %v", migrations[i].version, err)
			}
		}
	}
	seedV5Data(t, raw)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v5 database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v5 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}

	// sources table must exist with the expected text timestamp columns.
	for _, column := range []string{"id", "name", "paths_json", "excludes_json", "managed_by", "created_at", "updated_at"} {
		if !tableHasColumn(t, s, "sources", column) {
			t.Fatalf("sources.%s missing", column)
		}
	}
	if !tableHasColumn(t, s, "backups", "source_id") {
		t.Fatal("backups.source_id missing")
	}

	// Existing rows keep their data and are bound to a backfilled source.
	backup, err := s.GetBackup(ctx, "backup-v5")
	if err != nil {
		t.Fatalf("GetBackup(legacy) error = %v", err)
	}
	if backup.Name != "legacy-backup" || backup.Sources[0] != "/srv/data" ||
		backup.Sources[1] != "/srv/extra" || backup.Excludes[0] != "*.tmp" ||
		backup.Schedule.CronExpr != "0 2 * * *" {
		t.Fatalf("migrated backup = %+v", backup)
	}
	if backup.SourceID == "" {
		t.Fatal("migrated backup has no source_id")
	}
	source, err := s.GetSource(ctx, backup.SourceID)
	if err != nil {
		t.Fatalf("GetSource(backfilled) error = %v", err)
	}
	if source.Name != "legacy-backup" || len(source.Paths) != 2 ||
		source.Paths[0] != "/srv/data" || source.Paths[1] != "/srv/extra" ||
		len(source.Excludes) != 1 || source.Excludes[0] != "*.tmp" ||
		source.ManagedBy != DefaultManagedBy {
		t.Fatalf("backfilled source = %+v", source)
	}
	if source.CreatedAt.IsZero() || source.UpdatedAt.IsZero() {
		t.Fatalf("backfilled source timestamps = %+v", source)
	}

	// Unique names are preserved per backup, including the cascade fixture.
	second, err := s.GetBackup(ctx, "backup-v5-cascade")
	if err != nil {
		t.Fatalf("GetBackup(cascade) error = %v", err)
	}
	if second.SourceID == "" || second.SourceID == backup.SourceID {
		t.Fatalf("second backup source_id = %q, want a distinct source", second.SourceID)
	}
	sources, err := s.ListSources(ctx)
	if err != nil {
		t.Fatalf("ListSources() error = %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("sources = %+v, want 2 backfilled rows", sources)
	}

	// Text timestamps are actually stored as TEXT.
	var timestampType string
	if err := s.db.QueryRowContext(ctx,
		`SELECT typeof(created_at) FROM sources WHERE id = ?`, source.ID).Scan(&timestampType); err != nil {
		t.Fatalf("read source timestamp type error = %v", err)
	}
	if timestampType != "text" {
		t.Fatalf("sources.created_at typeof = %q, want text", timestampType)
	}

	// Runs and job step runs survive the table rebuild.
	run, err := s.GetRun(ctx, "run-v5")
	if err != nil {
		t.Fatalf("GetRun(legacy) error = %v", err)
	}
	if run.BackupID == nil || *run.BackupID != "backup-v5" || run.SnapshotID != "snap-v5" {
		t.Fatalf("migrated run = %+v", run)
	}
	step, err := s.GetJobStepRun(ctx, "step-v5")
	if err != nil {
		t.Fatalf("GetJobStepRun(legacy) error = %v", err)
	}
	if step.RunID == nil || *step.RunID != "run-v5" || step.JobRunID != "jobrun-v5" {
		t.Fatalf("migrated job step = %+v", step)
	}

	// Indexes are preserved/recreated.
	for _, index := range []string{
		"idx_backups_repo_id",
		"idx_backups_source_id",
		"idx_runs_backup_id",
		"idx_runs_repo_id",
		"idx_runs_status",
		"idx_job_step_runs_status",
		"idx_job_step_runs_run_id",
	} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Fatalf("index %q missing: %v", index, err)
		}
	}

	assertForeignKey(t, s, "backups", "source_id", "sources", "RESTRICT")
	assertForeignKey(t, s, "backups", "repo_id", "repositories", "CASCADE")
	assertForeignKey(t, s, "runs", "backup_id", "backups", "SET NULL")
	assertForeignKey(t, s, "runs", "repo_id", "repositories", "CASCADE")
	assertForeignKey(t, s, "job_step_runs", "run_id", "runs", "SET NULL")
	assertForeignKeyCheckClean(t, s)

	// ON DELETE RESTRICT: a referenced source cannot be removed.
	if err := s.DeleteSource(ctx, source.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteSource(referenced) error = %v, want ErrConflict", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE id = ?`, source.ID); err == nil {
		t.Fatal("direct DELETE of referenced migrated source succeeded")
	}

	// Deleting a backup clears run.backup_id while preserving the run.
	if err := s.DeleteBackup(ctx, "backup-v5"); err != nil {
		t.Fatalf("DeleteBackup(legacy) error = %v", err)
	}
	preserved, err := s.GetRun(ctx, "run-v5")
	if err != nil {
		t.Fatalf("GetRun() after backup delete error = %v", err)
	}
	if preserved.BackupID != nil {
		t.Fatalf("run backup_id after delete = %q, want nil", *preserved.BackupID)
	}
	if _, err := s.GetSource(ctx, source.ID); err != nil {
		t.Fatalf("source after backup delete error = %v", err)
	}
	if err := s.DeleteSource(ctx, source.ID); err != nil {
		t.Fatalf("DeleteSource(after backup delete) error = %v", err)
	}

	// Deleting the repository is refused while a backup references it; once the
	// remaining backup is removed it cascades runs and leaves orphan sources.
	if err := s.DeleteRepository(ctx, "repo-v5"); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteRepository(referenced legacy) error = %v, want ErrConflict", err)
	}
	if err := s.DeleteBackup(ctx, "backup-v5-cascade"); err != nil {
		t.Fatalf("DeleteBackup(remaining) error = %v", err)
	}
	if err := s.DeleteRepository(ctx, "repo-v5"); err != nil {
		t.Fatalf("DeleteRepository(legacy) error = %v", err)
	}
	if _, err := s.GetBackup(ctx, "backup-v5-cascade"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackup() after repo delete error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetRun(ctx, "run-v5"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun() after repo delete error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetSource(ctx, second.SourceID); err != nil {
		t.Fatalf("orphan source after repo delete error = %v", err)
	}
	assertForeignKeyCheckClean(t, s)
}

func seedV5Data(t *testing.T, raw *sql.DB) {
	t.Helper()
	ctx := context.Background()
	statements := []string{
		`INSERT INTO repositories
			(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
			VALUES ('repo-v5', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO backups
			(id, name, repo_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
			VALUES ('backup-v5', 'legacy-backup', 'repo-v5', '["/srv/data","/srv/extra"]', '["*.tmp"]',
				'["nightly"]', '{"keep_last":7}',
				'{"enabled":true,"cron_expr":"0 2 * * *","timezone":"UTC","overlap_policy":"skip"}',
				10, 20)`,
		`INSERT INTO backups
			(id, name, repo_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
			VALUES ('backup-v5-cascade', 'legacy-cascade', 'repo-v5', '["/srv/cascade"]', '[]', '[]', '{}', '{}', 11, 21)`,
		`INSERT INTO runs
			(id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
			VALUES ('run-v5', 'backup-v5', 'repo-v5', 'backup', 'completed', 0, 'snap-v5', '{}', '', 100, 200)`,
		`INSERT INTO runs
			(id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
			VALUES ('run-v5-adhoc', NULL, 'repo-v5', 'check', 'completed', 0, '', '{}', '', 300, 400)`,
		`INSERT INTO jobs
			(id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
			VALUES ('job-v5', 'legacy-job', 'graph',
				'{"steps":[{"id":"backup","action":"backup","params":{"backup_id":"backup-v5","repo_id":"repo-v5"}}]}',
				'{}', '{}', 'ui', 30, 40)`,
		`INSERT INTO job_runs
			(id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
			VALUES ('jobrun-v5', 'job-v5', NULL, 'manual', 'completed', '', '[]', 500, 600)`,
		`INSERT INTO job_step_runs
			(id, job_run_id, step_id, action, status, attempt, run_id, output_json, approved_by, error_msg, started_at, finished_at)
			VALUES ('step-v5', 'jobrun-v5', 'backup', 'backup', 'completed', 1, 'run-v5', '{}', '', '', 510, 590)`,
	}
	for _, stmt := range statements {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed v5 data error = %v\nquery: %s", err, stmt)
		}
	}
}
