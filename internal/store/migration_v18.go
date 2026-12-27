package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV18Data widens job_step_runs.action CHECK constraint to include
// 'copy' so Job runs with `uses: copy` steps can be persisted cleanly.
// Re-running the hook is safe and preserves all rows, foreign keys, and indexes.
func migrateV18Data(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`DROP TABLE IF EXISTS job_step_runs_v18`,
		`CREATE TABLE job_step_runs_v18 (
			id                TEXT PRIMARY KEY,
			job_run_id        TEXT NOT NULL REFERENCES job_runs(id) ON DELETE CASCADE,
			step_id           TEXT NOT NULL CHECK (length(trim(step_id)) > 0),
			action            TEXT NOT NULL CHECK (action IN ('plan', 'backup', 'check', 'forget', 'approval', 'http', 'copy')),
			status            TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'skipped', 'timed_out', 'canceled', 'interrupted')),
			attempt           INTEGER NOT NULL DEFAULT 1 CHECK (attempt > 0),
			run_id            TEXT REFERENCES runs(id) ON DELETE SET NULL,
			output_json       TEXT NOT NULL DEFAULT '{}',
			approval_deadline INTEGER,
			approved_by       TEXT NOT NULL DEFAULT '',
			error_msg         TEXT NOT NULL DEFAULT '',
			started_at        INTEGER,
			finished_at       INTEGER,
			UNIQUE (job_run_id, step_id)
		)`,
		`INSERT INTO job_step_runs_v18 (
			id, job_run_id, step_id, action, status, attempt, run_id,
			output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
		) SELECT
			id, job_run_id, step_id, action, status, attempt, run_id,
			output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
		FROM job_step_runs`,
		`DROP TABLE job_step_runs`,
		`ALTER TABLE job_step_runs_v18 RENAME TO job_step_runs`,
		`CREATE INDEX IF NOT EXISTS idx_job_step_runs_status ON job_step_runs(status)`,
		`CREATE INDEX IF NOT EXISTS idx_job_step_runs_run_id ON job_step_runs(run_id)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migration v18 rebuild job_step_runs: %w", err)
		}
	}
	return nil
}
