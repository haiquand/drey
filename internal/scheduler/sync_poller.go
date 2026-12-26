package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/store"
)

// GitSyncStore is the narrow persistence port the sync poller needs.
// *store.Store satisfies it.
type GitSyncStore interface {
	ListGitSyncs(ctx context.Context) ([]store.GitSync, error)
}

var _ GitSyncStore = (*store.Store)(nil)

// GitSyncEngine executes poll-triggered plans and applies.
// *sync.Engine satisfies it.
type GitSyncEngine interface {
	PlanWithRequest(ctx context.Context, req gitopssync.PlanRequest) (*gitopssync.SyncPlan, error)
	Apply(ctx context.Context, req gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error)
}

var _ GitSyncEngine = (*gitopssync.Engine)(nil)

const (
	// minSyncPollIntervalSec is the minimum accepted poll cadence. The store
	// enforces it on writes; the poller enforces it again as defense-in-depth
	// for rows written by migrations or older binaries.
	minSyncPollIntervalSec = 60
	// defaultSyncPollTimeout bounds one plan/apply poll independently of the
	// scheduling loop's cancellation lifecycle.
	defaultSyncPollTimeout = 5 * time.Minute
)

// SyncPoller watches enabled GitOps syncs and triggers a Plan (and Apply when
// auto_apply is enabled) on their configured poll_interval_sec cadence.
type SyncPoller struct {
	store      GitSyncStore
	engine     GitSyncEngine
	logger     *slog.Logger
	gitopsOnly bool
	// unit is the duration represented by one poll_interval_sec second. It is
	// time.Second in production and can be shortened in deterministic tests.
	unit time.Duration
	// pollTimeout bounds one detached plan/apply poll.
	pollTimeout time.Duration

	mu      sync.Mutex
	started bool
	ctx     context.Context
	cancel  context.CancelFunc
	entries map[string]*syncPollerEntry
	wg      sync.WaitGroup
}

type syncPollerEntry struct {
	cancel   context.CancelFunc
	interval time.Duration
}

// SyncPollerOption customises a SyncPoller.
type SyncPollerOption func(*SyncPoller)

// WithSyncPollerLogger sets the operational logger.
func WithSyncPollerLogger(logger *slog.Logger) SyncPollerOption {
	return func(p *SyncPoller) {
		if logger != nil {
			p.logger = logger
		}
	}
}

// WithSyncPollerIntervalUnit overrides how long one poll_interval_sec second
// lasts. Production leaves the default time.Second; tests shorten it.
func WithSyncPollerIntervalUnit(unit time.Duration) SyncPollerOption {
	return func(p *SyncPoller) {
		if unit > 0 {
			p.unit = unit
		}
	}
}

// WithSyncPollerGitOpsOnly enables strict GitOps-only mode so every polled
// sync attempts an auto-apply after planning even when its stored auto_apply
// flag is false. The engine continues enforcing all conflict, delete and
// non-empty directory guardrails.
func WithSyncPollerGitOpsOnly(enabled bool) SyncPollerOption {
	return func(p *SyncPoller) {
		p.gitopsOnly = enabled
	}
}

// NewSyncPoller creates a poller backed by st and engine. It does not start any
// timer until Start is called.
func NewSyncPoller(st GitSyncStore, engine GitSyncEngine, opts ...SyncPollerOption) (*SyncPoller, error) {
	if st == nil {
		return nil, errors.New("scheduler: git sync store is required")
	}
	if engine == nil {
		return nil, errors.New("scheduler: git sync engine is required")
	}
	p := &SyncPoller{
		store:       st,
		engine:      engine,
		logger:      slog.New(slog.NewTextHandler(discardWriter{}, nil)),
		unit:        time.Second,
		pollTimeout: defaultSyncPollTimeout,
		entries:     make(map[string]*syncPollerEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p, nil
}

// Start loads every enabled GitOps sync with a positive poll interval and
// schedules it.
func (p *SyncPoller) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return ErrAlreadyStarted
	}
	p.mu.Unlock()

	syncs, err := p.store.ListGitSyncs(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: load git syncs: %w", err)
	}

	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return ErrAlreadyStarted
	}
	runCtx, cancel := context.WithCancel(ctx)
	p.ctx = runCtx
	p.cancel = cancel
	p.entries = make(map[string]*syncPollerEntry)
	p.started = true
	scheduled := 0
	for i := range syncs {
		if p.startEntryLocked(runCtx, &syncs[i]) {
			scheduled++
		}
	}
	p.mu.Unlock()
	p.logger.Info("sync poller: started", "syncs", scheduled)
	return nil
}

// Reload reconciles the running poller with the stored git syncs. It is safe to
// call after sync create/update/delete.
func (p *SyncPoller) Reload(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	syncs, err := p.store.ListGitSyncs(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: reload git syncs: %w", err)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.ctx == nil || p.ctx.Err() != nil {
		return ErrNotStarted
	}
	desired := make(map[string]struct{}, len(syncs))
	for i := range syncs {
		cfg := &syncs[i]
		if !p.pollable(cfg) {
			continue
		}
		interval := p.intervalFor(cfg.PollIntervalSec)
		if interval <= 0 {
			continue
		}
		desired[cfg.ID] = struct{}{}
		existing := p.entries[cfg.ID]
		if existing != nil && existing.interval == interval {
			continue
		}
		if existing != nil {
			existing.cancel()
			delete(p.entries, cfg.ID)
		}
		p.startEntryLocked(p.ctx, cfg)
	}
	for id, entry := range p.entries {
		if _, keep := desired[id]; keep {
			continue
		}
		entry.cancel()
		delete(p.entries, id)
	}
	p.logger.Debug("sync poller: reloaded", "syncs", len(desired))
	return nil
}

// Stop cancels every poll timer and waits for in-flight polls to finish. It is
// safe to call more than once.
func (p *SyncPoller) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	p.started = false
	rootCancel := p.cancel
	p.cancel = nil
	p.ctx = nil
	entries := p.entries
	p.entries = make(map[string]*syncPollerEntry)
	p.mu.Unlock()

	if rootCancel != nil {
		rootCancel()
	}
	for _, entry := range entries {
		entry.cancel()
	}

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		p.logger.Info("sync poller: stopped")
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *SyncPoller) pollable(cfg *store.GitSync) bool {
	return cfg != nil && cfg.Enabled && cfg.PollIntervalSec >= minSyncPollIntervalSec
}

func (p *SyncPoller) intervalFor(seconds int) time.Duration {
	if seconds < minSyncPollIntervalSec {
		return 0
	}
	unit := p.unit
	if unit <= 0 {
		unit = time.Second
	}
	return time.Duration(seconds) * unit
}

// startEntryLocked registers one sync timer. p.mu must be held and p.started
// must be true so the WaitGroup Add can never race with Stop's Wait.
func (p *SyncPoller) startEntryLocked(runCtx context.Context, cfg *store.GitSync) bool {
	if !p.pollable(cfg) {
		return false
	}
	interval := p.intervalFor(cfg.PollIntervalSec)
	if interval <= 0 {
		return false
	}
	entryCtx, entryCancel := context.WithCancel(runCtx)
	p.entries[cfg.ID] = &syncPollerEntry{cancel: entryCancel, interval: interval}
	p.wg.Add(1)
	syncID := cfg.ID
	go func() {
		defer p.wg.Done()
		defer entryCancel()
		p.runLoop(entryCtx, syncID, interval)
	}()
	return true
}

func (p *SyncPoller) runLoop(ctx context.Context, syncID string, interval time.Duration) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			p.pollOnce(ctx, syncID)
			if ctx.Err() != nil {
				return
			}
			timer.Reset(interval)
		}
	}
}

func (p *SyncPoller) pollOnce(loopCtx context.Context, syncID string) {
	if loopCtx.Err() != nil {
		return
	}
	// Run the actual plan/apply on a detached per-poll timeout context so a
	// Reload or Stop cancelling the scheduling loop does not abort an in-flight
	// GitOps operation halfway through.
	timeout := p.pollTimeout
	if timeout <= 0 {
		timeout = defaultSyncPollTimeout
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(loopCtx), timeout)
	defer cancel()
	syncs, err := p.store.ListGitSyncs(ctx)
	if err != nil {
		p.logger.Warn("sync poller: reload sync failed", "sync_id", syncID, "error", err)
		return
	}
	var cfg *store.GitSync
	for i := range syncs {
		if syncs[i].ID == syncID {
			cfg = &syncs[i]
			break
		}
	}
	if !p.pollable(cfg) {
		return
	}
	if _, err := p.engine.PlanWithRequest(ctx, gitopssync.PlanRequest{
		SyncID:  cfg.ID,
		Trigger: store.AuditTriggerPoll,
		Actor:   "scheduler",
	}); err != nil {
		if ctx.Err() != nil {
			return
		}
		p.logger.Debug("sync poller: plan failed",
			"sync_id", cfg.ID, "sync_name", cfg.Name, "error", err)
		return
	}
	if !gitopssync.AutoApplyEnabled(cfg, p.gitopsOnly) {
		return
	}
	if _, err := p.engine.Apply(ctx, gitopssync.ApplyRequest{
		SyncID:    cfg.ID,
		Trigger:   store.AuditTriggerPoll,
		Actor:     "scheduler",
		AutoApply: true,
	}); err != nil {
		if ctx.Err() != nil {
			return
		}
		p.logger.Debug("sync poller: apply failed",
			"sync_id", cfg.ID, "sync_name", cfg.Name, "error", err)
	}
}
