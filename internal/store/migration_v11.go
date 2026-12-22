package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

// migrateV11Data evolves the backup summary cache columns and decouples Git
// credentials into git_providers. Every statement is guarded so re-running the
// data hook is idempotent.
func migrateV11DataWithStore(ctx context.Context, tx *sql.Tx, s *Store) error {
	var key *secret.Key
	if s != nil {
		key = s.key
	}
	return migrateV11Data(ctx, tx, key)
}

func migrateV11Data(ctx context.Context, tx *sql.Tx, key *secret.Key) error {
	backupColumns := []struct {
		name  string
		alter string
	}{
		{"last_run_id", `ALTER TABLE backups ADD COLUMN last_run_id TEXT`},
		{"last_run_status", `ALTER TABLE backups ADD COLUMN last_run_status TEXT NOT NULL DEFAULT 'never_run'`},
		{"last_snapshot_id", `ALTER TABLE backups ADD COLUMN last_snapshot_id TEXT NOT NULL DEFAULT ''`},
		{"last_snapshot_size", `ALTER TABLE backups ADD COLUMN last_snapshot_size INTEGER NOT NULL DEFAULT 0`},
		{"last_run_at", `ALTER TABLE backups ADD COLUMN last_run_at INTEGER`},
	}
	for _, column := range backupColumns {
		if err := addColumnIfMissing(ctx, tx, "backups", column.name, column.alter); err != nil {
			return err
		}
	}
	if err := addColumnIfMissing(ctx, tx, "git_syncs", "provider_id",
		`ALTER TABLE git_syncs ADD COLUMN provider_id TEXT REFERENCES git_providers(id) ON DELETE RESTRICT`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_git_syncs_provider_id ON git_syncs(provider_id)`); err != nil {
		return fmt.Errorf("store: create git_syncs provider index: %w", err)
	}
	if err := rebuildJobStepRunsForHTTP(ctx, tx); err != nil {
		return err
	}
	if err := backfillBackupRunSummaries(ctx, tx); err != nil {
		return err
	}
	return backfillGitProviders(ctx, tx, key)
}

// rebuildJobStepRunsForHTTP widens the job_step_runs.action CHECK to include
// the inline HTTP step action while preserving rows, foreign keys and indexes.
func rebuildJobStepRunsForHTTP(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`DROP TABLE IF EXISTS job_step_runs_v11`,
		`CREATE TABLE job_step_runs_v11 (
			id                TEXT PRIMARY KEY,
			job_run_id        TEXT NOT NULL REFERENCES job_runs(id) ON DELETE CASCADE,
			step_id           TEXT NOT NULL CHECK (length(trim(step_id)) > 0),
			action            TEXT NOT NULL CHECK (action IN ('plan', 'backup', 'check', 'forget', 'approval', 'http')),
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
		`INSERT INTO job_step_runs_v11 (
			id, job_run_id, step_id, action, status, attempt, run_id,
			output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
		) SELECT
			id, job_run_id, step_id, action, status, attempt, run_id,
			output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
		FROM job_step_runs`,
		`DROP TABLE job_step_runs`,
		`ALTER TABLE job_step_runs_v11 RENAME TO job_step_runs`,
		`CREATE INDEX IF NOT EXISTS idx_job_step_runs_status ON job_step_runs(status)`,
		`CREATE INDEX IF NOT EXISTS idx_job_step_runs_run_id ON job_step_runs(run_id)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migration v11 rebuild job_step_runs: %w", err)
		}
	}
	return nil
}

func backfillBackupRunSummaries(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM backups WHERE last_run_id IS NULL ORDER BY id`)
	if err != nil {
		return fmt.Errorf("store: migration v11 read backups: %w", err)
	}
	var backupIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: migration v11 scan backup: %w", err)
		}
		backupIDs = append(backupIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("store: migration v11 iterate backups: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("store: migration v11 close backups: %w", err)
	}
	for _, backupID := range backupIDs {
		var (
			runID      string
			status     string
			snapshotID string
			summary    string
			startedAt  int64
		)
		err := tx.QueryRowContext(ctx, `SELECT id, status, snapshot_id, summary_json, started_at
			FROM runs WHERE backup_id = ?
			ORDER BY started_at DESC, id DESC LIMIT 1`, backupID).
			Scan(&runID, &status, &snapshotID, &summary, &startedAt)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: migration v11 read latest run for backup %q: %w", backupID, err)
		}
		trimmedSnapshot := strings.TrimSpace(snapshotID)
		snapshotSize := int64(0)
		if trimmedSnapshot != "" {
			snapshotSize = summarySnapshotSize(summary)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE backups
			SET last_run_id = ?, last_run_status = ?, last_snapshot_id = ?, last_snapshot_size = ?, last_run_at = ?
			WHERE id = ? AND last_run_id IS NULL`,
			runID, strings.TrimSpace(status), trimmedSnapshot, snapshotSize, startedAt, backupID,
		); err != nil {
			return fmt.Errorf("store: migration v11 backfill backup %q: %w", backupID, err)
		}
	}
	return nil
}

func backfillGitProviders(ctx context.Context, tx *sql.Tx, key *secret.Key) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, repo_url, auth_type, auth_secret_sealed, created_at, updated_at
		FROM git_syncs
		WHERE (provider_id IS NULL OR length(trim(provider_id)) = 0)
			AND auth_secret_sealed IS NOT NULL AND length(auth_secret_sealed) > 0
		ORDER BY id`)
	if err != nil {
		return fmt.Errorf("store: migration v11 read git syncs: %w", err)
	}
	type syncAuth struct {
		id, name, repoURL, authType, createdAt, updatedAt string
		ciphertext                                        []byte
	}
	var pending []syncAuth
	for rows.Next() {
		var auth syncAuth
		if err := rows.Scan(&auth.id, &auth.name, &auth.repoURL, &auth.authType, &auth.ciphertext, &auth.createdAt, &auth.updatedAt); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: migration v11 scan git sync: %w", err)
		}
		pending = append(pending, auth)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("store: migration v11 iterate git syncs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("store: migration v11 close git syncs: %w", err)
	}
	now := time.Now().UTC()
	for _, auth := range pending {
		providerID, err := newID()
		if err != nil {
			return fmt.Errorf("store: migration v11 provider id: %w", err)
		}
		providerCiphertext := auth.ciphertext
		if len(providerCiphertext) > 0 {
			if key == nil {
				// Key-less callers (unit tests/schema-only paths) cannot
				// re-seal; keep the legacy ciphertext explicitly.
				providerCiphertext = auth.ciphertext
			} else {
				// Re-seal copied sync credentials under the provider's own
				// purpose and AAD so later sync secret rotation/clearing cannot
				// break provider decryption. Failure is loud: silently copying
				// a legacy ciphertext would hide future decryption breakage.
				plaintext, decryptErr := key.DecryptWithContext(secret.Ciphertext(providerCiphertext), gitSyncAuthSecretPurpose, auth.id)
				if decryptErr != nil {
					return fmt.Errorf("store: migration v11 decrypt legacy secret for sync %q: %w", auth.id, decryptErr)
				}
				resealed, sealErr := key.EncryptWithContext(plaintext, gitProviderAuthSecretPurpose, providerID)
				if sealErr != nil {
					return fmt.Errorf("store: migration v11 reseal provider secret for sync %q: %w", auth.id, sealErr)
				}
				providerCiphertext = []byte(resealed)
			}
		}
		providerName := strings.TrimSpace(auth.name)
		if providerName == "" {
			providerName = "git-sync-" + auth.id
		}
		name := providerName
		for suffix := 0; ; suffix++ {
			var existingID string
			err := tx.QueryRowContext(ctx, `SELECT id FROM git_providers WHERE name = ?`, name).Scan(&existingID)
			if err == sql.ErrNoRows {
				break
			}
			if err != nil {
				return fmt.Errorf("store: migration v11 lookup provider name %q: %w", name, err)
			}
			suffix++
			name = fmt.Sprintf("%s-%s", providerName, auth.id)
			if suffix > 0 {
				name = fmt.Sprintf("%s-%s-%d", providerName, auth.id, suffix)
			}
		}
		createdAt := strings.TrimSpace(auth.createdAt)
		if createdAt == "" {
			createdAt = formatTextTimestamp(now)
		}
		updatedAt := strings.TrimSpace(auth.updatedAt)
		if updatedAt == "" {
			updatedAt = createdAt
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO git_providers
			(id, name, provider_type, base_url, auth_type, auth_secret_sealed, created_at, updated_at)
			VALUES (?, ?, 'generic', ?, ?, ?, ?, ?)`,
			providerID, name, gitProviderBaseURL(auth.repoURL), auth.authType, providerCiphertext, createdAt, updatedAt,
		); err != nil {
			return fmt.Errorf("store: migration v11 insert provider for sync %q: %w", auth.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE git_syncs SET provider_id = ? WHERE id = ?`, providerID, auth.id); err != nil {
			return fmt.Errorf("store: migration v11 bind sync %q to provider: %w", auth.id, err)
		}
	}
	return nil
}

func gitProviderBaseURL(repoURL string) string {
	raw := strings.TrimSpace(repoURL)
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		return parsed.Scheme + "://" + parsed.Host
	}
	return raw
}
