package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV13DatabaseForV14(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v13.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 13; i++ {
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
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 13`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v13: %v", err)
	}
	seed := []string{
		`INSERT INTO repositories (id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		 VALUES ('repo-v13', 'repo-v13', 'local', '/srv/repo-v13', 'ui', 'init', x'01', 1, 1)`,
		`INSERT INTO agents (id, name, token_prefix, token_fingerprint, token_hash, created_at, updated_at)
		 VALUES ('agent-v13', 'agent-v13', 'drey_ag_abc', 'fp', 'hash-v13', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO agent_repo_grants (id, agent_id, repo_id, permission, created_at)
		 VALUES ('grant-full', 'agent-v13', 'repo-v13', 'full', '2026-01-01T00:00:00Z')`,
		`INSERT INTO agent_repo_grants (id, agent_id, repo_id, permission, created_at)
		 VALUES ('grant-append', 'agent-v13', 'repo-v13', 'append_only', '2026-01-01T00:00:00Z')`,
	}
	// The UNIQUE(agent_id, repo_id) constraint prevents two grants for the same
	// pair; keep only the legacy full row so it must be normalized in place.
	seed = seed[:3]
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v13 error = %v\nquery: %s", err, stmt)
		}
	}
	return raw, path
}

func TestMigrationV14NormalizesLegacyFullGrantsAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV13DatabaseForV14(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v13 error = %v", err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	grant, err := s.GetGrant(ctx, "agent-v13", "repo-v13")
	if err != nil {
		t.Fatalf("GetGrant() error = %v", err)
	}
	if grant.Permission != GrantPermissionAppendOnly {
		t.Fatalf("legacy full grant migrated to %q, want append_only", grant.Permission)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE agent_repo_grants SET permission = 'full' WHERE id = 'grant-full'`); err == nil {
		t.Fatal("v14 table still accepts full permission")
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_repo_grants (id, agent_id, repo_id, permission, created_at)
		 VALUES ('grant-full-2', 'agent-v13', 'repo-v13', 'full', '2026-01-01T00:00:00Z')`); err == nil {
		t.Fatal("v14 table accepted a new full grant")
	}

	// Re-running the v14 statements must be safe and preserve rows.
	v14 := migrations[13]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, stmt := range v14.statements {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				t.Fatalf("re-run v14 statement error = %v\nquery: %s", err, stmt)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetGrant(ctx, "agent-v13", "repo-v13")
	if err != nil {
		t.Fatalf("GetGrant(after rerun) error = %v", err)
	}
	if after.Permission != GrantPermissionAppendOnly || after.ID != grant.ID {
		t.Fatalf("grant after idempotent rerun = %+v, want %+v", after, grant)
	}
}
