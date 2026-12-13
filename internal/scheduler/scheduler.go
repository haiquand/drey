// Package scheduler runs Drey procedures on cron schedules.
//
// It is the in-process implementation of Spec §4.1: enabled rows from the
// schedules table are registered with a robfig/cron engine, each schedule keeps
// its own timezone, and overlapping activations honour the schedule's
// overlap_policy. The scheduler owns no transport concerns; it talks to the
// persistence layer through the narrow Store interface and to the procedure
// engine through Trigger, so both can be replaced in tests and by future
// adapters.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/haiquand/drey/internal/store"
)

// Package errors. Callers match them with errors.Is.
var (
	// ErrNotStarted reports a mutation that needs a running scheduler.
	ErrNotStarted = errors.New("scheduler: not started")
	// ErrAlreadyStarted reports a second Start call on a running scheduler.
	ErrAlreadyStarted = errors.New("scheduler: already started")
	// ErrInvalidSchedule reports an unparsable cron expression, unknown
	// timezone, missing identifier or unsupported overlap policy.
	ErrInvalidSchedule = errors.New("scheduler: invalid schedule")
)

const (
	// defaultQueuePollInterval is how often a queued activation re-checks
	// whether the previous run has finished.
	defaultQueuePollInterval = 5 * time.Second
	// maxPendingQueuedPerSchedule is the queue_policy slot count. One pending
	// activation per schedule keeps a slow run from building an avalanche.
	maxPendingQueuedPerSchedule = 1
)

// Store is the narrow persistence port the scheduler needs. *store.Store
// satisfies it.
type Store interface {
	// ListEnabledSchedules returns the schedules with enabled = 1.
	ListEnabledSchedules(ctx context.Context) ([]store.Schedule, error)
	// ListProcedureRunsBySchedule returns runs of one schedule, newest first.
	ListProcedureRunsBySchedule(ctx context.Context, scheduleID string, limit ...int) ([]store.ProcedureRun, error)
	// UpdateSchedule applies the non-nil fields of params.
	UpdateSchedule(ctx context.Context, id string, params store.UpdateScheduleParams) (*store.Schedule, error)
}

var _ Store = (*store.Store)(nil)

// Trigger starts a procedure run for a schedule.
//
// Implementations must persist the ProcedureRun synchronously (with
// Trigger=schedule and ScheduleID set, status running) before returning so the
// scheduler can observe it on the next tick; the actual execution may continue
// asynchronously. Returning an error means no run was started and the tick is
// logged as failed.
type Trigger interface {
	TriggerSchedule(ctx context.Context, schedule store.Schedule) error
}

// TriggerFunc adapts a function to Trigger.
type TriggerFunc func(ctx context.Context, schedule store.Schedule) error

// TriggerSchedule implements Trigger.
func (f TriggerFunc) TriggerSchedule(ctx context.Context, schedule store.Schedule) error {
	return f(ctx, schedule)
}

// Option customises a Scheduler.
type Option func(*Scheduler)

// WithLogger sets the operational logger. A discard logger is used by default.
func WithLogger(logger *slog.Logger) Option {
	return func(s *Scheduler) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithClock replaces the time source used for last_run_at/next_run_at.
func WithClock(now func() time.Time) Option {
	return func(s *Scheduler) {
		if now != nil {
			s.now = now
		}
	}
}

// WithQueuePollInterval sets how often a queued activation re-checks whether
// the previous run has finished. It exists mainly for deterministic tests.
func WithQueuePollInterval(interval time.Duration) Option {
	return func(s *Scheduler) {
		if interval > 0 {
			s.queuePoll = interval
		}
	}
}

// entry is one registered schedule. spec and loc are immutable; schedule is
// guarded by Scheduler.mu, and the queue slot by fireMu.
type entry struct {
	schedule      store.Schedule
	spec          cron.Schedule
	loc           *time.Location
	cronID        cron.EntryID
	fireMu        sync.Mutex
	pendingQueued bool
}

// Scheduler registers enabled schedules with a cron engine and fires them.
type Scheduler struct {
	store     Store
	trigger   Trigger
	logger    *slog.Logger
	now       func() time.Time
	queuePoll time.Duration

	mu      sync.Mutex
	started bool
	ctx     context.Context
	cancel  context.CancelFunc
	cron    *cron.Cron
	entries map[string]*entry
	wg      sync.WaitGroup
}

// fiveFieldParser accepts standard 5-field cron only: no seconds, no
// descriptors such as @daily, and no natural-language expressions.
var fiveFieldParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// New returns a scheduler backed by st and trigger. It does not start any
// timer until Start is called.
func New(st Store, trigger Trigger, opts ...Option) (*Scheduler, error) {
	if st == nil {
		return nil, errors.New("scheduler: store is required")
	}
	if trigger == nil {
		return nil, errors.New("scheduler: trigger is required")
	}
	s := &Scheduler{
		store:     st,
		trigger:   trigger,
		logger:    slog.New(slog.NewTextHandler(discardWriter{}, nil)),
		now:       time.Now,
		queuePoll: defaultQueuePollInterval,
		entries:   make(map[string]*entry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Start loads every enabled schedule from the store, registers it with the cron
// engine and persists its next_run_at. Invalid stored schedules are logged and
// skipped instead of preventing the scheduler from starting.
func (s *Scheduler) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return ErrAlreadyStarted
	}
	s.mu.Unlock()

	schedules, err := s.store.ListEnabledSchedules(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: load enabled schedules: %w", err)
	}
	now := s.now()

	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return ErrAlreadyStarted
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.ctx = runCtx
	s.cancel = cancel
	s.cron = cron.New(
		cron.WithLocation(time.UTC),
		cron.WithChain(cron.Recover(cronLogAdapter{logger: s.logger})),
		cron.WithLogger(cronLogAdapter{logger: s.logger}),
	)
	s.entries = make(map[string]*entry, len(schedules))
	nextRuns := make(map[string]time.Time, len(schedules))
	for _, stored := range schedules {
		schedule, spec, loc, err := prepareSchedule(stored)
		if err != nil {
			s.logger.Error("scheduler: skipping invalid schedule",
				"schedule_id", stored.ID, "schedule", stored.Name, "error", err)
			continue
		}
		s.addEntryLocked(schedule, spec, loc)
		nextRuns[schedule.ID] = locatedSchedule{base: spec, loc: loc}.Next(now)
	}
	engine := s.cron
	s.started = true
	s.mu.Unlock()

	for id, next := range nextRuns {
		s.persistNextRun(runCtx, id, next)
	}
	engine.Start()
	s.logger.Info("scheduler: started", "schedules", len(nextRuns))
	return nil
}

// Stop stops accepting activations, cancels queued slots and waits for running
// jobs. It is safe to call more than once.
func (s *Scheduler) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = false
	engine := s.cron
	s.cron = nil
	cancel := s.cancel
	s.cancel = nil
	s.ctx = nil
	s.entries = make(map[string]*entry)
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	var cronDone context.Context
	if engine != nil {
		cronDone = engine.Stop()
	}

	waited := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waited)
	}()

	if cronDone != nil {
		select {
		case <-cronDone.Done():
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case <-waited:
		s.logger.Info("scheduler: stopped")
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// UpsertSchedule validates and registers schedule, replacing any entry with the
// same id. Disabled schedules are removed from the engine. The stored
// next_run_at is refreshed for enabled schedules.
func (s *Scheduler) UpsertSchedule(ctx context.Context, schedule store.Schedule) error {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, spec, loc, err := prepareSchedule(schedule)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if !s.started || s.cron == nil {
		s.mu.Unlock()
		return ErrNotStarted
	}
	existing := s.entries[normalized.ID]
	switch {
	case !normalized.Enabled:
		if existing != nil {
			s.cron.Remove(existing.cronID)
			delete(s.entries, normalized.ID)
		}
	case existing == nil:
		s.addEntryLocked(normalized, spec, loc)
	case existing.schedule.CronExpr != normalized.CronExpr || existing.schedule.Timezone != normalized.Timezone:
		s.cron.Remove(existing.cronID)
		delete(s.entries, normalized.ID)
		s.addEntryLocked(normalized, spec, loc)
	default:
		existing.schedule = normalized
	}
	runCtx := s.ctx
	s.mu.Unlock()

	if !normalized.Enabled {
		return nil
	}
	next := locatedSchedule{base: spec, loc: loc}.Next(s.now())
	s.persistNextRun(runCtx, normalized.ID, next)
	return nil
}

// DeleteSchedule unregisters a schedule. It is idempotent and does not delete
// the row from the store; callers own persistence.
func (s *Scheduler) DeleteSchedule(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return ErrNotStarted
	}
	scheduleID := strings.TrimSpace(id)
	if e, ok := s.entries[scheduleID]; ok {
		if s.cron != nil {
			s.cron.Remove(e.cronID)
		}
		delete(s.entries, scheduleID)
	}
	return nil
}

// Reload re-reads the enabled schedules and reconciles the cron engine with
// them: new schedules are added, changed ones re-registered, and rows that were
// disabled or deleted are removed. It is safe to call while the scheduler runs.
func (s *Scheduler) Reload(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	schedules, err := s.store.ListEnabledSchedules(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: reload schedules: %w", err)
	}
	now := s.now()

	s.mu.Lock()
	if !s.started || s.cron == nil {
		s.mu.Unlock()
		return ErrNotStarted
	}
	desired := make(map[string]struct{}, len(schedules))
	nextRuns := make(map[string]time.Time, len(schedules))
	for _, stored := range schedules {
		schedule, spec, loc, err := prepareSchedule(stored)
		if err != nil {
			s.logger.Error("scheduler: skipping invalid schedule on reload",
				"schedule_id", stored.ID, "schedule", stored.Name, "error", err)
			continue
		}
		desired[schedule.ID] = struct{}{}
		nextRuns[schedule.ID] = locatedSchedule{base: spec, loc: loc}.Next(now)

		existing := s.entries[schedule.ID]
		switch {
		case existing == nil:
			s.addEntryLocked(schedule, spec, loc)
		case existing.schedule.CronExpr != schedule.CronExpr || existing.schedule.Timezone != schedule.Timezone:
			s.cron.Remove(existing.cronID)
			delete(s.entries, schedule.ID)
			s.addEntryLocked(schedule, spec, loc)
		default:
			existing.schedule = schedule
		}
	}
	for id, e := range s.entries {
		if _, keep := desired[id]; keep {
			continue
		}
		s.cron.Remove(e.cronID)
		delete(s.entries, id)
	}
	runCtx := s.ctx
	s.mu.Unlock()

	for id, next := range nextRuns {
		s.persistNextRun(runCtx, id, next)
	}
	s.logger.Info("scheduler: reloaded", "schedules", len(nextRuns))
	return nil
}

// addEntryLocked registers one cron job. s.mu must be held.
func (s *Scheduler) addEntryLocked(schedule store.Schedule, spec cron.Schedule, loc *time.Location) *entry {
	e := &entry{schedule: schedule, spec: spec, loc: loc}
	e.cronID = s.cron.Schedule(
		locatedSchedule{base: spec, loc: loc},
		cron.FuncJob(func() { s.fire(e) }),
	)
	s.entries[schedule.ID] = e
	return e
}

// fire handles one cron activation of e.
func (s *Scheduler) fire(e *entry) {
	e.fireMu.Lock()
	defer e.fireMu.Unlock()

	s.mu.Lock()
	live := s.started && s.entries[e.schedule.ID] == e
	ctx := s.ctx
	schedule := e.schedule
	s.mu.Unlock()
	if !live || ctx == nil || ctx.Err() != nil {
		return
	}

	status, active, err := s.activeRun(ctx, schedule.ID)
	if err != nil {
		s.logger.Error("scheduler: cannot determine active procedure run",
			"schedule_id", schedule.ID, "schedule", schedule.Name, "error", err)
		return
	}
	if active {
		switch schedule.OverlapPolicy {
		case store.ScheduleOverlapQueue:
			if e.pendingQueued {
				s.logger.Warn("scheduler: tick dropped, queue slot already occupied",
					"schedule_id", schedule.ID, "schedule", schedule.Name, "active_status", status)
				return
			}
			e.pendingQueued = true
			if !s.queueDrain(e, ctx) {
				e.pendingQueued = false
				return
			}
			s.logger.Info("scheduler: tick queued behind active run",
				"schedule_id", schedule.ID, "schedule", schedule.Name, "active_status", status,
				"pending_slots", maxPendingQueuedPerSchedule)
		default:
			s.logger.Info("scheduler: tick skipped, previous run still active",
				"schedule_id", schedule.ID, "schedule", schedule.Name, "active_status", status,
				"overlap_policy", string(store.ScheduleOverlapSkip))
		}
		return
	}

	s.launch(e, ctx)
}

// queueDrain starts the single drain goroutine for e. The WaitGroup Add is
// performed under s.mu so it can never race with Stop's Wait.
func (s *Scheduler) queueDrain(e *entry, ctx context.Context) bool {
	s.mu.Lock()
	if !s.started || s.ctx == nil || s.ctx.Err() != nil || s.entries[e.schedule.ID] != e {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go s.drainQueued(e, ctx)
	return true
}

// drainQueued waits for the active run to finish, then triggers exactly one
// queued activation. Only one drain goroutine exists per schedule.
func (s *Scheduler) drainQueued(e *entry, runCtx context.Context) {
	defer s.wg.Done()
	defer func() {
		e.fireMu.Lock()
		e.pendingQueued = false
		e.fireMu.Unlock()
	}()

	ticker := time.NewTicker(s.queuePoll)
	defer ticker.Stop()

	for {
		select {
		case <-runCtx.Done():
			return
		case <-ticker.C:
		}

		e.fireMu.Lock()
		s.mu.Lock()
		live := s.started && s.entries[e.schedule.ID] == e
		ctx := s.ctx
		schedule := e.schedule
		s.mu.Unlock()
		if !live || ctx == nil || ctx.Err() != nil {
			e.pendingQueued = false
			e.fireMu.Unlock()
			return
		}

		_, active, err := s.activeRun(ctx, schedule.ID)
		if err != nil {
			e.fireMu.Unlock()
			s.logger.Error("scheduler: cannot determine active procedure run while queued",
				"schedule_id", schedule.ID, "schedule", schedule.Name, "error", err)
			continue
		}
		if active {
			e.fireMu.Unlock()
			continue
		}

		s.launch(e, ctx)
		e.pendingQueued = false
		e.fireMu.Unlock()
		return
	}
}

// launch triggers one run and records last_run_at/next_run_at. fireMu is held.
func (s *Scheduler) launch(e *entry, ctx context.Context) {
	s.mu.Lock()
	schedule := e.schedule
	s.mu.Unlock()

	now := s.now()
	next := locatedSchedule{base: e.spec, loc: e.loc}.Next(now)
	if err := s.trigger.TriggerSchedule(ctx, schedule); err != nil {
		s.logger.Error("scheduler: trigger failed",
			"schedule_id", schedule.ID, "schedule", schedule.Name, "error", err)
		return
	}
	s.logger.Info("scheduler: schedule triggered",
		"schedule_id", schedule.ID, "schedule", schedule.Name,
		"last_run_at", now, "next_run_at", next)

	lastRun, nextRun := now, next
	updated, err := s.store.UpdateSchedule(ctx, schedule.ID, store.UpdateScheduleParams{
		LastRunAt: &lastRun,
		NextRunAt: &nextRun,
	})
	if err != nil {
		s.logger.Error("scheduler: persist run times failed",
			"schedule_id", schedule.ID, "schedule", schedule.Name, "error", err)
		return
	}
	if updated == nil {
		return
	}
	s.mu.Lock()
	if s.entries[updated.ID] == e {
		e.schedule = *updated
	}
	s.mu.Unlock()
}

func (s *Scheduler) persistNextRun(ctx context.Context, id string, next time.Time) {
	if ctx == nil {
		return
	}
	value := next
	if _, err := s.store.UpdateSchedule(ctx, id, store.UpdateScheduleParams{NextRunAt: &value}); err != nil {
		s.logger.Error("scheduler: persist next run failed", "schedule_id", id, "error", err)
	}
}

// activeRun reports whether the newest run of the schedule is still running or
// waiting for approval.
func (s *Scheduler) activeRun(ctx context.Context, scheduleID string) (store.ProcedureRunStatus, bool, error) {
	runs, err := s.store.ListProcedureRunsBySchedule(ctx, scheduleID, 1)
	if err != nil {
		return "", false, err
	}
	if len(runs) == 0 {
		return "", false, nil
	}
	status := runs[0].Status
	active := status == store.ProcedureRunRunning || status == store.ProcedureRunWaitingApproval
	return status, active, nil
}

// locatedSchedule evaluates a 5-field cron spec in its schedule's timezone.
// This is equivalent to running the job on a cron.Cron configured with
// cron.WithLocation(loc), but lets one engine host schedules in many zones.
type locatedSchedule struct {
	base cron.Schedule
	loc  *time.Location
}

// Next implements cron.Schedule.
func (l locatedSchedule) Next(t time.Time) time.Time {
	return l.base.Next(t.In(l.loc))
}

// prepareSchedule validates a stored schedule and normalizes defaults.
func prepareSchedule(schedule store.Schedule) (store.Schedule, cron.Schedule, *time.Location, error) {
	normalized := schedule
	normalized.ID = strings.TrimSpace(schedule.ID)
	if normalized.ID == "" {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: id is required", ErrInvalidSchedule)
	}
	normalized.ProcedureID = strings.TrimSpace(schedule.ProcedureID)
	if normalized.ProcedureID == "" {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q has no procedure id", ErrInvalidSchedule, normalized.ID)
	}
	normalized.CronExpr = strings.TrimSpace(schedule.CronExpr)
	if normalized.CronExpr == "" {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q has an empty cron expression", ErrInvalidSchedule, normalized.ID)
	}
	if strings.HasPrefix(strings.ToUpper(normalized.CronExpr), "CRON_TZ=") {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q must use the timezone field, not CRON_TZ",
			ErrInvalidSchedule, normalized.ID)
	}

	loc := time.UTC
	timezone := strings.TrimSpace(schedule.Timezone)
	if timezone != "" {
		loaded, err := time.LoadLocation(timezone)
		if err != nil {
			return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q has unknown timezone %q",
				ErrInvalidSchedule, normalized.ID, timezone)
		}
		loc = loaded
	}
	normalized.Timezone = loc.String()

	spec, err := fiveFieldParser.Parse(normalized.CronExpr)
	if err != nil {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q has invalid 5-field cron expression %q: %v",
			ErrInvalidSchedule, normalized.ID, normalized.CronExpr, err)
	}

	switch normalized.OverlapPolicy {
	case "":
		normalized.OverlapPolicy = store.ScheduleOverlapSkip
	case store.ScheduleOverlapSkip, store.ScheduleOverlapQueue:
	default:
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: schedule %q has unsupported overlap policy %q",
			ErrInvalidSchedule, normalized.ID, normalized.OverlapPolicy)
	}

	return normalized, spec, loc, nil
}

// cronLogAdapter forwards robfig/cron logs to slog.
type cronLogAdapter struct {
	logger *slog.Logger
}

// Info implements cron.Logger.
func (a cronLogAdapter) Info(msg string, keysAndValues ...any) {
	a.logger.Info("scheduler cron: "+msg, keysAndValues...)
}

// Error implements cron.Logger.
func (a cronLogAdapter) Error(err error, msg string, keysAndValues ...any) {
	args := make([]any, 0, len(keysAndValues)+2)
	args = append(args, "error", err)
	args = append(args, keysAndValues...)
	a.logger.Error("scheduler cron: "+msg, args...)
}

// discardWriter discards the default logger output in tests and embedders.
type discardWriter struct{}

// Write implements io.Writer.
func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
