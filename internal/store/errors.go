package store

import (
	"database/sql"
	"errors"
	"fmt"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// classifyError maps driver errors onto the package sentinels so callers can
// branch on errors.Is without importing the SQLite driver. Constraint messages
// name columns, never row values, so they carry no secrets.
func classifyError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var driverErr *sqlite.Error
	if errors.As(err, &driverErr) {
		// Extended result codes share the low byte with their primary code.
		switch driverErr.Code() & 0xff {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return fmt.Errorf("%w: %v", ErrBusy, err)
		}
		switch driverErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT,
			sqlite3.SQLITE_CONSTRAINT_UNIQUE,
			sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY,
			sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY,
			sqlite3.SQLITE_CONSTRAINT_CHECK,
			sqlite3.SQLITE_CONSTRAINT_NOTNULL:
			return fmt.Errorf("%w: %v", ErrConflict, err)
		}
	}
	return err
}

// isBusyError reports whether err is a lock-contention failure (SQLITE_BUSY,
// SQLITE_BUSY_SNAPSHOT, SQLITE_LOCKED, ...). Code() may carry an extended
// result code, so the primary code is taken from its low byte.
func isBusyError(err error) bool {
	var driverErr *sqlite.Error
	if !errors.As(err, &driverErr) {
		return false
	}
	switch driverErr.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return true
	}
	return false
}
