// Package job is Drey's pure job domain: definition parsing,
// deterministic DAG compilation, validation and a lightweight execution engine.
//
// The package deliberately has no dependency on storage, HTTP, schedulers or a
// restic transport. Callers adapt those concerns through the narrow interfaces
// declared in types.go.
package job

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
	ErrInvalidDefinition      = errors.New("job: invalid definition")
	ErrRunnerRequired         = errors.New("job: step runner is required")
	ErrDuplicateStep          = errors.New("job: duplicate step id")
	ErrMissingDependency      = errors.New("job: missing dependency")
	ErrCycle                  = errors.New("job: dependency cycle")
	ErrInvalidAction          = errors.New("job: invalid action")
	ErrInvalidRetryPolicy     = errors.New("job: invalid retry policy")
	ErrInvalidTimeout         = errors.New("job: invalid timeout")
	ErrInvalidContinueOn      = errors.New("job: invalid continue_on value")
	ErrInvalidCondition       = errors.New("job: invalid condition")
	ErrMissingOutput          = errors.New("job: missing step output field")
	ErrExternalLock           = errors.New("job: external repository lock")
	ErrApprovalRejected       = errors.New("job: approval rejected")
	ErrApprovalTimedOut       = errors.New("job: approval timed out")
	ErrApprovalCanceled       = errors.New("job: approval canceled")
	ErrApprovalNotPending     = errors.New("job: no pending approval")
	ErrApprovalAlreadyDecided = errors.New("job: approval was already decided")
	ErrApprovalUnavailable    = errors.New("job: approval awaiter is not configured")
)
