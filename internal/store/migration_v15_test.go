package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV14DatabaseForV15(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v14.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 14; i++ {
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
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 14`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v14: %v", err)
	}
	seed := []string{
		`INSERT INTO repositories (id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		 VALUES ('repo-v14', 'repo-v14', 'local', '/srv/repo-v14', 'ui', 'init', x'01', 1, 1)`,
		`INSERT INTO sources (id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
		 VALUES ('src-v14', 'primary-source', '["/data"]', '[]', 'ui', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO sources (id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
		 VALUES ('src-v14-new', 'replacement-source', '["/other"]', '[]', 'ui', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO backups (id, name, repo_id, source_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
		 VALUES ('bk-with-src', 'bk-with-src', 'repo-v14', 'src-v14', '["/data"]', '[]', '[]', '{}', '{}', 1, 1)`,
		`INSERT INTO backups (id, name, repo_id, source_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
		 VALUES ('bk-inline', 'bk-inline', 'repo-v14', NULL, '["/inline"]', '[]', '[]', '{}', '{}', 1, 1)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-backup-src', 'bk-with-src', 'repo-v14', 'backup', 'completed', 0, 'snap-1', '{}', '', 10, 20)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-backup-inline', 'bk-inline', 'repo-v14', 'backup', 'completed', 0, 'snap-2', '{}', '', 11, 21)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-backup-orphan', NULL, 'repo-v14', 'backup', 'completed', 0, 'snap-3', '{}', '', 12, 22)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-check', 'bk-with-src', 'repo-v14', 'check', 'completed', 0, '', '{}', '', 13, 23)`,
		`INSERT INTO runs (id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
		 VALUES ('run-unlock', NULL, 'repo-v14', 'unlock', 'completed', 0, '', '{}', '', 14, 24)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v14 error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV15BackfillsSourceNameAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV14DatabaseForV15(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v14 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 15 {
		t.Fatalf("len(migrations) = %d, want 15", len(migrations))
	}
	if !tableHasColumn(t, s, "runs", "source_name") {
		t.Fatal("runs.source_name column missing after v15")
	}

	want := map[string]string{
		"run-backup-src":    "primary-source",
		"run-backup-inline": "",
		"run-backup-orphan": "",
		"run-check":         "",
		"run-unlock":        "",
	}
	for runID, wantName := range want {
		run, err := s.GetRun(ctx, runID)
		if err != nil {
			t.Fatalf("GetRun(%s) error = %v", runID, err)
		}
		if run.SourceName != wantName {
			t.Fatalf("run %s SourceName = %q, want %q", runID, run.SourceName, wantName)
		}
	}

	// Mutate both source name and inline backup binding, then re-run v15 twice
	// to prove idempotency: existing values must not be overwritten and empty
	// historical inline runs must not be retroactively backfilled.
	if _, err := s.db.ExecContext(ctx, `UPDATE sources SET name = 'renamed-source' WHERE id = 'src-v14'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE backups SET source_id = 'src-v14-new' WHERE id = 'bk-inline'`); err != nil {
		t.Fatal(err)
	}
	v15 := migrations[14]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := v15.data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("re-run v15 data hook error = %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for runID, wantName := range want {
		run, err := s.GetRun(ctx, runID)
		if err != nil {
			t.Fatalf("GetRun(%s) after rerun error = %v", runID, err)
		}
		if run.SourceName != wantName {
			t.Fatalf("run %s SourceName after rerun = %q, want %q", runID, run.SourceName, wantName)
		}
	}
}
