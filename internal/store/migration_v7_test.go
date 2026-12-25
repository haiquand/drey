package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// buildV6Database creates a real v6 database with every migration hook applied
// and seeds legacy repository/backup/run rows that predate agents.
func buildV6Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v6.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 6; i++ {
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
			VALUES ('repo-v6', 'legacy', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO sources
			(id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
			VALUES ('source-v6', 'legacy-source', '["/srv/data"]', '[]', 'ui', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO backups
			(id, name, repo_id, source_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at)
			VALUES ('backup-v6', 'legacy-backup', 'repo-v6', 'source-v6', '["/srv/data"]', '[]', '["nightly"]', '{}', '{}', 10, 20)`,
		`INSERT INTO runs
			(id, backup_id, repo_id, operation, status, exit_code, snapshot_id, summary_json, error_msg, started_at, finished_at)
			VALUES ('run-v6', 'backup-v6', 'repo-v6', 'backup', 'completed', 0, 'snap-v6', '{}', '', 100, 200)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v6 data error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV7UpgradesFromV6AndEnforcesFKs(t *testing.T) {
	t.Parallel()
	raw, path := buildV6Database(t)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v6 database error = %v", err)
	}

	s, err := Open(context.Background(), path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v6 error = %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 16 {
		t.Fatalf("len(migrations) = %d, want 16", len(migrations))
	}

	for _, column := range []string{
		"id", "name", "token_prefix", "token_fingerprint", "token_hash",
		"hostname", "os", "arch", "version", "last_seen_at", "revoked_at",
		"created_at", "updated_at",
	} {
		if !tableHasColumn(t, s, "agents", column) {
			t.Fatalf("agents.%s missing", column)
		}
	}
	for _, column := range []string{"id", "agent_id", "repo_id", "permission", "created_at"} {
		if !tableHasColumn(t, s, "agent_repo_grants", column) {
			t.Fatalf("agent_repo_grants.%s missing", column)
		}
	}
	if !tableHasColumn(t, s, "backups", "agent_id") {
		t.Fatal("backups.agent_id missing")
	}
	if !tableHasColumn(t, s, "runs", "agent_id") {
		t.Fatal("runs.agent_id missing")
	}
	for _, index := range []string{
		"idx_agent_repo_grants_agent_id",
		"idx_agent_repo_grants_repo_id",
		"idx_backups_agent_id",
		"idx_runs_agent_id",
	} {
		var name string
		if err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name); err != nil {
			t.Fatalf("index %q missing: %v", index, err)
		}
	}

	// Existing rows survive the v6 -> v7 upgrade with NULL agent attribution.
	backup, err := s.GetBackup(ctx, "backup-v6")
	if err != nil {
		t.Fatalf("GetBackup(legacy) error = %v", err)
	}
	if backup.Name != "legacy-backup" || backup.AgentID != "" || backup.SourceID != "source-v6" {
		t.Fatalf("migrated backup = %+v", backup)
	}
	run, err := s.GetRun(ctx, "run-v6")
	if err != nil {
		t.Fatalf("GetRun(legacy) error = %v", err)
	}
	if run.AgentID != "" || run.SnapshotID != "snap-v6" {
		t.Fatalf("migrated run = %+v", run)
	}
	var rawAgentID sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT agent_id FROM backups WHERE id = 'backup-v6'`).Scan(&rawAgentID); err != nil {
		t.Fatalf("read migrated backups.agent_id error = %v", err)
	}
	if rawAgentID.Valid {
		t.Fatalf("migrated backups.agent_id = %q, want NULL", rawAgentID.String)
	}

	// Binding an agent to a backup protects it from deletion; grants of an
	// unbound agent cascade when that agent is deleted.
	boundAgent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "bound-agent"})
	if err != nil {
		t.Fatalf("CreateAgent(bound) error = %v", err)
	}
	agentID := boundAgent.ID
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{AgentID: &agentID}); err != nil {
		t.Fatalf("UpdateBackup(bind agent) error = %v", err)
	}
	if err := s.DeleteAgent(ctx, boundAgent.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteAgent(bound) error = %v, want ErrConflict", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, boundAgent.ID); err == nil {
		t.Fatal("direct DELETE of backup-bound agent succeeded")
	}

	unbound, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "unbound-agent"})
	if err != nil {
		t.Fatalf("CreateAgent(unbound) error = %v", err)
	}
	if _, err := s.UpsertGrant(ctx, UpsertGrantParams{AgentID: unbound.ID, RepoID: "repo-v6"}); err != nil {
		t.Fatalf("UpsertGrant() error = %v", err)
	}
	if err := s.DeleteAgent(ctx, unbound.ID); err != nil {
		t.Fatalf("DeleteAgent(unbound) error = %v", err)
	}
	if _, err := s.GetGrant(ctx, unbound.ID, "repo-v6"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetGrant(after delete) error = %v, want ErrNotFound", err)
	}
	assertForeignKeyCheckClean(t, s)
}

func TestMigrationV7IsIdempotent(t *testing.T) {
	t.Parallel()
	raw, _ := buildV6Database(t)
	defer raw.Close()
	ctx := context.Background()
	v7 := migrations[6]
	run := func() {
		t.Helper()
		for _, stmt := range v7.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("apply v7 statement error = %v\nquery: %s", err, stmt)
			}
		}
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin v7 data hook: %v", err)
		}
		if err := v7.data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("run v7 data hook: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit v7 data hook: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 7`); err != nil {
			t.Fatalf("set user_version 7: %v", err)
		}
	}
	// Applying the same v7 upgrade statements and data hook twice must succeed
	// without duplicating columns, tables or indexes.
	run()
	run()

	var columns int
	if err := raw.QueryRowContext(ctx,
		`SELECT count(*) FROM pragma_table_info('backups') WHERE name = 'agent_id'`).Scan(&columns); err != nil {
		t.Fatalf("count backups.agent_id error = %v", err)
	}
	if columns != 1 {
		t.Fatalf("backups.agent_id column count = %d, want 1", columns)
	}
	if err := raw.QueryRowContext(ctx,
		`SELECT count(*) FROM pragma_table_info('runs') WHERE name = 'agent_id'`).Scan(&columns); err != nil {
		t.Fatalf("count runs.agent_id error = %v", err)
	}
	if columns != 1 {
		t.Fatalf("runs.agent_id column count = %d, want 1", columns)
	}
}
