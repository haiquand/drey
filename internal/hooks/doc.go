// Package hooks implements Drey's generic HTTP lifecycle hook executor.
//
// Hooks are attached to procedure runs and fire at three lifecycle points:
// on_start, on_success (completed / completed_with_warnings) and on_failure
// (failed / timed_out). A canceled run never fires on_success.
//
// Delivery is asynchronous and fire-and-forget: every hook runs in a tracked
// goroutine with a per-call timeout (10s by default), and delivery failures are
// reported to an audit sink (slog by default). They never propagate to the
// procedure engine, so a broken webhook cannot flip or block a procedure's
// final status.
//
// Hook secrets are sealed at rest by internal/store. The plaintext is fetched
// with DecryptHookSecret only at request-build time and injected into a single
// configured header; it never appears in the hook read model, in logs, in audit
// events or in returned errors.
package hooks
