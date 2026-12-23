package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV12Data adds the passive repository health cache, external REST Basic
// Auth credential columns and RepoToken.last_used_at. Every statement is
// guarded with addColumnIfMissing so the hook is idempotent when re-run.
func migrateV12Data(ctx context.Context, tx *sql.Tx) error {
	repoColumns := []struct {
		name  string
		alter string
	}{
		{"rest_username", `ALTER TABLE repositories ADD COLUMN rest_username TEXT NOT NULL DEFAULT ''`},
		{"rest_password_sealed", `ALTER TABLE repositories ADD COLUMN rest_password_sealed BLOB`},
		{"used_bytes", `ALTER TABLE repositories ADD COLUMN used_bytes INTEGER NOT NULL DEFAULT 0`},
		{"snapshot_count", `ALTER TABLE repositories ADD COLUMN snapshot_count INTEGER NOT NULL DEFAULT 0`},
		{"last_status", `ALTER TABLE repositories ADD COLUMN last_status TEXT NOT NULL DEFAULT 'never_checked' CHECK (last_status IN ('never_checked', 'healthy', 'unreachable'))`},
		{"last_error", `ALTER TABLE repositories ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`},
		{"last_checked_at", `ALTER TABLE repositories ADD COLUMN last_checked_at TEXT`},
	}
	for _, column := range repoColumns {
		if err := addColumnIfMissing(ctx, tx, "repositories", column.name, column.alter); err != nil {
			return fmt.Errorf("store: migration v12 repositories: %w", err)
		}
	}
	if err := addColumnIfMissing(ctx, tx, "repo_tokens", "last_used_at",
		`ALTER TABLE repo_tokens ADD COLUMN last_used_at TEXT`); err != nil {
		return fmt.Errorf("store: migration v12 repo_tokens: %w", err)
	}
	return nil
}
