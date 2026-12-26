package store

import (
	"context"
	"database/sql"
)

// migrateV17Data adds restic exclusion, boundary, and runtime tuning columns
// to backups (sources is intentionally unchanged). Re-running the hook is safe:
// addColumnIfMissing is idempotent and existing rows keep their values while
// receiving the column defaults.
func migrateV17Data(ctx context.Context, tx *sql.Tx) error {
	columns := []struct {
		name  string
		alter string
	}{
		{"iexcludes", `ALTER TABLE backups ADD COLUMN iexcludes TEXT NOT NULL DEFAULT '[]'`},
		{"exclude_files", `ALTER TABLE backups ADD COLUMN exclude_files TEXT NOT NULL DEFAULT '[]'`},
		{"exclude_caches", `ALTER TABLE backups ADD COLUMN exclude_caches INTEGER NOT NULL DEFAULT 0 CHECK (exclude_caches IN (0, 1))`},
		{"exclude_if_present", `ALTER TABLE backups ADD COLUMN exclude_if_present TEXT NOT NULL DEFAULT '[]'`},
		{"exclude_larger_than", `ALTER TABLE backups ADD COLUMN exclude_larger_than TEXT NOT NULL DEFAULT ''`},
		{"one_file_system", `ALTER TABLE backups ADD COLUMN one_file_system INTEGER NOT NULL DEFAULT 0 CHECK (one_file_system IN (0, 1))`},
		{"host", `ALTER TABLE backups ADD COLUMN host TEXT NOT NULL DEFAULT ''`},
		{"compression", `ALTER TABLE backups ADD COLUMN compression TEXT NOT NULL DEFAULT 'auto' CHECK (compression IN ('auto', 'off', 'max'))`},
		{"skip_if_unchanged", `ALTER TABLE backups ADD COLUMN skip_if_unchanged INTEGER NOT NULL DEFAULT 0 CHECK (skip_if_unchanged IN (0, 1))`},
		{"limit_upload", `ALTER TABLE backups ADD COLUMN limit_upload INTEGER NOT NULL DEFAULT 0 CHECK (limit_upload >= 0)`},
		{"limit_download", `ALTER TABLE backups ADD COLUMN limit_download INTEGER NOT NULL DEFAULT 0 CHECK (limit_download >= 0)`},
		{"read_concurrency", `ALTER TABLE backups ADD COLUMN read_concurrency INTEGER NOT NULL DEFAULT 0 CHECK (read_concurrency = 0 OR (read_concurrency >= 1 AND read_concurrency <= 32))`},
	}
	for _, col := range columns {
		if err := addColumnIfMissing(ctx, tx, "backups", col.name, col.alter); err != nil {
			return ErrInvalidPrefix(err, "migration v17 backups "+col.name)
		}
	}
	return nil
}
