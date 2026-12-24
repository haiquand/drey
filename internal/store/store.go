// Package store is Drey's SQLite persistence layer.
//
// It owns schema migrations and CRUD for repositories, repository tokens, backups,
// runs, jobs with embedded schedules, and hooks. The database is opened in WAL mode
// with a busy timeout and foreign keys enforced, so concurrent readers do not
// block the single writer and referential integrity is checked by SQLite itself.
//
// The package is deliberately free of transport and UI concerns: it imports no
// HTTP router, no WebSocket transport and no desktop shell, so cmd/server,
// cmd/agent and cmd/desktop can all reuse it. Repository passwords are stored as
// secret.Ciphertext produced by internal/secret; plaintext never reaches the
// database.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/haiquand/drey/internal/secret"
)

const (
	// driverName is the database/sql driver registered by modernc.org/sqlite.
	driverName = "sqlite"
	// memoryPath is the DSN used for an ephemeral in-memory database.
	memoryPath = ":memory:"
	// busyTimeoutMillis is how long a writer waits for the lock before failing.
	busyTimeoutMillis = 10000
	// busyRetryAttempts bounds how often Open retries a busy database.
	busyRetryAttempts = 6
	// busyRetryBaseDelay is the first backoff step between busy retries.
	busyRetryBaseDelay = 20 * time.Millisecond
	// maxOpenConns bounds the connection pool. WAL allows concurrent readers
	// while a single writer holds the write lock; SQLite serialises the writes
	// itself via busy_timeout.
	maxOpenConns = 8
	// DefaultManagedBy marks resources created through the web UI.
	DefaultManagedBy = "ui"
)

// Package errors. Callers match with errors.Is; messages never contain secrets.
var (
	// ErrNotFound reports that the requested row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict reports a uniqueness or foreign-key constraint violation.
	ErrConflict = errors.New("store: conflict")
	// ErrInvalid reports invalid input that was rejected before reaching SQLite.
	ErrInvalid = errors.New("store: invalid argument")
	// ErrNoSecretKey reports that a password operation ran without a secret key.
	ErrNoSecretKey = errors.New("store: no secret key configured")
	// ErrBusy reports that the database stayed locked beyond the retry budget.
	ErrBusy = errors.New("store: database is busy")
)

// Option customises a Store at Open time.
type Option func(*Store)

// WithSecretKey supplies the key used to seal and open repository passwords.
func WithSecretKey(key *secret.Key) Option {
	return func(s *Store) { s.key = key }
}

// WithClock replaces the time source (useful for deterministic tests).
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// Store is a handle to the SQLite database.
type Store struct {
	db   *sql.DB
	key  *secret.Key
	path string
	now  func() time.Time
}

// Open opens (creating when needed) the database at path, enables WAL,
// busy_timeout and foreign_keys, then applies pending migrations. The caller
// owns the returned Store and must Close it.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: database path is empty", ErrInvalid)
	}
	s := &Store{path: path, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}

	db, err := sql.Open(driverName, dsn(path))
	if err != nil {
		return nil, fmt.Errorf("store: open database: %w", err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	s.db = db
	if err := retryOnBusy(ctx, func() error { return db.PingContext(ctx) }); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: connect to database: %w", err)
	}
	if err := s.verifyPragmas(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	// A concurrent Open (another process sharing the file) can hold the write
	// lock while it migrates; retry instead of failing startup on SQLITE_BUSY.
	if err := retryOnBusy(ctx, func() error {
		_, err := s.Migrate(ctx)
		return err
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the database path the Store was opened with.
func (s *Store) Path() string { return s.path }

// KeyFingerprint returns the fingerprint of the configured secret key, or
// "none" when the store runs without one.
func (s *Store) KeyFingerprint() string {
	if s.key == nil {
		return "none"
	}
	return s.key.Fingerprint()
}

// Migrate applies all pending migrations and returns how many ran.
func (s *Store) Migrate(ctx context.Context) (int, error) {
	applied := 0
	for {
		migrated, err := s.applyNextMigration(ctx)
		if err != nil {
			return applied, err
		}
		if !migrated {
			return applied, nil
		}
		applied++
	}
}

// SchemaVersion reports the currently applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	return schemaVersion(ctx, s.db)
}

// applyNextMigration runs the next pending migration and reports whether it did
// any work.
//
// The whole decision is made inside a write transaction (dsn sets
// `_txlock=immediate`, so this is BEGIN IMMEDIATE and busy_timeout applies): the
// schema version is re-read inside the transaction before any DDL runs. Two
// processes opening the same database therefore serialise, and the loser sees
// the already-applied version and becomes a no-op instead of failing on
// "table already exists".
func (s *Store) applyNextMigration(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: begin migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	current, err := schemaVersion(ctx, tx)
	if err != nil {
		return false, err
	}
	switch {
	case current > len(migrations):
		return false, fmt.Errorf("store: schema version %d is newer than supported version %d",
			current, len(migrations))
	case current == len(migrations):
		return false, nil
	}

	m := migrations[current]
	for _, stmt := range m.statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return false, fmt.Errorf("store: migration %d (%s): %w", m.version, m.name, err)
		}
	}
	switch {
	case m.dataWithStore != nil:
		if err := m.dataWithStore(ctx, tx, s); err != nil {
			return false, fmt.Errorf("store: migration %d (%s) data: %w", m.version, m.name, err)
		}
	case m.data != nil:
		if err := m.data(ctx, tx); err != nil {
			return false, fmt.Errorf("store: migration %d (%s) data: %w", m.version, m.name, err)
		}
	}
	// PRAGMA does not accept placeholders; the version is an int from our own
	// migration table, never user input.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.version)); err != nil {
		return false, fmt.Errorf("store: set schema version %d: %w", m.version, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: commit migration %d: %w", m.version, err)
	}
	return true, nil
}

func (s *Store) verifyPragmas(ctx context.Context) error {
	wantJournal := "wal"
	if isMemory(s.path) {
		wantJournal = "memory"
	}
	var journal string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return fmt.Errorf("store: read journal_mode: %w", err)
	}
	if !strings.EqualFold(journal, wantJournal) {
		return fmt.Errorf("store: journal_mode = %q, want %q", journal, wantJournal)
	}

	var foreignKeys int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fmt.Errorf("store: read foreign_keys: %w", err)
	}
	if foreignKeys != 1 {
		return fmt.Errorf("store: foreign_keys = %d, want 1", foreignKeys)
	}

	var busyTimeout int
	if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		return fmt.Errorf("store: read busy_timeout: %w", err)
	}
	if busyTimeout != busyTimeoutMillis {
		return fmt.Errorf("store: busy_timeout = %d, want %d", busyTimeout, busyTimeoutMillis)
	}
	return nil
}

// inTx runs fn inside a transaction, rolling back on error.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit transaction: %w", err)
	}
	return nil
}

// execer is satisfied by both *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// queryer is satisfied by both *sql.DB and *sql.Tx.
type queryer interface {
	execer
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func schemaVersion(ctx context.Context, q queryer) (int, error) {
	var version int
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}
	return version, nil
}

func isMemory(path string) bool {
	return path == memoryPath || strings.Contains(path, "mode=memory")
}

func dsn(path string) string {
	params := url.Values{}
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis))
	params.Add("_pragma", "foreign_keys(1)")
	params.Add("_pragma", "synchronous(NORMAL)")
	// Write locks are taken when the transaction starts instead of on the first
	// write. A deferred transaction that upgrades to a write while another
	// connection committed in between fails immediately with SQLITE_BUSY (or
	// SQLITE_BUSY_SNAPSHOT, 517) and busy_timeout never gets a chance to wait.
	// BEGIN IMMEDIATE makes busy_timeout do its job for read-then-write
	// transactions such as UpdateRepository, UpdateBackup, RotateRepoToken and
	// RevokeRepoToken.
	params.Set("_txlock", "immediate")
	if isMemory(path) {
		params.Add("_pragma", "journal_mode(MEMORY)")
		params.Set("cache", "shared")
		return "file::memory:?" + params.Encode()
	}
	params.Add("_pragma", "journal_mode(WAL)")
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: params.Encode()}
	return u.String()
}

// retryOnBusy retries fn with exponential backoff while it fails with a
// SQLITE_BUSY/SQLITE_LOCKED error. It bounds the retries and honours ctx.
func retryOnBusy(ctx context.Context, fn func() error) error {
	return retryOnBusyWithDelay(ctx, busyRetryBaseDelay, fn)
}

func retryOnBusyWithDelay(ctx context.Context, baseDelay time.Duration, fn func() error) error {
	delay := baseDelay
	var err error
	for attempt := 0; attempt < busyRetryAttempts; attempt++ {
		if err = fn(); err == nil || !isBusyError(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w (last error: %v)", ctx.Err(), ErrBusy, err)
		case <-time.After(delay):
		}
		delay *= 2
	}
	return fmt.Errorf("%w: %w", ErrBusy, err)
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *Store) nowMillis() int64 { return s.now().UnixMilli() }

func toTime(millis int64) time.Time { return time.UnixMilli(millis).UTC() }

func toMillis(t time.Time) int64 { return t.UnixMilli() }
