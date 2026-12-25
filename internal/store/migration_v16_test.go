package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV15DatabaseForV16(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v15.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 15; i++ {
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
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 15`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v15: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO sources (id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
		VALUES ('src-v15', 'legacy-source', '["/data"]', '[]', 'ui', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed v15 source error = %v", err)
	}
	return raw, path
}

func tableHasIndex(t *testing.T, s *Store, table, index string) bool {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `PRAGMA index_list(`+table+`)`)
	if err != nil {
		t.Fatalf("PRAGMA index_list(%s) error = %v", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			seq     int
			name    string
			unique  int
			origin  string
			partial int
		)
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			t.Fatalf("scan index_list(%s) error = %v", table, err)
		}
		if name == index {
			return true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate index_list(%s) error = %v", table, err)
	}
	return false
}

func TestMigrationV16FreshDatabase(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 16 {
		t.Fatalf("len(migrations) = %d, want 16", len(migrations))
	}
	if !tableHasColumn(t, s, "sources", "agent_id") {
		t.Fatal("sources.agent_id column missing on fresh database")
	}
	if !tableHasIndex(t, s, "sources", "idx_sources_agent_id") {
		t.Fatal("idx_sources_agent_id index missing on fresh database")
	}
}

func TestMigrationV16UpgradesV15AndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV15DatabaseForV16(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v15 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if !tableHasColumn(t, s, "sources", "agent_id") {
		t.Fatal("sources.agent_id column missing after v16")
	}
	if !tableHasIndex(t, s, "sources", "idx_sources_agent_id") {
		t.Fatal("idx_sources_agent_id index missing after v16")
	}

	legacy, err := s.GetSource(ctx, "src-v15")
	if err != nil {
		t.Fatalf("GetSource(src-v15) error = %v", err)
	}
	if legacy.AgentID != "" {
		t.Fatalf("legacy source AgentID = %q, want empty string", legacy.AgentID)
	}

	agent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "v16-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSource(ctx, legacy.ID, UpdateSourceParams{AgentID: &agent.ID}); err != nil {
		t.Fatal(err)
	}

	// Re-run v16 twice: idempotent and must preserve existing agent_id values.
	v16 := migrations[15]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := v16.data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("re-run v16 data hook error = %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetSource(ctx, "src-v15")
	if err != nil {
		t.Fatalf("GetSource(src-v15) after rerun error = %v", err)
	}
	if after.AgentID != agent.ID {
		t.Fatalf("source AgentID after rerun = %q, want %q", after.AgentID, agent.ID)
	}
}
