package sync

import (
	"context"
	"errors"
	"strings"
	stdsync "sync"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// ErrApplyInProgress reports that a sync already has an apply running. Callers
// surface it as 409 Conflict and must not mutate sync configuration.
var ErrApplyInProgress = errors.New("gitops sync: apply already in progress")

const queuedRefreshTimeout = 2 * time.Minute

type syncApplyState struct {
	applying       bool
	commit         string
	queued         int
	refreshRunning bool
	requeue        bool
}

type applyCoordinator struct {
	mu     stdsync.Mutex
	states map[string]*syncApplyState
}

func (c *applyCoordinator) ensureLocked(syncID string) *syncApplyState {
	if c.states == nil {
		c.states = make(map[string]*syncApplyState)
	}
	state := c.states[syncID]
	if state == nil {
		state = &syncApplyState{}
		c.states[syncID] = state
	}
	return state
}

func (e *Engine) beginApply(syncID string, clearQueued bool) error {
	if e == nil {
		return errors.New("gitops sync: engine is nil")
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.ensureLocked(id)
	if state.applying {
		return ErrApplyInProgress
	}
	state.applying = true
	state.commit = ""
	if clearQueued {
		state.queued = 0
		state.requeue = false
	}
	return nil
}

func (e *Engine) setApplyingCommit(syncID, commit string) {
	if e == nil {
		return
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.ensureLocked(id)
	if state.applying {
		state.commit = strings.TrimSpace(commit)
	}
}

// endApply clears the applying flag and atomically schedules (or marks for the
// already-running worker) the coalesced follow-up refresh when webhooks were
// queued during the apply.
func (e *Engine) endApply(syncID string) {
	if e == nil {
		return
	}
	id := strings.TrimSpace(syncID)
	startWorker := false
	e.applies.mu.Lock()
	state := e.applies.ensureLocked(id)
	state.applying = false
	state.commit = ""
	if state.queued > 0 {
		if state.refreshRunning {
			state.requeue = true
		} else {
			state.refreshRunning = true
			state.requeue = false
			startWorker = true
		}
	}
	e.applies.mu.Unlock()
	if startWorker {
		e.startQueuedRefreshWorker(id)
	}
}

// Applying reports whether an apply is currently running for syncID and, when
// known, the commit SHA it is applying. Plans never set this flag.
func (e *Engine) Applying(syncID string) (bool, string) {
	if e == nil {
		return false, ""
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.states[id]
	if state == nil {
		return false, ""
	}
	return state.applying, state.commit
}

// QueuedWebhookCount returns the in-memory number of webhooks queued while an
// apply or queued-refresh handoff is active for syncID.
func (e *Engine) QueuedWebhookCount(syncID string) int {
	if e == nil {
		return 0
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.states[id]
	if state == nil {
		return 0
	}
	return state.queued
}

// TryQueueWebhook atomically queues a webhook when an apply or queued-refresh
// handoff is active. It returns (false, count) during ordinary plans so the
// caller proceeds with the normal synchronous plan/apply path.
func (e *Engine) TryQueueWebhook(syncID string) (bool, int) {
	if e == nil {
		return false, 0
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.ensureLocked(id)
	if !state.applying && !state.refreshRunning {
		return false, state.queued
	}
	state.queued++
	return true, state.queued
}

// QueueWebhook unconditionally coalesces a valid webhook into the current
// apply/handoff batch, starting a follow-up refresh worker when no apply or
// worker is active. It is used when a webhook loses an apply race and must
// still return 202 queued instead of 409.
func (e *Engine) QueueWebhook(syncID string) int {
	if e == nil {
		return 0
	}
	id := strings.TrimSpace(syncID)
	startWorker := false
	e.applies.mu.Lock()
	state := e.applies.ensureLocked(id)
	state.queued++
	if !state.applying && !state.refreshRunning {
		state.refreshRunning = true
		state.requeue = false
		startWorker = true
	}
	count := state.queued
	e.applies.mu.Unlock()
	if startWorker {
		e.startQueuedRefreshWorker(id)
	}
	return count
}

// startQueuedRefreshWorker starts the single coalesced worker for syncID if
// the engine lifecycle is still open. The refreshRun flag was set atomically
// by the caller under applies.mu.
func (e *Engine) startQueuedRefreshWorker(syncID string) {
	e.lifecycleMu.Lock()
	if e.lifecycleClosed {
		e.lifecycleMu.Unlock()
		e.applies.mu.Lock()
		state := e.applies.ensureLocked(syncID)
		state.refreshRunning = false
		state.requeue = false
		e.applies.mu.Unlock()
		return
	}
	if e.lifecycleCtx == nil {
		e.lifecycleCtx, e.lifecycleCancel = context.WithCancel(context.Background())
	}
	e.refreshWG.Add(1)
	e.lifecycleMu.Unlock()
	go e.runQueuedWebhookRefresh(syncID)
}

// Close cancels the engine lifecycle (including any queued refresh worker) and
// waits for the worker to exit. It is idempotent and safe to call from server
// shutdown paths.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	e.lifecycleMu.Lock()
	if !e.lifecycleClosed {
		e.lifecycleClosed = true
		if e.lifecycleCancel != nil {
			e.lifecycleCancel()
		}
	}
	e.lifecycleMu.Unlock()
	e.refreshWG.Wait()
	return nil
}

func (e *Engine) lifecycleIsClosed() bool {
	if e == nil {
		return true
	}
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.lifecycleClosed
}

func (e *Engine) workerContext() (context.Context, context.CancelFunc) {
	e.lifecycleMu.Lock()
	if e.lifecycleCtx == nil {
		e.lifecycleCtx, e.lifecycleCancel = context.WithCancel(context.Background())
	}
	base := e.lifecycleCtx
	e.lifecycleMu.Unlock()
	return context.WithTimeout(base, queuedRefreshTimeout)
}

func (e *Engine) finalizeQueuedRefreshLoop(syncID string) {
	e.applies.mu.Lock()
	state := e.applies.ensureLocked(syncID)
	state.refreshRunning = false
	state.requeue = false
	state.queued = 0
	e.applies.mu.Unlock()
}

// runQueuedWebhookRefresh runs one coalesced Refresh/plan (and auto-apply when
// configured) for the latest queued commit after an apply converges. Webhooks
// accepted before an iteration starts are covered by that iteration's pull.
// Webhooks accepted while the iteration is in flight are never wiped: when the
// refresh has no auto-apply (or an auto-apply queued new work) the worker
// loops for another coalesced refresh; when auto-apply is enabled the apply
// itself re-pulls the latest commit and covers webhooks queued before it began.
func (e *Engine) runQueuedWebhookRefresh(syncID string) {
	defer e.refreshWG.Done()
	for {
		// Consume the batch collected before this refresh iteration. Webhooks
		// arriving after this point increment queued again and are evaluated
		// once this iteration's Plan/Apply completes.
		e.applies.mu.Lock()
		state := e.applies.ensureLocked(syncID)
		state.queued = 0
		state.requeue = false
		e.applies.mu.Unlock()

		ctx, cancel := e.workerContext()
		_, planErr := e.PlanWithRequest(ctx, PlanRequest{
			SyncID:  syncID,
			Trigger: store.AuditTriggerWebhook,
			Actor:   "webhook:queued",
		})
		if planErr != nil {
			cancel()
			e.finalizeQueuedRefreshLoop(syncID)
			return
		}

		cfg, cfgErr := e.store.GetGitSyncByID(ctx, syncID)
		if cfgErr == nil && cfg != nil && (cfg.AutoApply || e.gitopsOnly) {
			for {
				_, applyErr := e.Apply(ctx, ApplyRequest{
					SyncID:             syncID,
					Trigger:            store.AuditTriggerWebhook,
					Actor:              "webhook:queued",
					AutoApply:          true,
					clearQueuedOnStart: true,
				})
				if applyErr == nil {
					break
				}
				if errors.Is(applyErr, ErrApplyInProgress) {
					select {
					case <-ctx.Done():
						cancel()
						e.finalizeQueuedRefreshLoop(syncID)
						return
					case <-time.After(20 * time.Millisecond):
						continue
					}
				}
				break
			}
		}
		iterationCtxErr := ctx.Err()
		cancel()

		closed := e.lifecycleIsClosed()
		e.applies.mu.Lock()
		state = e.applies.ensureLocked(syncID)
		pending := state.queued > 0 || state.requeue
		if pending && !closed && iterationCtxErr == nil {
			// Leave queued/requeue intact; the next iteration clears and
			// consumes them atomically at its start.
			e.applies.mu.Unlock()
			continue
		}
		state.refreshRunning = false
		state.requeue = false
		state.queued = 0
		e.applies.mu.Unlock()
		return
	}
}
