package hooks

import "github.com/haiquand/drey/internal/store"

// Trigger identifies a job lifecycle point a hook can be bound to.
type Trigger string

const (
	// TriggerNone is the zero trigger; it is used for ad-hoc test deliveries.
	TriggerNone Trigger = ""
	// TriggerStart fires once a job run has started (before work).
	TriggerStart Trigger = "on_start"
	// TriggerSuccess fires when a run reaches completed or
	// completed_with_warnings.
	TriggerSuccess Trigger = "on_success"
	// TriggerFailure fires when a run reaches failed or timed_out.
	TriggerFailure Trigger = "on_failure"
	// TriggerWarning fires for global notifications on warning outcomes.
	TriggerWarning Trigger = "on_warning"
	// TriggerError fires for global notifications on error outcomes.
	TriggerError Trigger = "on_error"
)

// Valid reports whether t is one of the three supported lifecycle triggers.
func (t Trigger) Valid() bool {
	switch t {
	case TriggerStart, TriggerSuccess, TriggerFailure, TriggerWarning, TriggerError:
		return true
	}
	return false
}

// TriggerForStatus maps a terminal job/step status onto its lifecycle
// trigger. It reports false for statuses that must not fire a terminal hook,
// notably canceled, interrupted, running and waiting_approval; in particular a
// canceled run can never map to on_success.
func TriggerForStatus(status string) (Trigger, bool) {
	switch status {
	case string(store.JobRunCompleted), string(store.JobRunCompletedWithWarnings):
		return TriggerSuccess, true
	case string(store.JobRunFailed), "timed_out":
		return TriggerFailure, true
	default:
		return TriggerNone, false
	}
}

// TriggerForRunStatus is the typed variant of TriggerForStatus for job
// run statuses.
func TriggerForRunStatus(status store.JobRunStatus) (Trigger, bool) {
	return TriggerForStatus(string(status))
}
