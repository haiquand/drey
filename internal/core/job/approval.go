package job

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/haiquand/drey/internal/core"
)

// DefaultApprovalTimeout is used when an approval step does not specify one.
const DefaultApprovalTimeout = 24 * time.Hour

// ApprovalOutcome is the single terminal decision for an approval step.
type ApprovalOutcome struct {
	Decision ApprovalDecision
	Actor    string
	Reason   string
	TimedOut bool
	Canceled bool
	Err      error
}

// ApprovalStateStore is the optional persistence port used by ApprovalManager
// to transition the stored job run/step to waiting_approval and to record
// the terminal decision. The adapter is expected to persist approval_deadline
// from ApprovalRequest.
type ApprovalStateStore interface {
	MarkWaitingApproval(ctx context.Context, request ApprovalRequest) error
	MarkApprovalOutcome(ctx context.Context, request ApprovalRequest, outcome ApprovalOutcome) error
}

// ApprovalManagerConfig wires an ApprovalManager to persistence and the event
// bus. Both adapters are optional.
type ApprovalManagerConfig struct {
	Events         *core.EventBus
	State          ApprovalStateStore
	Now            func() time.Time
	DefaultTimeout time.Duration
}

// ApprovalManager is a race-free, in-memory approval broker. It implements
// ApprovalAwaiter and resolves each gate exactly once: approve, reject, timeout
// or cancellation; whichever wins first is terminal.
type ApprovalManager struct {
	mu             sync.Mutex
	entries        map[approvalKey]*approvalEntry
	events         *core.EventBus
	state          ApprovalStateStore
	now            func() time.Time
	defaultTimeout time.Duration
}

// ApprovalBroker is an alias for ApprovalManager.
type ApprovalBroker = ApprovalManager

var _ ApprovalAwaiter = (*ApprovalManager)(nil)

type approvalKey struct {
	runID  string
	stepID string
}

type approvalEntry struct {
	request  ApprovalRequest
	done     chan struct{}
	mu       sync.Mutex
	resolved bool
	outcome  ApprovalOutcome
}

func newApprovalEntry(request ApprovalRequest) *approvalEntry {
	return &approvalEntry{request: request, done: make(chan struct{})}
}

func (e *approvalEntry) resolve(outcome ApprovalOutcome) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.resolved {
		return false
	}
	e.outcome = outcome
	e.resolved = true
	close(e.done)
	return true
}

func (e *approvalEntry) result() ApprovalOutcome {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.outcome
}

// NewApprovalManager builds an ApprovalManager.
func NewApprovalManager(config ApprovalManagerConfig) *ApprovalManager {
	manager := &ApprovalManager{
		entries:        make(map[approvalKey]*approvalEntry),
		events:         config.Events,
		state:          config.State,
		now:            config.Now,
		defaultTimeout: config.DefaultTimeout,
	}
	manager.ensure()
	return manager
}

// NewApprovalBroker is an alias for NewApprovalManager.
func NewApprovalBroker(config ApprovalManagerConfig) *ApprovalManager {
	return NewApprovalManager(config)
}

func (m *ApprovalManager) ensure() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = make(map[approvalKey]*approvalEntry)
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.defaultTimeout <= 0 {
		m.defaultTimeout = DefaultApprovalTimeout
	}
	if m.events == nil {
		m.events = core.NewEventBus()
	}
}

// EventBus returns the lifecycle event bus used by the manager.
func (m *ApprovalManager) EventBus() *core.EventBus {
	m.ensure()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.events
}

func approvalKeyFor(runID, stepID string) approvalKey {
	return approvalKey{runID: strings.TrimSpace(runID), stepID: strings.TrimSpace(stepID)}
}

// AwaitApproval registers a pending approval and blocks until approve, reject,
// deadline timeout or context cancellation resolves it.
func (m *ApprovalManager) AwaitApproval(ctx context.Context, request ApprovalRequest) (ApprovalDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.ensure()
	key := approvalKeyFor(request.RunID, request.StepID)
	if key.runID == "" || key.stepID == "" {
		return ApprovalRejected, fmt.Errorf("%w: run id and step id are required", ErrInvalidDefinition)
	}
	if request.Deadline.IsZero() {
		m.mu.Lock()
		timeout := m.defaultTimeout
		now := m.now
		m.mu.Unlock()
		request.Deadline = now().Add(timeout)
	}
	entry := newApprovalEntry(request)

	// Register the in-memory gate before persisting waiting_approval. Callers
	// poll the store for waiting_approval and may approve immediately after they
	// observe it; publishing the row first left a window where Approve returned
	// ErrApprovalNotPending because the entry did not exist yet.
	m.mu.Lock()
	if _, exists := m.entries[key]; exists {
		m.mu.Unlock()
		entry.resolve(ApprovalOutcome{Canceled: true, Err: ErrApprovalAlreadyDecided})
		return ApprovalRejected, ErrApprovalAlreadyDecided
	}
	m.entries[key] = entry
	m.mu.Unlock()

	if m.state != nil {
		if err := m.state.MarkWaitingApproval(ctx, request); err != nil {
			m.resolveEntry(key, entry, ApprovalOutcome{Canceled: true, Err: err})
			return ApprovalRejected, err
		}
	}

	// Approve/Reject may have resolved the gate while MarkWaitingApproval was
	// in flight. Only publish the waiting event if the gate is still unresolved;
	// the select below then returns the already-recorded outcome immediately.
	entry.mu.Lock()
	if !entry.resolved {
		m.publishWaiting(request)
	}
	entry.mu.Unlock()

	timer := time.NewTimer(time.Until(request.Deadline))
	defer timer.Stop()

	select {
	case <-entry.done:
		return outcomeResult(entry.result())
	case <-ctx.Done():
		outcome := ApprovalOutcome{Canceled: true, Err: ctx.Err()}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = ApprovalOutcome{TimedOut: true, Err: ErrApprovalTimedOut}
		}
		if m.resolveEntry(key, entry, outcome) {
			_ = m.recordOutcome(request, outcome)
			return outcomeResult(outcome)
		}
		return outcomeResult(entry.result())
	case <-timer.C:
		outcome := ApprovalOutcome{TimedOut: true, Err: ErrApprovalTimedOut}
		if m.resolveEntry(key, entry, outcome) {
			_ = m.recordOutcome(request, outcome)
			return outcomeResult(outcome)
		}
		return outcomeResult(entry.result())
	}
}

// Approve resolves a pending gate as approved and resumes the waiting step.
func (m *ApprovalManager) Approve(runID, stepID, approvedBy string) error {
	return m.ApproveContext(context.Background(), runID, stepID, approvedBy)
}

// ApproveContext is Approve with an explicit context for persistence calls.
func (m *ApprovalManager) ApproveContext(ctx context.Context, runID, stepID, approvedBy string) error {
	return m.resolveExternal(ctx, runID, stepID, ApprovalOutcome{
		Decision: ApprovalApproved,
		Actor:    strings.TrimSpace(approvedBy),
	})
}

// Reject resolves a pending gate as rejected. The reason is propagated to the
// waiting caller and to the failure hook.
func (m *ApprovalManager) Reject(runID, stepID, rejectedBy, reason string) error {
	return m.RejectContext(context.Background(), runID, stepID, rejectedBy, reason)
}

// RejectContext is Reject with an explicit context for persistence calls.
func (m *ApprovalManager) RejectContext(ctx context.Context, runID, stepID, rejectedBy, reason string) error {
	return m.resolveExternal(ctx, runID, stepID, ApprovalOutcome{
		Decision: ApprovalRejected,
		Actor:    strings.TrimSpace(rejectedBy),
		Reason:   strings.TrimSpace(reason),
	})
}

// Cancel resolves a pending gate as canceled.
func (m *ApprovalManager) Cancel(runID, stepID string) error {
	return m.resolveExternal(context.Background(), runID, stepID, ApprovalOutcome{
		Canceled: true,
		Err:      ErrApprovalCanceled,
	})
}

func (m *ApprovalManager) resolveExternal(ctx context.Context, runID, stepID string, outcome ApprovalOutcome) error {
	m.ensure()
	key := approvalKeyFor(runID, stepID)
	m.mu.Lock()
	entry, ok := m.entries[key]
	if !ok {
		m.mu.Unlock()
		return ErrApprovalNotPending
	}
	if !m.resolveEntryLocked(key, entry, outcome) {
		m.mu.Unlock()
		return ErrApprovalAlreadyDecided
	}
	m.mu.Unlock()
	return m.recordOutcomeContext(ctx, entry.request, outcome)
}

// resolveEntry resolves an entry and removes it from the pending map atomically
// with respect to Pending/PendingCount observers. The done channel is closed
// only after the map removal, so a waiter waking up never observes a stale
// pending entry.
func (m *ApprovalManager) resolveEntry(key approvalKey, entry *approvalEntry, outcome ApprovalOutcome) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolveEntryLocked(key, entry, outcome)
}

func (m *ApprovalManager) resolveEntryLocked(key approvalKey, entry *approvalEntry, outcome ApprovalOutcome) bool {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.resolved {
		return false
	}
	entry.outcome = outcome
	entry.resolved = true
	if m.entries[key] == entry {
		delete(m.entries, key)
	}
	close(entry.done)
	return true
}

func (m *ApprovalManager) removeEntry(key approvalKey, entry *approvalEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[key] == entry {
		delete(m.entries, key)
	}
}

// Pending reports whether an approval gate is currently registered.
func (m *ApprovalManager) Pending(runID, stepID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.entries[approvalKeyFor(runID, stepID)]
	return ok
}

// PendingCount returns the number of registered approval gates.
func (m *ApprovalManager) PendingCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

func (m *ApprovalManager) recordOutcome(request ApprovalRequest, outcome ApprovalOutcome) error {
	return m.recordOutcomeContext(context.Background(), request, outcome)
}

func (m *ApprovalManager) recordOutcomeContext(ctx context.Context, request ApprovalRequest, outcome ApprovalOutcome) error {
	var stateErr error
	if m.state != nil {
		stateErr = m.state.MarkApprovalOutcome(ctx, request, outcome)
	}
	m.publishOutcome(request, outcome)
	return stateErr
}

func (m *ApprovalManager) publishWaiting(request ApprovalRequest) {
	if m.events == nil {
		return
	}
	m.events.Publish(core.Event{
		Type:    core.EventApprovalWaiting,
		RunID:   request.RunID,
		StepID:  request.StepID,
		Message: fmt.Sprintf("step %s is waiting for approval until %s", request.StepID, request.Deadline.UTC().Format(time.RFC3339)),
	})
}

func (m *ApprovalManager) publishOutcome(request ApprovalRequest, outcome ApprovalOutcome) {
	if m.events == nil {
		return
	}
	event := core.Event{
		Type:   core.EventApprovalRejected,
		RunID:  request.RunID,
		StepID: request.StepID,
		Actor:  outcome.Actor,
	}
	switch {
	case outcome.TimedOut:
		event.Type = core.EventApprovalTimedOut
		event.Message = fmt.Sprintf("step %s approval timed out", request.StepID)
		event.Error = ErrApprovalTimedOut.Error()
	case outcome.Canceled:
		event.Type = core.EventApprovalCanceled
		event.Message = fmt.Sprintf("step %s approval canceled", request.StepID)
		if outcome.Err != nil {
			event.Error = outcome.Err.Error()
		}
	case outcome.Decision == ApprovalApproved:
		event.Type = core.EventApprovalApproved
		event.Message = fmt.Sprintf("step %s approved", request.StepID)
	default:
		event.Type = core.EventApprovalRejected
		event.Message = fmt.Sprintf("step %s rejected", request.StepID)
		event.Error = outcome.Reason
	}
	m.events.Publish(event)
}

func outcomeResult(outcome ApprovalOutcome) (ApprovalDecision, error) {
	switch {
	case outcome.TimedOut:
		return ApprovalRejected, ErrApprovalTimedOut
	case outcome.Canceled:
		if outcome.Err == nil {
			return ApprovalRejected, ErrApprovalCanceled
		}
		return ApprovalRejected, fmt.Errorf("%w: %w", ErrApprovalCanceled, outcome.Err)
	case outcome.Err != nil:
		return outcome.Decision, outcome.Err
	case outcome.Decision == ApprovalRejected:
		if reason := strings.TrimSpace(outcome.Reason); reason != "" {
			return ApprovalRejected, fmt.Errorf("%w: %s", ErrApprovalRejected, reason)
		}
		return ApprovalRejected, ErrApprovalRejected
	default:
		return outcome.Decision, nil
	}
}
