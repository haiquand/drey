package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// buildV9Database creates a real v9 database with every prior migration and
// hook applied.
func buildV9Database(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v9.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 9; i++ {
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
	return raw, path
}

func TestMigrationV10CreatesOwnerAPITokens(t *testing.T) {
	t.Parallel()
	raw, path := buildV9Database(t)
	if err := raw.Close(); err != nil {
		t.Fatalf("close v9 database error = %v", err)
	}
	s, err := Open(context.Background(), path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v9 error = %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	for _, column := range []string{
		"id", "name", "token_prefix", "token_fingerprint", "token_hash",
		"last_used_at", "revoked_at", "created_at",
	} {
		if !tableHasColumn(t, s, "owner_api_tokens", column) {
			t.Fatalf("owner_api_tokens.%s missing", column)
		}
	}
	token, plaintext, err := s.CreateOwnerAPIToken(ctx, "automation")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken() error = %v", err)
	}
	if token.ID == "" || token.Name != "automation" || token.CreatedAt.IsZero() {
		t.Fatalf("token = %+v", token)
	}
	if plaintext == "" {
		t.Fatal("plaintext token is empty")
	}
	assertForeignKeyCheckClean(t, s)
}

func TestMigrationV10IsIdempotent(t *testing.T) {
	t.Parallel()
	raw, _ := buildV9Database(t)
	defer raw.Close()
	ctx := context.Background()
	v10 := migrations[9]
	for range 2 {
		for _, stmt := range v10.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("apply v10 statement error = %v\nquery: %s", err, stmt)
			}
		}
		if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 10`); err != nil {
			t.Fatalf("set user_version 10: %v", err)
		}
	}
}
