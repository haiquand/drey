package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildV10Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v10.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 10; i++ {
		applyMigrationForTest(t, raw, migrations[i])
		if migrations[i].data != nil {
			tx, err := raw.BeginTx(ctx, nil)
			if err != nil {
				_ = raw.Close()
				t.Fatalf("begin v%d data hook: %v", migrations[i].version, err)
			}
			if err := migrations[i].data(ctx, tx); err != nil {
				_ = tx.Rollback()
				_ = raw.Close()
				t.Fatalf("run v%d data hook: %v", migrations[i].version, err)
			}
			if err := tx.Commit(); err != nil {
				_ = raw.Close()
				t.Fatalf("commit v%d data hook: %v", migrations[i].version, err)
			}
		}
	}
	return raw, path
}

func TestMigrationV11BackfillsBackupsAndGitProviders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	key := testKey(t)
	raw, path := buildV10Database(t)
	oldSealed, err := key.EncryptWithContext([]byte("legacy-pat"), gitSyncAuthSecretPurpose, "sync-with-secret")
	if err != nil {
		_ = raw.Close()
		t.Fatalf("EncryptWithContext() error = %v", err)
	}
	seed := []string{
		`INSERT INTO repositories (id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		 VALUES ('repo-v10', 'legacy-repo', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO backups (id, name, repo_id, sources, excludes, tags, retention, schedule_json, managed_by, created_at, updated_at)
		 VALUES ('backup-with-runs', 'backup-runs', 'repo-v10', '["/data"]', '[]', '[]', '{}', '{}', 'ui', 10, 20)`,
		`INSERT INTO backups (id, name, repo_id, sources, excludes, tags, retention, schedule_json, managed_by, created_at, updated_at)
		 VALUES ('backup-never', 'backup-never', 'repo-v10', '["/data"]', '[]', '[]', '{}', '{}', 'ui', 10, 20)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-old', 'backup-with-runs', 'repo-v10', 'backup', 'failed', 1, 'snap-old', '{"restic":{"data_added":5}}', 'old', 100, 200)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-new', 'backup-with-runs', 'repo-v10', 'backup', 'completed_with_warnings', 3, 'snap-new', '{"restic":{"total_bytes_processed":1234,"data_added":10}}', '', 300, 400)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('jobrun-v10', NULL, NULL, 'manual', 'completed', '', '[]', 100, 200)`,
		`INSERT INTO job_step_runs (id, job_run_id, step_id, action, status, attempt, run_id, output_json,
			approval_deadline, approved_by, error_msg, started_at, finished_at)
		 VALUES ('jobstep-v10', 'jobrun-v10', 'legacy-step', 'plan', 'completed', 1, NULL, '{}', NULL, '', '', 100, 200)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v10 error = %v\nquery: %s", err, stmt)
		}
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO git_syncs
		(id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed,
		 poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error,
		 last_plan_json, last_synced_at, created_at, updated_at)
		VALUES (?, ?, ?, 'main', '["."]', 'token', ?, NULL, 0, 0, 0, 1, '', 'idle', '', '', NULL, ?, ?)`,
		"sync-with-secret", "legacy-sync", "https://github.com/org/repo.git", []byte(oldSealed),
		"2026-01-01T00:00:00.000000000Z", "2026-01-02T00:00:00.000000000Z"); err != nil {
		_ = raw.Close()
		t.Fatalf("seed git sync error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO git_syncs
		(id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed,
		 poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error,
		 last_plan_json, last_synced_at, created_at, updated_at)
		VALUES ('sync-no-secret', 'public-sync', 'https://github.com/org/public.git', 'main', '["."]', 'none', NULL, NULL,
		 0, 0, 0, 1, '', 'idle', '', '', NULL, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed public git sync error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close v10 database error = %v", err)
	}
	s, err := Open(ctx, path, WithSecretKey(key))
	if err != nil {
		t.Fatalf("Open() after v10 error = %v", err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	legacyStep, err := s.GetJobStepRun(ctx, "jobstep-v10")
	if err != nil {
		t.Fatalf("GetJobStepRun(legacy) error = %v", err)
	}
	if legacyStep.Action != JobStepPlan || legacyStep.Status != JobStepCompleted {
		t.Fatalf("legacy job step after rebuild = %+v", legacyStep)
	}
	httpStep, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: "jobrun-v10", StepID: "http-step", Action: JobStepHTTP, Status: JobStepCompleted,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(http) after v11 upgrade error = %v", err)
	}
	if httpStep.Action != JobStepHTTP || httpStep.Status != JobStepCompleted {
		t.Fatalf("http job step after v11 upgrade = %+v", httpStep)
	}
	assertForeignKey(t, s, "job_step_runs", "job_run_id", "job_runs", "CASCADE")

	withRuns, err := s.GetBackup(ctx, "backup-with-runs")
	if err != nil {
		t.Fatalf("GetBackup(with runs) error = %v", err)
	}
	if withRuns.LastRunID != "run-new" || withRuns.LastRunStatus != string(RunStatusCompletedWithWarnings) ||
		withRuns.LastSnapshotID != "snap-new" || withRuns.LastSnapshotSize != 1234 ||
		withRuns.LastRunAt == nil || withRuns.LastRunAt.UnixMilli() != 300 {
		t.Fatalf("backfilled backup summary = %+v", withRuns)
	}
	never, err := s.GetBackup(ctx, "backup-never")
	if err != nil {
		t.Fatalf("GetBackup(never) error = %v", err)
	}
	if never.LastRunID != "" || never.LastRunStatus != BackupLastRunNever || never.LastSnapshotID != "" ||
		never.LastSnapshotSize != 0 || never.LastRunAt != nil {
		t.Fatalf("never-run backup = %+v", never)
	}

	bound, err := s.GetGitSyncByID(ctx, "sync-with-secret")
	if err != nil {
		t.Fatalf("GetGitSyncByID(bound) error = %v", err)
	}
	if bound.ProviderID == "" {
		t.Fatalf("bound sync has empty provider_id: %+v", bound)
	}
	provider, err := s.GetGitProviderByID(ctx, bound.ProviderID)
	if err != nil {
		t.Fatalf("GetGitProviderByID() error = %v", err)
	}
	if provider.Name != "legacy-sync" || provider.ProviderType != GitProviderGeneric ||
		provider.BaseURL != "https://github.com" || provider.AuthType != GitSyncAuthToken || !provider.HasAuthSecret {
		t.Fatalf("migrated provider = %+v", provider)
	}
	if provider.CreatedAt.Format(time.RFC3339Nano) != "2026-01-01T00:00:00Z" ||
		provider.UpdatedAt.Format(time.RFC3339Nano) != "2026-01-02T00:00:00Z" {
		t.Fatalf("migrated provider timestamps = %v / %v", provider.CreatedAt, provider.UpdatedAt)
	}
	secret, err := s.DecryptGitProviderAuthSecret(ctx, provider.ID)
	if err != nil || string(secret) != "legacy-pat" {
		t.Fatalf("DecryptGitProviderAuthSecret() = %q, %v", secret, err)
	}
	// Rotating/clearing the bound sync secret after migration must not break
	// the provider secret: it was re-sealed under provider purpose/AAD.
	none := GitSyncAuthNone
	if _, err := s.UpdateGitSync(ctx, bound.ID, UpdateGitSyncParams{AuthType: &none, AuthSecret: []byte{}}); err != nil {
		t.Fatalf("UpdateGitSync(clear secret) error = %v", err)
	}
	secret, err = s.DecryptGitProviderAuthSecret(ctx, provider.ID)
	if err != nil || string(secret) != "legacy-pat" {
		t.Fatalf("DecryptGitProviderAuthSecret() after sync secret clear = %q, %v", secret, err)
	}
	public, err := s.GetGitSyncByID(ctx, "sync-no-secret")
	if err != nil {
		t.Fatalf("GetGitSyncByID(public) error = %v", err)
	}
	if public.ProviderID != "" {
		t.Fatalf("public sync unexpectedly got provider_id = %q", public.ProviderID)
	}

	// Referential RESTRICT protects providers still bound to a sync.
	if err := s.DeleteGitProvider(ctx, provider.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteGitProvider(bound) error = %v, want ErrConflict", err)
	}
	assertForeignKeyCheckClean(t, s)

	// Running the v11 data hook again is idempotent.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateV11Data(ctx, tx, key); err != nil {
		_ = tx.Rollback()
		t.Fatalf("second migrateV11Data() error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetBackup(ctx, "backup-with-runs")
	if err != nil || after.LastRunID != "run-new" || after.LastSnapshotSize != 1234 {
		t.Fatalf("backup after idempotent rerun = %+v, %v", after, err)
	}
	providers, err := s.ListGitProviders(ctx)
	if err != nil || len(providers) != 1 {
		t.Fatalf("providers after idempotent rerun = %+v, %v", providers, err)
	}
}

func TestMigrationV11IsIdempotentStatements(t *testing.T) {
	t.Parallel()
	raw, _ := buildV10Database(t)
	defer raw.Close()
	ctx := context.Background()
	v11 := migrations[10]
	for range 2 {
		for _, stmt := range v11.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("apply v11 statement error = %v\nquery: %s", err, stmt)
			}
		}
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v11.dataWithStore == nil {
			t.Fatal("v11 migration missing dataWithStore hook")
		}
		storeStub := &Store{now: time.Now}
		if err := v11.dataWithStore(ctx, tx, storeStub); err != nil {
			_ = tx.Rollback()
			t.Fatalf("apply v11 data error = %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobStepHTTPActionOnFreshDatabase(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()
	run, err := s.CreateJobRun(ctx, CreateJobRunParams{Trigger: JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: run.ID, StepID: "notify", Action: JobStepHTTP, Status: JobStepCompleted,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun(http) fresh DB error = %v", err)
	}
	if step.Action != JobStepHTTP || step.Status != JobStepCompleted {
		t.Fatalf("http step fresh DB = %+v", step)
	}
}

func TestMigrationV11FailsLoudlyWhenLegacySecretCannotBeResealed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV10Database(t)
	if _, err := raw.ExecContext(ctx, `INSERT INTO git_syncs
		(id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed,
		 poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error,
		 last_plan_json, last_synced_at, created_at, updated_at)
		VALUES ('sync-corrupt', 'corrupt-sync', 'https://github.com/org/repo.git', 'main', '["."]', 'token', x'deadbeef', NULL,
		 0, 0, 0, 1, '', 'idle', '', '', NULL, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(ctx, path, WithSecretKey(testKey(t))); err == nil {
		_ = s.Close()
		t.Fatal("Open() succeeded despite undecryptable legacy provider secret")
	} else if !strings.Contains(err.Error(), "decrypt legacy secret") {
		t.Fatalf("Open() error = %v, want legacy secret decrypt failure", err)
	}
}
