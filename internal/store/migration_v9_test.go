package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// buildV8Database creates a real v8 database with every prior migration and
// hook applied and seeds a run row that pre-dates v9.
func buildV8Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v8.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 8; i++ {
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
			VALUES ('repo-v8', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO backups
			(id, name, repo_id, sources, excludes, tags, retention, schedule_json, managed_by, created_at, updated_at)
			VALUES ('backup-v8', 'legacy-backup', 'repo-v8', '["/srv/data"]', '[]', '[]', '{}', '{}', 'ui', 10, 20)`,
		`INSERT INTO runs
			(id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
			VALUES ('run-v8', 'backup-v8', 'repo-v8', 'backup', 'completed', 0, 'snap-v8', '{}', '', 100, 200)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v8 data error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV9CreatesOwnerSettingsAndRunLogs(t *testing.T) {
	t.Parallel()
	raw, path := buildV8Database(t)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v8 database error = %v", err)
	}
	s, err := Open(context.Background(), path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v8 error = %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 14 {
		t.Fatalf("len(migrations) = %d, want 14", len(migrations))
	}
	for _, table := range []string{"owner_account", "owner_sessions", "app_settings", "run_logs"} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
			t.Fatalf("table %q missing: %v", table, err)
		}
	}
	for _, tc := range []struct{ table, column string }{
		{"owner_account", "id"}, {"owner_account", "username"}, {"owner_account", "password_hash"},
		{"owner_account", "created_at"}, {"owner_account", "updated_at"},
		{"owner_sessions", "id"}, {"owner_sessions", "token_hash"}, {"owner_sessions", "expires_at"}, {"owner_sessions", "created_at"},
		{"app_settings", "key"}, {"app_settings", "value"}, {"app_settings", "updated_at"},
		{"run_logs", "run_id"}, {"run_logs", "content"}, {"run_logs", "size_bytes"}, {"run_logs", "created_at"},
	} {
		if !tableHasColumn(t, s, tc.table, tc.column) {
			t.Fatalf("%s.%s missing", tc.table, tc.column)
		}
	}
	// Single-row invariant and FK cascade.
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO owner_account (id, username, password_hash, created_at, updated_at) VALUES (2, 'x', 'h', 't', 't')`); err == nil {
		t.Fatal("owner_account allowed id != 1")
	}
	if _, err := s.PutRunLog(ctx, "run-v8", "legacy log"); err != nil {
		t.Fatalf("PutRunLog(legacy run) error = %v", err)
	}
	if err := s.DeleteRepository(ctx, "repo-v8"); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteRepository(referenced) error = %v, want ErrConflict", err)
	}
	if err := s.DeleteBackup(ctx, "backup-v8"); err != nil {
		t.Fatalf("DeleteBackup() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, "repo-v8"); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetRunLog(ctx, "run-v8"); err == nil {
		t.Fatal("run_logs row survived run/repository cascade delete")
	}
	assertForeignKeyCheckClean(t, s)
}

func TestMigrationV9IsIdempotent(t *testing.T) {
	t.Parallel()
	raw, _ := buildV8Database(t)
	defer raw.Close()
	ctx := context.Background()
	v9 := migrations[8]
	for range 2 {
		for _, stmt := range v9.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("apply v9 statement error = %v\nquery: %s", err, stmt)
			}
		}
		if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 9`); err != nil {
			t.Fatalf("set user_version 9: %v", err)
		}
	}
}
