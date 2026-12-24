package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV12DatabaseForV13(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v12.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 12; i++ {
		m := migrations[i]
		for _, stmt := range m.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				_ = raw.Close()
				t.Fatalf("apply v%d statement error = %v\nquery: %s", m.version, err, stmt)
			}
		}
		if m.dataWithStore != nil || m.data != nil {
			tx, err := raw.BeginTx(ctx, nil)
			if err != nil {
				_ = raw.Close()
				t.Fatalf("begin v%d data hook: %v", m.version, err)
			}
			if m.dataWithStore != nil {
				err = m.dataWithStore(ctx, tx, &Store{key: testKey(t), now: time.Now})
			} else {
				err = m.data(ctx, tx)
			}
			if err != nil {
				_ = tx.Rollback()
				_ = raw.Close()
				t.Fatalf("run v%d data hook: %v", m.version, err)
			}
			if err := tx.Commit(); err != nil {
				_ = raw.Close()
				t.Fatalf("commit v%d data hook: %v", m.version, err)
			}
		}
	}
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 12`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v12: %v", err)
	}
	seed := []string{
		`INSERT INTO owner_account (id, username, password_hash, created_at, updated_at)
		 VALUES (1, 'owner', 'hash', '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO owner_api_tokens (id, name, token_prefix, token_fingerprint, token_hash, last_used_at, revoked_at, created_at)
		 VALUES ('pat-legacy', 'legacy', 'drey_pat_abc', 'fp', 'hash-pat', NULL, NULL, '2026-01-01T00:00:00.000000000Z')`,
		`INSERT INTO git_syncs
		 (id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed,
		  poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error,
		  last_plan_json, last_synced_at, created_at, updated_at, provider_id)
		 VALUES ('sync-with-webhook', 'with-webhook', 'https://example.com/a.git', 'main', '["."]', 'none', NULL, x'01',
		  0, 0, 0, 1, '', 'idle', '', '', NULL, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z', NULL)`,
		`INSERT INTO git_syncs
		 (id, name, repo_url, branch, scan_paths_json, auth_type, auth_secret_sealed, webhook_secret_sealed,
		  poll_interval_sec, auto_apply, auto_apply_deletes, enabled, last_commit_sha, last_status, last_error,
		  last_plan_json, last_synced_at, created_at, updated_at, provider_id)
		 VALUES ('sync-no-webhook', 'no-webhook', 'https://example.com/b.git', 'main', '["."]', 'none', NULL, NULL,
		  0, 0, 0, 1, '', 'idle', '', '', NULL, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z', NULL)`,
		`INSERT INTO jobs (id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
		 VALUES ('job-a', 'job-a', 'graph', '{}', '{}', '{}', 'ui', 1, 1)`,
		`INSERT INTO jobs (id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
		 VALUES ('job-b', 'job-b', 'graph', '{}', '{}', '{}', 'ui', 1, 1)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('a2', 'job-a', NULL, 'manual', 'completed', '', '[]', 300, 400)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('a1', 'job-a', NULL, 'manual', 'completed', '', '[]', 100, 200)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('b1', 'job-b', NULL, 'manual', 'completed', '', '[]', 50, 60)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('n2', NULL, NULL, 'manual', 'completed', '', '[]', 300, 400)`,
		`INSERT INTO job_runs (id, job_id, schedule_id, trigger, status, error_msg, warnings_json, started_at, finished_at)
		 VALUES ('n1', NULL, NULL, 'manual', 'completed', '', '[]', 100, 200)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v12 error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV13UpgradesBackfillsAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV12DatabaseForV13(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v12 error = %v", err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	for _, tc := range []struct{ table, column string }{
		{"owner_account", "preferences_json"},
		{"owner_api_tokens", "expires_at"},
		{"git_syncs", "webhook_enabled"},
		{"git_syncs", "remote_head_sha"},
		{"git_syncs", "sops_enabled"},
		{"job_runs", "run_number"},
	} {
		if !tableHasColumn(t, s, tc.table, tc.column) {
			t.Fatalf("%s.%s missing after v13", tc.table, tc.column)
		}
	}
	prefs, err := s.GetOwnerPreferences(ctx)
	if err != nil || *prefs != DefaultOwnerPreferences() {
		t.Fatalf("legacy preferences = %+v, %v, want defaults", prefs, err)
	}
	legacyToken, err := s.GetOwnerAPIToken(ctx, "pat-legacy")
	if err != nil {
		t.Fatal(err)
	}
	if legacyToken.ExpiresAt != nil {
		t.Fatalf("legacy PAT expires_at = %v, want nil", legacyToken.ExpiresAt)
	}
	if legacyToken.Masked() != "drey_pat_abc…" {
		t.Fatalf("legacy PAT masked = %q", legacyToken.Masked())
	}
	withWebhook, err := s.GetGitSyncByID(ctx, "sync-with-webhook")
	if err != nil {
		t.Fatal(err)
	}
	if !withWebhook.WebhookEnabled || withWebhook.RemoteHeadSHA != "" || withWebhook.SopsEnabled {
		t.Fatalf("webhook sync defaults = webhook_enabled=%v remote_head=%q sops=%v", withWebhook.WebhookEnabled, withWebhook.RemoteHeadSHA, withWebhook.SopsEnabled)
	}
	withoutWebhook, err := s.GetGitSyncByID(ctx, "sync-no-webhook")
	if err != nil {
		t.Fatal(err)
	}
	if withoutWebhook.WebhookEnabled {
		t.Fatal("sync without webhook secret was backfilled webhook_enabled=true")
	}
	wantRunNumbers := map[string]int{"a1": 1, "a2": 2, "b1": 1, "n1": 1, "n2": 2}
	for id, want := range wantRunNumbers {
		run, err := s.GetJobRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if run.RunNumber != want {
			t.Fatalf("migrated job run %s run_number = %d, want %d", id, run.RunNumber, want)
		}
	}
	// New rows increment independently per job (and for the NULL job group).
	nextA, err := s.CreateJobRun(ctx, CreateJobRunParams{JobID: ptrString("job-a"), Trigger: JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	if nextA.RunNumber != 3 {
		t.Fatalf("new job-a run_number = %d, want 3", nextA.RunNumber)
	}
	nextB, err := s.CreateJobRun(ctx, CreateJobRunParams{JobID: ptrString("job-b"), Trigger: JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	if nextB.RunNumber != 2 {
		t.Fatalf("new job-b run_number = %d, want 2", nextB.RunNumber)
	}
	nextNil, err := s.CreateJobRun(ctx, CreateJobRunParams{Trigger: JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	if nextNil.RunNumber != 3 {
		t.Fatalf("new NULL job run_number = %d, want 3", nextNil.RunNumber)
	}

	// Re-running the v13 data hook is idempotent and does not renumber rows.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateV13Data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("migrateV13Data() error = %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetJobRun(ctx, "a2")
	if err != nil {
		t.Fatal(err)
	}
	if after.RunNumber != 2 {
		t.Fatalf("idempotent rerun changed a2 run_number to %d", after.RunNumber)
	}
}

func ptrString(value string) *string { return &value }
