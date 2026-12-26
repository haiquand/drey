package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV17DatabaseForV18(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v17.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 17; i++ {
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
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 17`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v17: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO job_runs (id, run_number, trigger, status, started_at)
		VALUES ('jr-v17', 1, 'manual', 'running', 1000)`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed v17 job_run error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO job_step_runs (id, job_run_id, step_id, action, status, attempt)
		VALUES ('jsr-v17', 'jr-v17', 'step-a', 'backup', 'completed', 1)`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed v17 job_step_run error = %v", err)
	}
	return raw, path
}

func TestMigrationV18AllowsCopyActionAndPreservesRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV17DatabaseForV18(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v17 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 18 {
		t.Fatalf("len(migrations) = %d, want 18", len(migrations))
	}
	// Existing row preserved.
	var action string
	if err := s.db.QueryRowContext(ctx, `SELECT action FROM job_step_runs WHERE id = 'jsr-v17'`).Scan(&action); err != nil || action != "backup" {
		t.Fatalf("legacy step action = %q, %v, want backup", action, err)
	}
	// New 'copy' action accepted.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO job_step_runs (id, job_run_id, step_id, action, status, attempt)
		VALUES ('jsr-copy', 'jr-v17', 'step-copy', 'copy', 'pending', 1)`); err != nil {
		t.Fatalf("insert copy job_step_run error = %v", err)
	}
	// Invalid action still rejected.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO job_step_runs (id, job_run_id, step_id, action, status, attempt)
		VALUES ('jsr-bad', 'jr-v17', 'step-bad', 'bogus', 'pending', 1)`); err == nil {
		t.Fatal("expected CHECK constraint error for invalid job_step_runs.action")
	}
	// Re-running v18 is idempotent and preserves both rows.
	v18 := migrations[17]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := v18.data(ctx, tx); err != nil {
		_ = tx.Rollback()
		t.Fatalf("re-run v18 error = %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM job_step_runs`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("job_step_runs count after rerun = %d, %v, want 2", count, err)
	}
}
