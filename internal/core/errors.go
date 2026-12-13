package core

import (
	"errors"
	"fmt"
	"strings"
)

// ErrExternalLock reports that restic refused an operation because another
// process already holds the repository lock. Drey never runs `restic unlock`
// automatically; the operator must confirm that no other process is active and
// then run the explicit unlock action.
var ErrExternalLock error = externalLockSentinel{}

type externalLockSentinel struct{}

func (externalLockSentinel) Error() string {
	return "restic repository is already locked by another process; " +
		"check if another restic process is running, manually confirm, then run /unlock"
}

// ExternalLock implements the shared external-lock interface recognized by
// internal/core/procedure so lock conflicts are never retried.
func (externalLockSentinel) ExternalLock() bool { return true }

// ExternalLockError carries the operation and sanitized restic output for a
// repository lock conflict. Unwrap returns ErrExternalLock.
type ExternalLockError struct {
	Operation Operation
	ExitCode  int
	Stderr    string
}

func (e *ExternalLockError) Error() string {
	message := fmt.Sprintf("restic %s: repository is locked by another restic process (exit code %d)",
		e.Operation, e.ExitCode)
	if stderr := strings.TrimSpace(e.Stderr); stderr != "" {
		message += ": " + stderr
	}
	return message + "; check if another restic process is running, manually confirm, " +
		"then run /unlock (restic unlock is never run automatically)"
}

// Unwrap makes errors.Is(err, ErrExternalLock) report true.
func (e *ExternalLockError) Unwrap() error { return ErrExternalLock }

// ExternalLock implements the shared external-lock interface.
func (e *ExternalLockError) ExternalLock() bool { return true }

// IsExternalLockError reports whether err is or wraps ErrExternalLock.
func IsExternalLockError(err error) bool {
	return errors.Is(err, ErrExternalLock)
}

var externalLockIndicators = []string{
	"repository is already locked",
	"unable to create lock in backend",
	"failed to lock repository",
	"lock file already exists",
	"remove the stale lock",
	"remove stale locks",
	"restic unlock",
	"run `unlock`",
	"run \"unlock\"",
	"run 'unlock'",
	"please unlock",
}

// IsExternalLockOutput reports whether restic output contains the well-known
// repository-lock conflict hints. The comparison is case-insensitive.
func IsExternalLockOutput(output string) bool {
	lower := strings.ToLower(output)
	for _, indicator := range externalLockIndicators {
		if strings.Contains(lower, indicator) {
			return true
		}
	}
	// Some restic versions only say that an `unlock` command may be needed.
	if strings.Contains(lower, "not locked") {
		return false
	}
	return strings.Contains(lower, "lock") && strings.Contains(lower, "unlock")
}
