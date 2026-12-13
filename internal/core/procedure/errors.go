// Package procedure is Drey's pure procedure domain: definition parsing,
// deterministic DAG compilation, validation and a lightweight execution engine.
//
// The package deliberately has no dependency on storage, HTTP, schedulers or a
// restic transport. Callers adapt those concerns through the narrow interfaces
// declared in types.go.
package procedure

import "errors"

// ExternalLockError is an optional typed interface for restic lock conflicts.
// The engine never retries errors that satisfy this interface, even when they
// do not wrap ErrExternalLock.
type ExternalLockError interface {
	error
	ExternalLock() bool
}

// Validation and compilation sentinels. Errors returned by Compile wrap these
// values so callers can branch with errors.Is while still receiving a useful
// human-readable message.
var (
	ErrInvalidDefinition      = errors.New("procedure: invalid definition")
	ErrRunnerRequired         = errors.New("procedure: step runner is required")
	ErrDuplicateStep          = errors.New("procedure: duplicate step id")
	ErrMissingDependency      = errors.New("procedure: missing dependency")
	ErrCycle                  = errors.New("procedure: dependency cycle")
	ErrInvalidAction          = errors.New("procedure: invalid action")
	ErrInvalidRetryPolicy     = errors.New("procedure: invalid retry policy")
	ErrInvalidTimeout         = errors.New("procedure: invalid timeout")
	ErrInvalidContinueOn      = errors.New("procedure: invalid continue_on value")
	ErrInvalidCondition       = errors.New("procedure: invalid condition")
	ErrMissingOutput          = errors.New("procedure: missing step output field")
	ErrExternalLock           = errors.New("procedure: external repository lock")
	ErrApprovalRejected       = errors.New("procedure: approval rejected")
	ErrApprovalTimedOut       = errors.New("procedure: approval timed out")
	ErrApprovalCanceled       = errors.New("procedure: approval canceled")
	ErrApprovalNotPending     = errors.New("procedure: no pending approval")
	ErrApprovalAlreadyDecided = errors.New("procedure: approval was already decided")
	ErrApprovalUnavailable    = errors.New("procedure: approval awaiter is not configured")
)
