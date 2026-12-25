package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// buildV7Database creates a real v7 database with every prior migration and
// hook applied, then seeds legacy backups/hooks rows that predate managed_by.
func buildV7Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v7.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 7; i++ {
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
	seed := []string{
		`INSERT INTO repositories
			(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
			VALUES ('repo-v7', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO sources
			(id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
			VALUES ('source-v7', 'legacy-source', '["/srv/data"]', '[]', 'ui', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO backups
			(id, name, repo_id, source_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
			VALUES ('backup-v7', 'legacy-backup', 'repo-v7', 'source-v7', '["/srv/data"]', '[]', '["nightly"]', '{"keep_last":7}', '{}', 10, 20)`,
		`INSERT INTO hooks
			(id, name, type, config_json, secret_ciphertext, enabled, created_at, updated_at)
			VALUES ('hook-v7', 'legacy-hook', 'http', '{"url":"https://hooks.example/legacy"}', NULL, 1, 30, 40)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v7 data error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV8UpgradesFromV7AndPreservesRows(t *testing.T) {
	t.Parallel()
	raw, path := buildV7Database(t)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v7 database error = %v", err)
	}
	s, err := Open(context.Background(), path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v7 error = %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 15 {
		t.Fatalf("len(migrations) = %d, want 15", len(migrations))
	}

	for _, tc := range []struct{ table, column string }{
		{"backups", "managed_by"},
		{"hooks", "managed_by"},
	} {
		if !tableHasColumn(t, s, tc.table, tc.column) {
			t.Fatalf("%s.%s missing", tc.table, tc.column)
		}
		var managedBy string
		if err := s.db.QueryRowContext(ctx,
			`SELECT managed_by FROM `+tc.table+` WHERE id = ?`,
			map[string]string{"backups": "backup-v7", "hooks": "hook-v7"}[tc.table]).Scan(&managedBy); err != nil {
			t.Fatalf("read migrated %s.managed_by error = %v", tc.table, err)
		}
		if managedBy != DefaultManagedBy {
			t.Fatalf("migrated %s.managed_by = %q, want %q", tc.table, managedBy, DefaultManagedBy)
		}
	}

	backup, err := s.GetBackup(ctx, "backup-v7")
	if err != nil {
		t.Fatalf("GetBackup(legacy) error = %v", err)
	}
	if backup.Name != "legacy-backup" || backup.ManagedBy != DefaultManagedBy ||
		backup.SourceID != "source-v7" || len(backup.Sources) != 1 ||
		backup.Sources[0] != "/srv/data" || backup.Retention["keep_last"] != float64(7) {
		t.Fatalf("migrated backup = %+v", backup)
	}
	hook, err := s.GetHook(ctx, "hook-v7")
	if err != nil {
		t.Fatalf("GetHook(legacy) error = %v", err)
	}
	if hook.Name != "legacy-hook" || hook.ManagedBy != DefaultManagedBy || !hook.Enabled ||
		hook.Config["url"] != "https://hooks.example/legacy" {
		t.Fatalf("migrated hook = %+v", hook)
	}

	for _, column := range []string{
		"id", "name", "repo_url", "branch", "scan_paths_json", "auth_type",
		"auth_secret_sealed", "webhook_secret_sealed", "poll_interval_sec",
		"auto_apply", "auto_apply_deletes", "enabled", "last_commit_sha",
		"last_status", "last_error", "last_plan_json", "last_synced_at",
		"created_at", "updated_at",
	} {
		if !tableHasColumn(t, s, "git_syncs", column) {
			t.Fatalf("git_syncs.%s missing", column)
		}
	}
	for _, column := range []string{
		"id", "actor", "action", "resource_type", "resource_id", "resource_name",
		"trigger", "status", "detail_json", "error_msg", "duration_ms", "created_at",
	} {
		if !tableHasColumn(t, s, "audit_logs", column) {
			t.Fatalf("audit_logs.%s missing", column)
		}
	}
	for _, index := range []string{
		"idx_audit_logs_created_at",
		"idx_audit_logs_resource",
	} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Fatalf("index %q missing: %v", index, err)
		}
	}
	assertForeignKeyCheckClean(t, s)
}

func TestMigrationV8IsIdempotent(t *testing.T) {
	t.Parallel()
	raw, _ := buildV7Database(t)
	defer raw.Close()
	ctx := context.Background()
	v8 := migrations[7]
	run := func() {
		t.Helper()
		for _, stmt := range v8.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("apply v8 statement error = %v\nquery: %s", err, stmt)
			}
		}
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin v8 data hook: %v", err)
		}
		if err := v8.data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("run v8 data hook: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit v8 data hook: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 8`); err != nil {
			t.Fatalf("set user_version 8: %v", err)
		}
	}
	run()
	run()

	for _, table := range []string{"backups", "hooks"} {
		var columns int
		if err := raw.QueryRowContext(ctx,
			`SELECT count(*) FROM pragma_table_info(?) WHERE name = 'managed_by'`, table).Scan(&columns); err != nil {
			t.Fatalf("count %s.managed_by error = %v", table, err)
		}
		if columns != 1 {
			t.Fatalf("%s.managed_by column count = %d, want 1", table, columns)
		}
	}
}
