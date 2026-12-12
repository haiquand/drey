package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

func testKey(t *testing.T) *secret.Key {
	t.Helper()
	raw := make([]byte, secret.KeySize)
	for i := range raw {
		raw[i] = byte(0x11 + i*7)
	}
	key, err := secret.NewKey(raw)
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	return key
}

func testDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "drey.db")
}

func openTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	path := testDBPath(t)
	allOpts := append([]Option{WithSecretKey(testKey(t))}, opts...)
	s, err := Open(context.Background(), path, allOpts...)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return s
}

func createTestRepo(t *testing.T, s *Store, name string) *Repository {
	t.Helper()
	repository, err := s.CreateRepository(context.Background(), CreateRepositoryParams{
		Name:     name,
		Type:     RepoTypeLocal,
		Location: "/srv/restic/" + name,
		Origin:   RepoOriginInit,
		Password: []byte("correct horse battery staple"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(%q) error = %v", name, err)
	}
	return repository
}

func createTestPlan(t *testing.T, s *Store, repo *Repository, name string) *Plan {
	t.Helper()
	plan, err := s.CreatePlan(context.Background(), CreatePlanParams{
		Name:     name,
		RepoID:   repo.ID,
		Sources:  []string{"/home/drey/docs"},
		Excludes: []string{"*.tmp"},
		Tags:     []string{"nightly"},
		Retention: map[string]any{
			"keep_last":    7,
			"keep_monthly": 6,
		},
	})
	if err != nil {
		t.Fatalf("CreatePlan(%q) error = %v", name, err)
	}
	return plan
}

func TestOpenEnablesWALAndPragmas(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	assertPragma := func(query, want string) {
		t.Helper()
		var got string
		if err := s.db.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatalf("%s error = %v", query, err)
		}
		if got != want {
			t.Fatalf("%s = %q, want %q", query, got, want)
		}
	}
	assertPragma("PRAGMA journal_mode", "wal")
	assertPragma("PRAGMA foreign_keys", "1")
	assertPragma("PRAGMA busy_timeout", "10000")
	assertPragma("PRAGMA synchronous", "1") // NORMAL

	if s.Path() == "" {
		t.Fatal("Path() must not be empty")
	}
	if s.KeyFingerprint() != testKey(t).Fingerprint() {
		t.Fatalf("KeyFingerprint() = %q, want %q", s.KeyFingerprint(), testKey(t).Fingerprint())
	}
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
}

func TestMigrateCreatesSchema(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion() error = %v", err)
	}
	if version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, want %d", version, len(migrations))
	}

	for _, table := range []string{"repositories", "repo_tokens", "plans", "runs"} {
		var name string
		err := s.db.QueryRowContext(ctx,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %q missing: %v", table, err)
		}
	}

	// Migrating again is a no-op.
	applied, err := s.Migrate(ctx)
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if applied != 0 {
		t.Fatalf("Migrate() applied = %d, want 0", applied)
	}
}

func TestMigrationsAreOrdered(t *testing.T) {
	for i, m := range migrations {
		if m.version != i+1 {
			t.Fatalf("migrations[%d].version = %d, want %d (append-only, sequential)", i, m.version, i+1)
		}
		if m.name == "" || len(m.statements) == 0 {
			t.Fatalf("migrations[%d] is incomplete: %+v", i, m)
		}
	}
}

func TestMigrateRejectsNewerSchema(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `PRAGMA user_version = 99`); err != nil {
		t.Fatalf("set user_version error = %v", err)
	}
	if _, err := s.Migrate(ctx); err == nil {
		t.Fatal("Migrate() error = nil, want error for newer schema")
	}
	if got, err := s.SchemaVersion(ctx); err != nil || got != 99 {
		t.Fatalf("SchemaVersion() = %d, %v, want 99", got, err)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := Open(context.Background(), "   "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open(\"   \") error = %v, want ErrInvalid", err)
	}
}

func TestOpenPersistsSchemaAcrossReopens(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "drey.db")

	first, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	repository := createTestRepo(t, first, "main")
	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	second, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() again error = %v", err)
	}
	defer second.Close()

	got, err := second.GetRepository(ctx, repository.ID)
	if err != nil {
		t.Fatalf("GetRepository() after reopen error = %v", err)
	}
	if got.Name != "main" {
		t.Fatalf("repository name after reopen = %q, want main", got.Name)
	}
}

func TestWithClock(t *testing.T) {
	frozen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return frozen }))
	repository := createTestRepo(t, s, "clocked")
	if !repository.CreatedAt.Equal(frozen) {
		t.Fatalf("CreatedAt = %v, want %v", repository.CreatedAt, frozen)
	}
	if !repository.UpdatedAt.Equal(frozen) {
		t.Fatalf("UpdatedAt = %v, want %v", repository.UpdatedAt, frozen)
	}
}

func TestForeignKeysAreEnforced(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	_, err := s.db.ExecContext(ctx, `INSERT INTO plans (id, name, repo_id, created_at, updated_at)
		VALUES ('p1', 'dangling', 'missing-repo', 0, 0)`)
	if err == nil {
		t.Fatal("insert with dangling repo_id succeeded, want foreign key error")
	}
	if !errors.Is(classifyError(err), ErrConflict) {
		t.Fatalf("classifyError(%v) = %v, want ErrConflict", err, classifyError(err))
	}

	// Foreign keys are checked on delete as well: plans cascade with their repo.
	repository := createTestRepo(t, s, "fk")
	createTestPlan(t, s, repository, "fk-plan")
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetPlanByName(ctx, "fk-plan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPlanByName() after cascade error = %v, want ErrNotFound", err)
	}
}

func TestDSN(t *testing.T) {
	if !isMemory(memoryPath) {
		t.Fatal("isMemory(:memory:) = false")
	}
	if isMemory(filepath.Join(t.TempDir(), "drey.db")) {
		t.Fatal("isMemory(file) = true")
	}
	memoryDSN := dsn(memoryPath)
	for _, want := range []string{"file::memory:", "_pragma=", "busy_timeout", "foreign_keys", "journal_mode"} {
		if !strings.Contains(memoryDSN, want) {
			t.Fatalf("dsn(:memory:) = %q, missing %q", memoryDSN, want)
		}
	}
	fileDSN := dsn("/tmp/drey-test.db")
	if !strings.Contains(fileDSN, "file:") || !strings.Contains(fileDSN, "journal_mode%28WAL%29") {
		t.Fatalf("dsn(file) = %q, want file: URL with WAL pragma", fileDSN)
	}
}

func TestClassifyError(t *testing.T) {
	if got := classifyError(nil); got != nil {
		t.Fatalf("classifyError(nil) = %v, want nil", got)
	}
	if got := classifyError(sql.ErrNoRows); !errors.Is(got, ErrNotFound) {
		t.Fatalf("classifyError(ErrNoRows) = %v, want ErrNotFound", got)
	}
	sentinel := errors.New("boom")
	if got := classifyError(sentinel); !errors.Is(got, sentinel) {
		t.Fatalf("classifyError(sentinel) = %v, want sentinel", got)
	}
}
