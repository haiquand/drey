package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV13Data adds the M6.4 schema columns: owner preferences, PAT expiry,
// git sync webhook/head/SOPS flags and per-job run numbers. Every column add is
// guarded with addColumnIfMissing and the backfills only touch zero/default
// rows, so re-running the hook is idempotent.
func migrateV13Data(ctx context.Context, tx *sql.Tx) error {
	webhookColumnExisted, err := tableColumnExists(ctx, tx, "git_syncs", "webhook_enabled")
	if err != nil {
		return fmt.Errorf("store: migration v13 inspect git_syncs.webhook_enabled: %w", err)
	}
	if err := addColumnIfMissing(ctx, tx, "owner_account", "preferences_json",
		`ALTER TABLE owner_account ADD COLUMN preferences_json TEXT NOT NULL DEFAULT '{}'`); err != nil {
		return ErrInvalidPrefix(err, "migration v13 owner_account preferences_json")
	}
	if err := addColumnIfMissing(ctx, tx, "owner_api_tokens", "expires_at",
		`ALTER TABLE owner_api_tokens ADD COLUMN expires_at TEXT`); err != nil {
		return ErrInvalidPrefix(err, "migration v13 owner_api_tokens expires_at")
	}
	gitSyncColumns := []struct {
		name  string
		alter string
	}{
		{"webhook_enabled", `ALTER TABLE git_syncs ADD COLUMN webhook_enabled INTEGER NOT NULL DEFAULT 0 CHECK (webhook_enabled IN (0, 1))`},
		{"remote_head_sha", `ALTER TABLE git_syncs ADD COLUMN remote_head_sha TEXT NOT NULL DEFAULT ''`},
		{"sops_enabled", `ALTER TABLE git_syncs ADD COLUMN sops_enabled INTEGER NOT NULL DEFAULT 0 CHECK (sops_enabled IN (0, 1))`},
	}
	for _, column := range gitSyncColumns {
		if err := addColumnIfMissing(ctx, tx, "git_syncs", column.name, column.alter); err != nil {
			return ErrInvalidPrefix(err, "migration v13 git_syncs "+column.name)
		}
	}
	if err := addColumnIfMissing(ctx, tx, "job_runs", "run_number",
		`ALTER TABLE job_runs ADD COLUMN run_number INTEGER NOT NULL DEFAULT 0`); err != nil {
		return ErrInvalidPrefix(err, "migration v13 job_runs run_number")
	}

	// Preserve existing webhook behavior on the upgrade that introduces the
	// column: a sync that already had a stored webhook secret stays enabled.
	// Only run the backfill when the column was just added so an explicit
	// later webhook_enabled=false choice is not reversed by an idempotent
	// re-run of this hook.
	if !webhookColumnExisted {
		if _, err := tx.ExecContext(ctx, `UPDATE git_syncs
			SET webhook_enabled = 1
			WHERE webhook_secret_sealed IS NOT NULL`); err != nil {
			return fmt.Errorf("store: migration v13 backfill webhook_enabled: %w", err)
		}
	}

	// Backfill per-job run numbers in chronological order, grouping NULL
	// job_id together (ad-hoc runs) just like a real job id.
	if _, err := tx.ExecContext(ctx, `UPDATE job_runs
		SET run_number = (
			SELECT numbered.rn
			FROM (
				SELECT id,
					ROW_NUMBER() OVER (
						PARTITION BY CASE WHEN job_id IS NULL THEN '__null_job__' ELSE job_id END
						ORDER BY started_at ASC, id ASC
					) AS rn
				FROM job_runs
			) numbered
			WHERE numbered.id = job_runs.id
		)
		WHERE run_number = 0`); err != nil {
		return fmt.Errorf("store: migration v13 backfill job run numbers: %w", err)
	}
	return nil
}

func tableColumnExists(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			name       string
			ctype      string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &defaultV, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, nil
}

// ErrInvalidPrefix wraps an error with migration context without dropping the
// underlying error chain.
func ErrInvalidPrefix(err error, context string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("store: %s: %w", context, err)
}
