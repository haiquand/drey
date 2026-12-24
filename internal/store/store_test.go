package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

var (
	templateDBMu    sync.Mutex
	templateDBBytes []byte
)

// loadTemplateDBBytes mirrors internal/store/storetest.TemplateBytes because
// package store's internal tests cannot import storetest without a cycle.
func loadTemplateDBBytes() ([]byte, error) {
	templateDBMu.Lock()
	defer templateDBMu.Unlock()
	if len(templateDBBytes) > 0 {
		return templateDBBytes, nil
	}
	dir, err := os.MkdirTemp("", "drey-store-template-*")
	if err != nil {
		return nil, fmt.Errorf("create template dir: %w", err)
	}
	defer os.RemoveAll(dir)

	path := filepath.Join(dir, "template.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		return nil, fmt.Errorf("migrate template db: %w", err)
	}
	if err := s.Close(); err != nil {
		return nil, fmt.Errorf("close template db: %w", err)
	}
	if info, err := os.Stat(path + "-wal"); err == nil && info.Size() > 0 {
		return nil, fmt.Errorf("template db has uncheckpointed WAL (%d bytes)", info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read template db: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("template db is empty")
	}
	templateDBBytes = data
	return templateDBBytes, nil
}

// openFreshTestStore opens a brand-new database without using the migrated
// template so migration tests continue to exercise the full migration path.
func openFreshTestStore(t *testing.T, opts ...Option) *Store {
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

func openTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	data, err := loadTemplateDBBytes()
	if err != nil {
		t.Fatalf("loadTemplateDBBytes() error = %v", err)
	}
	path := testDBPath(t)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write template db copy error = %v", err)
	}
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

func createTestBackup(t *testing.T, s *Store, repo *Repository, name string) *Backup {
	t.Helper()
	backup, err := s.CreateBackup(context.Background(), CreateBackupParams{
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
		t.Fatalf("CreateBackup(%q) error = %v", name, err)
	}
	return backup
}

// newBusyContention opens two dedicated SQLite connections and holds a write
// transaction on the first one. The contender connection has busy_timeout=0 so
// its next write deterministically fails with SQLITE_BUSY until release runs.
func newBusyContention(t *testing.T) (*sql.Conn, func()) {
	t.Helper()
	ctx := context.Background()
	path := testDBPath(t)
	db, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	db.SetMaxOpenConns(2)

	writer, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		t.Fatalf("db.Conn(writer) error = %v", err)
	}
	contender, err := db.Conn(ctx)
	if err != nil {
		_ = writer.Close()
		_ = db.Close()
		t.Fatalf("db.Conn(contender) error = %v", err)
	}
	if _, err := writer.ExecContext(ctx, `CREATE TABLE busy_test (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		_ = contender.Close()
		_ = writer.Close()
		_ = db.Close()
		t.Fatalf("create busy_test error = %v", err)
	}
	if _, err := contender.ExecContext(ctx, `PRAGMA busy_timeout = 0`); err != nil {
		_ = contender.Close()
		_ = writer.Close()
		_ = db.Close()
		t.Fatalf("set contender busy_timeout error = %v", err)
	}
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		_ = contender.Close()
		_ = writer.Close()
		_ = db.Close()
		t.Fatalf("BeginTx(lock) error = %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO busy_test (value) VALUES ('lock-holder')`); err != nil {
		_ = tx.Rollback()
		_ = contender.Close()
		_ = writer.Close()
		_ = db.Close()
		t.Fatalf("seed lock-holder error = %v", err)
	}

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() { _ = tx.Rollback() })
	}
	t.Cleanup(func() {
		release()
		_ = contender.Close()
		_ = writer.Close()
		_ = db.Close()
	})
	return contender, release
}

func TestOpenEnablesWALAndPragmas(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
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
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()

	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion() error = %v", err)
	}
	if version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, want %d", version, len(migrations))
	}

	for _, table := range []string{"repositories", "repo_tokens", "backups", "runs"} {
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
	t.Parallel()
	for i, m := range migrations {
		if m.version != i+1 {
			t.Fatalf("migrations[%d].version = %d, want %d (append-only, sequential)", i, m.version, i+1)
		}
		if m.name == "" || (len(m.statements) == 0 && m.data == nil && m.dataWithStore == nil) {
			t.Fatalf("migrations[%d] is incomplete: %+v", i, m)
		}
	}
}

func TestMigrateRejectsNewerSchema(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	if _, err := Open(context.Background(), "   "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open(\"   \") error = %v, want ErrInvalid", err)
	}
}

func TestOpenPersistsSchemaAcrossReopens(t *testing.T) {
	t.Parallel()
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

func TestMigrationV2PreservesExistingRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := testDBPath(t)

	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for _, stmt := range migrations[0].statements {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("apply v1 statement error = %v", err)
		}
	}
	if _, err := raw.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
		_ = raw.Close()
		t.Fatalf("set v1 user_version error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO repositories
		(id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		VALUES ('repo-v1', 'legacy', 'local', '/srv/restic/legacy', 'ui', 'init', x'00', 0, 0)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert v1 repository error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO plans (id, name, repo_id, created_at, updated_at)
		VALUES ('plan-v1', 'legacy-plan', 'repo-v1', 0, 0)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert v1 plan error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO runs
		(id, plan_id, repo_id, operation, status, started_at)
		VALUES ('run-v1', 'plan-v1', 'repo-v1', 'backup', 'completed', 0)`); err != nil {
		_ = raw.Close()
		t.Fatalf("insert v1 run error = %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw v1 database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v1 migration error = %v", err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	run, err := s.GetRun(ctx, "run-v1")
	if err != nil {
		t.Fatalf("GetRun() after migration error = %v", err)
	}
	if run.BackupID == nil || *run.BackupID != "plan-v1" {
		t.Fatalf("BackupID after migration = %v, want plan-v1", run.BackupID)
	}
	if err := s.DeleteBackup(ctx, "plan-v1"); err != nil {
		t.Fatalf("DeleteBackup() after migration error = %v", err)
	}
	run, err = s.GetRun(ctx, "run-v1")
	if err != nil {
		t.Fatalf("GetRun() after migrated backup delete error = %v", err)
	}
	if run.BackupID != nil {
		t.Fatalf("BackupID after migrated backup delete = %v, want nil", *run.BackupID)
	}
}

func TestWithClock(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	_, err := s.db.ExecContext(ctx, `INSERT INTO backups (id, name, repo_id, created_at, updated_at)
		VALUES ('p1', 'dangling', 'missing-repo', 0, 0)`)
	if err == nil {
		t.Fatal("insert with dangling repo_id succeeded, want foreign key error")
	}
	if !errors.Is(classifyError(err), ErrConflict) {
		t.Fatalf("classifyError(%v) = %v, want ErrConflict", err, classifyError(err))
	}

	// Backups block repository deletion with a conflict listing their names;
	// once the backup is removed the repository deletes.
	repository := createTestRepo(t, s, "fk")
	backup := createTestBackup(t, s, repository, "fk-backup")
	if err := s.DeleteRepository(ctx, repository.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "fk-backup") {
		t.Fatalf("DeleteRepository(referenced) error = %v, want ErrConflict naming fk-backup", err)
	}
	if err := s.DeleteBackup(ctx, backup.ID); err != nil {
		t.Fatalf("DeleteBackup() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetBackupByName(ctx, "fk-backup"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackupByName() after cascade error = %v, want ErrNotFound", err)
	}
}

func TestDSN(t *testing.T) {
	t.Parallel()
	if !isMemory(memoryPath) {
		t.Fatal("isMemory(:memory:) = false")
	}
	if isMemory(filepath.Join(t.TempDir(), "drey.db")) {
		t.Fatal("isMemory(file) = true")
	}
	memoryDSN := dsn(memoryPath)
	for _, want := range []string{"file::memory:", "_pragma=", "busy_timeout", "foreign_keys", "journal_mode", "_txlock=immediate"} {
		if !strings.Contains(memoryDSN, want) {
			t.Fatalf("dsn(:memory:) = %q, missing %q", memoryDSN, want)
		}
	}
	fileDSN := dsn("/tmp/drey-test.db")
	wants := []string{"file:", "journal_mode%28WAL%29", "_txlock=immediate"}
	for _, want := range wants {
		if !strings.Contains(fileDSN, want) {
			t.Fatalf("dsn(file) = %q, missing %q", fileDSN, want)
		}
	}
	// BEGIN IMMEDIATE is what makes busy_timeout apply to read-then-write
	// transactions instead of failing with SQLITE_BUSY/BUSY_SNAPSHOT.
	if strings.Contains(dsn(memoryPath), "txlock=deferred") || strings.Contains(fileDSN, "txlock=deferred") {
		t.Fatal("dsn must not use deferred transactions")
	}
}

func TestIsBusyError(t *testing.T) {
	t.Parallel()
	if isBusyError(nil) {
		t.Fatal("isBusyError(nil) = true")
	}
	for _, err := range []error{
		sql.ErrNoRows,
		ErrNotFound,
		errors.New("database is locked (5) (SQLITE_BUSY)"),
	} {
		if isBusyError(err) {
			t.Fatalf("isBusyError(%v) = true, want false (only driver errors qualify)", err)
		}
	}
}

func TestRetryOnBusyStopsOnOtherErrors(t *testing.T) {
	t.Parallel()
	calls := 0
	sentinel := errors.New("not busy")
	err := retryOnBusy(context.Background(), func() error {
		calls++
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("retryOnBusy() error = %v, want sentinel", err)
	}
	if calls != 1 {
		t.Fatalf("retryOnBusy() calls = %d, want 1 (no retry for non-busy errors)", calls)
	}

	calls = 0
	if err := retryOnBusy(context.Background(), func() error {
		calls++
		return nil
	}); err != nil {
		t.Fatalf("retryOnBusy() error = %v, want nil", err)
	}
	if calls != 1 {
		t.Fatalf("retryOnBusy() calls = %d, want 1", calls)
	}
}

func TestRetryOnBusyLockReleased(t *testing.T) {
	t.Parallel()
	contender, release := newBusyContention(t)
	ctx := context.Background()
	attempts := 0
	err := retryOnBusy(ctx, func() error {
		attempts++
		_, err := contender.ExecContext(ctx, `INSERT INTO busy_test (value) VALUES ('after-release')`)
		if attempts == 1 {
			// Release only after the first write has deterministically hit the
			// held lock, so the retry succeeds on a later attempt.
			go func() {
				time.Sleep(10 * time.Millisecond)
				release()
			}()
		}
		return err
	})
	if err != nil {
		t.Fatalf("retryOnBusy() error = %v, want success after lock release", err)
	}
	if attempts < 2 {
		t.Fatalf("retryOnBusy() attempts = %d, want at least one retry", attempts)
	}
}

func TestRetryOnBusyExhaustsRetries(t *testing.T) {
	t.Parallel()
	contender, release := newBusyContention(t)
	defer release()
	ctx := context.Background()
	attempts := 0
	err := retryOnBusyWithDelay(ctx, time.Millisecond, func() error {
		attempts++
		_, err := contender.ExecContext(ctx, `INSERT INTO busy_test (value) VALUES ('blocked')`)
		return err
	})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("retryOnBusy() error = %v, want ErrBusy", err)
	}
	if attempts != busyRetryAttempts {
		t.Fatalf("retryOnBusy() attempts = %d, want %d", attempts, busyRetryAttempts)
	}
}

func TestBusyErrorClassification(t *testing.T) {
	t.Parallel()
	contender, release := newBusyContention(t)
	defer release()

	_, err := contender.ExecContext(context.Background(), `INSERT INTO busy_test (value) VALUES ('blocked')`)
	if err == nil {
		t.Fatal("write against a held lock succeeded, want SQLITE_BUSY")
	}
	if !isBusyError(err) {
		t.Fatalf("isBusyError(%v) = false, want true", err)
	}
	if classified := classifyError(err); !errors.Is(classified, ErrBusy) {
		t.Fatalf("classifyError(%v) = %v, want ErrBusy", err, classified)
	}
}

func TestClassifyError(t *testing.T) {
	t.Parallel()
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
