package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateV16Data adds sources.agent_id so execution host ownership lives on
// the Source (empty string means Local Server; non-empty references agents.id).
// Re-running the hook is safe: addColumnIfMissing and CREATE INDEX IF NOT
// EXISTS are idempotent and existing rows keep their values.
func migrateV16Data(ctx context.Context, tx *sql.Tx) error {
	if err := addColumnIfMissing(ctx, tx, "sources", "agent_id",
		`ALTER TABLE sources ADD COLUMN agent_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return ErrInvalidPrefix(err, "migration v16 sources agent_id")
	}
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_sources_agent_id ON sources(agent_id)`); err != nil {
		return fmt.Errorf("store: migration v16 create idx_sources_agent_id: %w", err)
	}
	return nil
}
