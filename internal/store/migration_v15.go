package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV15Data adds runs.source_name to freeze the backup source name at run
// creation time, then backfills existing backup runs from their current
// backup_id -> source_id -> sources.name link. Re-running the hook is safe:
// addColumnIfMissing is idempotent and the backfill only executes on the
// upgrade that introduces the column.
func migrateV15Data(ctx context.Context, tx *sql.Tx) error {
	existed, err := tableColumnExists(ctx, tx, "runs", "source_name")
	if err != nil {
		return fmt.Errorf("store: migration v15 inspect runs.source_name: %w", err)
	}
	if err := addColumnIfMissing(ctx, tx, "runs", "source_name",
		`ALTER TABLE runs ADD COLUMN source_name TEXT NOT NULL DEFAULT ''`); err != nil {
		return ErrInvalidPrefix(err, "migration v15 runs source_name")
	}
	if existed {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs
		SET source_name = COALESCE((
			SELECT s.name
			FROM backups b
			JOIN sources s ON s.id = b.source_id
			WHERE b.id = runs.backup_id
		), '')
		WHERE operation = 'backup'
			AND trim(source_name) = ''
			AND backup_id IS NOT NULL`); err != nil {
		return fmt.Errorf("store: migration v15 backfill runs.source_name: %w", err)
	}
	return nil
}
