package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// EventType identifies a high-level run event. The values are stable strings so
// transports (for example SSE) can serialize them without importing HTTP code.
type EventType string

const (
	// EventRunStarted is emitted once a run has acquired its repository lock.
	EventRunStarted EventType = "run.started"
	// EventRunProgress carries streaming restic progress output.
	EventRunProgress EventType = "run.progress"
	// EventRunSummary carries a restic backup summary.
	EventRunSummary EventType = "run.summary"
	// EventRunWarning carries a non-fatal warning emitted during a run.
	EventRunWarning EventType = "run.warning"
	// EventRunCompleted is emitted when a run finished successfully.
	EventRunCompleted EventType = "run.completed"
	// EventRunFailed is emitted when a run failed.
	EventRunFailed EventType = "run.failed"

	// EventProcedureWarning aliases the generic warning type for procedure hook
	// failures. It keeps existing SSE consumers working while giving procedure
	// code a descriptive name.
	EventProcedureWarning = EventRunWarning

	// Approval workflow events. These are procedure-level events carried on the
	// same bus as restic run events.
	EventApprovalWaiting  EventType = "procedure.approval.waiting"
	EventApprovalApproved EventType = "procedure.approval.approved"
	EventApprovalRejected EventType = "procedure.approval.rejected"
	EventApprovalTimedOut EventType = "procedure.approval.timed_out"
	EventApprovalCanceled EventType = "procedure.approval.canceled"

	// Aliases for callers that prefer the longer procedure-prefixed names.
	EventProcedureWaitingApproval  = EventApprovalWaiting
	EventProcedureApproved         = EventApprovalApproved
	EventProcedureRejected         = EventApprovalRejected
	EventProcedureApprovalTimedOut = EventApprovalTimedOut
	EventProcedureApprovalCanceled = EventApprovalCanceled
)

// DefaultEventBuffer is the per-subscriber buffer used by Subscribe.
const DefaultEventBuffer = 64

// Event is a transport-agnostic run event. It intentionally contains no
// HTTP/WebSocket types so the core package remains pure.
type Event struct {
	Sequence   uint64         `json:"sequence"`
	Time       time.Time      `json:"time"`
	RunID      string         `json:"run_id,omitempty"`
	Repository string         `json:"repository,omitempty"`
	Operation  Operation      `json:"operation,omitempty"`
	Type       EventType      `json:"type"`
	Message    string         `json:"message,omitempty"`
	Progress   *Progress      `json:"progress,omitempty"`
	Summary    *BackupSummary `json:"summary,omitempty"`
	SnapshotID string         `json:"snapshot_id,omitempty"`
	StepID     string         `json:"step_id,omitempty"`
	Actor      string         `json:"actor,omitempty"`
	Status     Status         `json:"status,omitempty"`
	ExitCode   int            `json:"exit_code,omitempty"`
	Warnings   []Warning      `json:"warnings,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// EventBus is an in-memory, non-blocking publisher/subscriber bus.
//
// Publish never blocks on a slow subscriber. When a subscriber's buffer is
// full, its oldest queued event is discarded in favour of the newest event.
type EventBus struct {
	mu     sync.RWMutex
	closed bool
	nextID uint64
	subs   map[uint64]*Subscription
	seq    atomic.Uint64
}

// Subscription is a channel-backed event subscription.
type Subscription struct {
	bus    *EventBus
	id     uint64
	ch     chan Event
	done   chan struct{}
	runID  string
	closed sync.Once
}

// NewEventBus creates an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{subs: make(map[uint64]*Subscription)}
}

// Subscribe subscribes to all events using DefaultEventBuffer. The subscription
// is closed automatically when ctx is done. Cancel the context or call Close to
// release resources.
func (b *EventBus) Subscribe(ctx context.Context) *Subscription {
	return b.SubscribeRun(ctx, "", DefaultEventBuffer)
}

// SubscribeBuffer subscribes to all events with an explicit buffer size.
func (b *EventBus) SubscribeBuffer(ctx context.Context, buffer int) *Subscription {
	return b.SubscribeRun(ctx, "", buffer)
}

// SubscribeRun subscribes to events for a single run. An empty runID means all
// runs. A non-positive buffer size uses DefaultEventBuffer.
func (b *EventBus) SubscribeRun(ctx context.Context, runID string, buffer int) *Subscription {
	if buffer <= 0 {
		buffer = DefaultEventBuffer
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sub := &Subscription{
		bus:   b,
		ch:    make(chan Event, buffer),
		done:  make(chan struct{}),
		runID: runID,
	}

	b.mu.Lock()
	if b.closed {
		sub.closeLocked()
		b.mu.Unlock()
		return sub
	}
	if b.subs == nil {
		b.subs = make(map[uint64]*Subscription)
	}
	b.nextID++
	sub.id = b.nextID
	b.subs[sub.id] = sub
	b.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			sub.Close()
		case <-sub.done:
		}
	}()
	return sub
}

// Events returns the receive side of the subscription.
func (s *Subscription) Events() <-chan Event {
	if s == nil {
		return nil
	}
	return s.ch
}

// C is an alias for Events, convenient for select statements.
func (s *Subscription) C() <-chan Event {
	return s.Events()
}

// Close removes the subscription from its bus and closes the event channel.
// Close is idempotent.
func (s *Subscription) Close() {
	if s == nil || s.bus == nil {
		return
	}
	s.bus.remove(s.id)
	s.closeLocked()
}

func (s *Subscription) closeLocked() {
	s.closed.Do(func() {
		close(s.ch)
		close(s.done)
	})
}

func (b *EventBus) remove(id uint64) {
	b.mu.Lock()
	delete(b.subs, id)
	b.mu.Unlock()
}

// Publish sends an event to every matching subscriber without blocking. Time
// and Sequence are filled in when omitted/zero.
func (b *EventBus) Publish(ev Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	ev.Sequence = b.seq.Add(1)

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, sub := range b.subs {
		if sub.runID != "" && ev.RunID != sub.runID {
			continue
		}
		sub.enqueue(ev)
	}
}

func (s *Subscription) enqueue(ev Event) {
	select {
	case s.ch <- ev:
		return
	default:
	}
	// Buffer is full: drop the oldest event and keep the latest progress.
	select {
	case <-s.ch:
	default:
	}
	select {
	case s.ch <- ev:
	default:
	}
}

// Close closes the bus and all current subscriptions. It is idempotent.
func (b *EventBus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*Subscription, 0, len(b.subs))
	for _, sub := range b.subs {
		subs = append(subs, sub)
	}
	b.subs = make(map[uint64]*Subscription)
	for _, sub := range subs {
		sub.closeLocked()
	}
	b.mu.Unlock()
}

// Closed reports whether the bus has been closed.
func (b *EventBus) Closed() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.closed
}
