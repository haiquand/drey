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

type syncApplyState struct {
	applying bool
	commit   string
	queued   int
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

func (e *Engine) beginApply(syncID string) error {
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

func (e *Engine) endApply(syncID string) int {
	if e == nil {
		return 0
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.ensureLocked(id)
	state.applying = false
	state.commit = ""
	queued := state.queued
	state.queued = 0
	return queued
}

// Applying reports whether an apply is currently running for syncID and, when
// known, the commit SHA it is applying.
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
// apply is in progress for syncID.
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

// TryQueueWebhook atomically queues a webhook when an apply is in progress.
// It returns (false, 0) when no apply is active so the caller can proceed with
// the normal synchronous plan/apply path.
func (e *Engine) TryQueueWebhook(syncID string) (bool, int) {
	if e == nil {
		return false, 0
	}
	id := strings.TrimSpace(syncID)
	e.applies.mu.Lock()
	defer e.applies.mu.Unlock()
	state := e.applies.states[id]
	if state == nil || !state.applying {
		return false, 0
	}
	state.queued++
	return true, state.queued
}

// scheduleQueuedWebhookRefresh runs one coalesced Refresh/plan (and auto-apply
// when configured) for the latest queued commit after an apply converges. It
// is asynchronous, bounded and detached so it can never deadlock an apply or
// block shutdown forever.
func (e *Engine) scheduleQueuedWebhookRefresh(syncID string) {
	id := strings.TrimSpace(syncID)
	if id == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		plan, err := e.PlanWithRequest(ctx, PlanRequest{
			SyncID:  id,
			Trigger: store.AuditTriggerWebhook,
			Actor:   "webhook:queued",
		})
		if err != nil || plan == nil {
			return
		}
		cfg, err := e.store.GetGitSyncByID(ctx, id)
		if err != nil || cfg == nil || !cfg.AutoApply {
			return
		}
		_, _ = e.Apply(ctx, ApplyRequest{
			SyncID:    id,
			Trigger:   store.AuditTriggerWebhook,
			Actor:     "webhook:queued",
			AutoApply: true,
		})
	}()
}
