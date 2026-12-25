// Package scheduler runs Drey backups and jobs on their embedded cron
// schedules.
//
// It is the in-process implementation of Spec §4.1: enabled schedule_json rows
// from the backups and jobs tables are registered with a robfig/cron
// engine, each schedule keeps its own timezone, and overlapping activations
// honour the schedule's overlap_policy. The scheduler owns no transport
// concerns; it talks to the persistence layer through the narrow Store
// interface and to backup/job execution through Trigger, so both can be
// replaced in tests and by future adapters.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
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
	// timezone or unsupported overlap policy.
	ErrInvalidSchedule = errors.New("scheduler: invalid schedule")
)

const (
	// defaultQueuePollInterval is how often a queued activation re-checks
	// whether the previous run has finished.
	defaultQueuePollInterval = 5 * time.Second
	// maxPendingQueuedPerSchedule is the queue_policy slot count. One pending
	// activation per target keeps a slow run from building an avalanche.
	maxPendingQueuedPerSchedule = 1
)

// Store is the narrow persistence port the scheduler needs. *store.Store
// satisfies it.
type Store interface {
	// ListEnabledBackupSchedules returns backups with an active embedded schedule.
	ListEnabledBackupSchedules(ctx context.Context) ([]store.Backup, error)
	// ListEnabledJobSchedules returns jobs with an active embedded schedule.
	ListEnabledJobSchedules(ctx context.Context) ([]store.Job, error)
	// ListRunsByBackup returns runs of one backup, newest first.
	ListRunsByBackup(ctx context.Context, backupID string) ([]store.Run, error)
	// ListJobRunsByJob returns runs of one job, newest first.
	ListJobRunsByJob(ctx context.Context, jobID string, limit ...int) ([]store.JobRun, error)
	// UpdateBackupScheduleRunTimes persists the embedded schedule timestamps.
	UpdateBackupScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Backup, error)
	// UpdateJobScheduleRunTimes persists the embedded schedule timestamps.
	UpdateJobScheduleRunTimes(ctx context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Job, error)
}

var _ Store = (*store.Store)(nil)

// Trigger launches a backup or a job run.
//
// Implementations must persist the run synchronously (with status running)
// before returning so the scheduler can observe it on the next tick; the actual
// execution may continue asynchronously. Returning an error means no run was
// started and the tick is logged as failed.
type Trigger interface {
	TriggerBackup(ctx context.Context, backup store.Backup) error
	TriggerJob(ctx context.Context, job store.Job) error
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

// WithTestTickInterval is a test-only option that makes every registered cron
// schedule advance by interval on Next() instead of evaluating the real
// crontab gap. Production callers must not pass it; cmd/server wires it only
// under the explicit DREY_TEST_MODE=1 guard for black-box smoke tests.
func WithTestTickInterval(interval time.Duration) Option {
	return func(s *Scheduler) {
		if interval > 0 {
			s.testTickInterval = interval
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

type targetKind int

const (
	targetBackup targetKind = iota + 1
	targetJob
)

func (k targetKind) String() string {
	if k == targetBackup {
		return "backup"
	}
	return "job"
}

// target is one registered schedule and the backup or job that owns it.
type target struct {
	kind     targetKind
	backup   *store.Backup
	job      *store.Job
	schedule store.Schedule
}

func (t target) id() string {
	if t.kind == targetBackup {
		if t.backup == nil {
			return ""
		}
		return t.backup.ID
	}
	if t.job == nil {
		return ""
	}
	return t.job.ID
}

func (t target) name() string {
	if t.kind == targetBackup {
		if t.backup == nil {
			return ""
		}
		return t.backup.Name
	}
	if t.job == nil {
		return ""
	}
	return t.job.Name
}

func (t target) key() string {
	return t.kind.String() + ":" + t.id()
}

// entry is one registered schedule. spec and loc are immutable; target is
// guarded by Scheduler.mu, and the queue slot by fireMu.
type entry struct {
	target        target
	spec          cron.Schedule
	loc           *time.Location
	cronID        cron.EntryID
	fireMu        sync.Mutex
	pendingQueued bool
}

// Scheduler registers enabled embedded schedules with a cron engine and fires
// them.
type Scheduler struct {
	store            Store
	trigger          Trigger
	logger           *slog.Logger
	now              func() time.Time
	queuePoll        time.Duration
	testTickInterval time.Duration
	pausedFlag       atomic.Bool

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

// Start loads every enabled backup and job schedule from the store,
// registers it with the cron engine and persists its next_run_at. Invalid
// stored schedules are logged and skipped instead of preventing startup.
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

	targets, err := s.loadTargets(ctx)
	if err != nil {
		return err
	}
	if err := s.reloadPauseSetting(ctx); err != nil {
		return err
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
	s.entries = make(map[string]*entry, len(targets))
	nextRuns := make(map[string]time.Time, len(targets))
	prepared := make(map[string]target, len(targets))
	for _, stored := range targets {
		normalized, spec, loc, err := prepareTarget(stored)
		if err != nil {
			s.logger.Error("scheduler: skipping invalid schedule",
				"kind", stored.kind.String(), "id", stored.id(), "name", stored.name(), "error", err)
			continue
		}
		s.addEntryLocked(normalized, spec, loc)
		nextRuns[normalized.key()] = locatedSchedule{base: spec, loc: loc, testTick: s.testTickInterval}.Next(now)
		prepared[normalized.key()] = normalized
	}
	engine := s.cron
	s.started = true
	s.mu.Unlock()

	for key, next := range nextRuns {
		s.persistNextRun(runCtx, prepared[key], next)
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

// Reload re-reads the enabled backup and job schedules and reconciles the
// cron engine with them: new schedules are added, changed ones re-registered,
// and rows that were disabled or deleted are removed. It is safe to call while
// the scheduler runs.
func (s *Scheduler) Reload(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.reloadPauseSetting(ctx); err != nil {
		return err
	}
	targets, err := s.loadTargets(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: reload schedules: %w", err)
	}
	now := s.now()

	s.mu.Lock()
	if !s.started || s.cron == nil {
		s.mu.Unlock()
		return ErrNotStarted
	}
	desired := make(map[string]struct{}, len(targets))
	nextRuns := make(map[string]time.Time, len(targets))
	prepared := make(map[string]target, len(targets))
	for _, stored := range targets {
		normalized, spec, loc, err := prepareTarget(stored)
		if err != nil {
			s.logger.Error("scheduler: skipping invalid schedule on reload",
				"kind", stored.kind.String(), "id", stored.id(), "name", stored.name(), "error", err)
			continue
		}
		key := normalized.key()
		desired[key] = struct{}{}
		nextRuns[key] = locatedSchedule{base: spec, loc: loc, testTick: s.testTickInterval}.Next(now)
		prepared[key] = normalized

		existing := s.entries[key]
		switch {
		case existing == nil:
			s.addEntryLocked(normalized, spec, loc)
		case existing.target.schedule.CronExpr != normalized.schedule.CronExpr ||
			existing.target.schedule.Timezone != normalized.schedule.Timezone:
			s.cron.Remove(existing.cronID)
			delete(s.entries, key)
			s.addEntryLocked(normalized, spec, loc)
		default:
			existing.target = normalized
		}
	}
	for key, e := range s.entries {
		if _, keep := desired[key]; keep {
			continue
		}
		s.cron.Remove(e.cronID)
		delete(s.entries, key)
	}
	runCtx := s.ctx
	s.mu.Unlock()

	for key, next := range nextRuns {
		s.persistNextRun(runCtx, prepared[key], next)
	}
	s.logger.Debug("scheduler: reloaded", "schedules", len(nextRuns))
	return nil
}

func (s *Scheduler) reloadPauseSetting(ctx context.Context) error {
	pauseStore, ok := s.store.(interface {
		GetBackupsPaused(context.Context) (bool, error)
	})
	if !ok {
		return nil
	}
	paused, err := pauseStore.GetBackupsPaused(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: load global backup pause setting: %w", err)
	}
	s.pausedFlag.Store(paused)
	return nil
}

func (s *Scheduler) loadTargets(ctx context.Context) ([]target, error) {
	backups, err := s.store.ListEnabledBackupSchedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load enabled backup schedules: %w", err)
	}
	jobs, err := s.store.ListEnabledJobSchedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("scheduler: load enabled job schedules: %w", err)
	}
	targets := make([]target, 0, len(backups)+len(jobs))
	for i := range backups {
		backup := backups[i]
		targets = append(targets, target{kind: targetBackup, backup: &backup, schedule: backup.Schedule})
	}
	for i := range jobs {
		job := jobs[i]
		targets = append(targets, target{
			kind: targetJob, job: &job, schedule: job.Schedule,
		})
	}
	return targets, nil
}

// addEntryLocked registers one cron job. s.mu must be held.
func (s *Scheduler) addEntryLocked(t target, spec cron.Schedule, loc *time.Location) *entry {
	e := &entry{target: t, spec: spec, loc: loc}
	e.cronID = s.cron.Schedule(
		locatedSchedule{base: spec, loc: loc, testTick: s.testTickInterval},
		cron.FuncJob(func() { s.fire(e) }),
	)
	s.entries[t.key()] = e
	return e
}

// SetBackupsPaused updates the in-memory global backup pause switch. Paused
// state persists in app_settings.backups_paused and is loaded on Start.
func (s *Scheduler) SetBackupsPaused(paused bool) {
	s.pausedFlag.Store(paused)
}

// BackupsPaused reports the current global backup pause switch.
func (s *Scheduler) BackupsPaused() bool {
	return s.pausedFlag.Load()
}

// NextBackupRun is the earliest upcoming backup schedule activation known to
// the running scheduler.
type NextBackupRun struct {
	BackupID   string
	BackupName string
	NextRunAt  time.Time
}

// NextBackupRun returns the real next trigger time among registered backup
// schedules, evaluated from the cron spec in the schedule's timezone. It
// returns ok=false when the scheduler is not started or has no active backup
// schedule. Global pause handling is left to the caller so the scheduler keeps
// reporting truthful times while paused.
func (s *Scheduler) NextBackupRun() (NextBackupRun, bool) {
	if s == nil {
		return NextBackupRun{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.cron == nil {
		return NextBackupRun{}, false
	}
	now := s.now()
	var (
		best  NextBackupRun
		found bool
	)
	for _, e := range s.entries {
		if e == nil || e.target.kind != targetBackup || e.target.backup == nil {
			continue
		}
		if !e.target.schedule.Active() {
			continue
		}
		next := locatedSchedule{base: e.spec, loc: e.loc, testTick: s.testTickInterval}.Next(now)
		if next.IsZero() {
			continue
		}
		if !found || next.Before(best.NextRunAt) ||
			(next.Equal(best.NextRunAt) && e.target.id() < best.BackupID) {
			best = NextBackupRun{
				BackupID:   e.target.id(),
				BackupName: e.target.name(),
				NextRunAt:  next,
			}
			found = true
		}
	}
	return best, found
}

func backupPauseApplies(target target) bool {
	managedBy := ""
	switch target.kind {
	case targetBackup:
		if target.backup == nil {
			return false
		}
		managedBy = target.backup.ManagedBy
	case targetJob:
		if target.job == nil {
			return false
		}
		managedBy = target.job.ManagedBy
	default:
		return false
	}
	// Only non-git:* backups and jobs are paused; GitOps-managed schedules
	// keep running. In-flight runs finish naturally.
	return !strings.HasPrefix(strings.TrimSpace(managedBy), "git:")
}

func (s *Scheduler) skipPausedBackup(target target) bool {
	if !s.pausedFlag.Load() || !backupPauseApplies(target) {
		return false
	}
	s.logger.Debug("scheduler: backup paused globally",
		"kind", target.kind.String(), "id", target.id(), "name", target.name())
	return true
}

// fire handles one cron activation of e.
func (s *Scheduler) fire(e *entry) {
	e.fireMu.Lock()
	defer e.fireMu.Unlock()

	s.mu.Lock()
	live := s.started && s.entries[e.target.key()] == e
	ctx := s.ctx
	target := e.target
	s.mu.Unlock()
	if !live || ctx == nil || ctx.Err() != nil {
		return
	}
	if s.skipPausedBackup(target) {
		return
	}
	schedule := target.schedule

	status, active, err := s.activeRun(ctx, target)
	if err != nil {
		s.logger.Error("scheduler: cannot determine active run",
			"kind", target.kind.String(), "id", target.id(), "name", target.name(), "error", err)
		return
	}
	if active {
		switch schedule.OverlapPolicy {
		case store.ScheduleOverlapQueue:
			if e.pendingQueued {
				s.logger.Warn("scheduler: tick dropped, queue slot already occupied",
					"kind", target.kind.String(), "id", target.id(), "name", target.name(),
					"active_status", status)
				return
			}
			e.pendingQueued = true
			if !s.queueDrain(e, ctx) {
				e.pendingQueued = false
				return
			}
			s.logger.Debug("scheduler: tick queued behind active run",
				"kind", target.kind.String(), "id", target.id(), "name", target.name(),
				"active_status", status, "pending_slots", maxPendingQueuedPerSchedule)
		default:
			s.logger.Debug("scheduler: tick skipped, previous run still active",
				"kind", target.kind.String(), "id", target.id(), "name", target.name(),
				"active_status", status, "overlap_policy", string(store.ScheduleOverlapSkip))
		}
		return
	}

	s.launch(e, ctx)
}

// queueDrain starts the single drain goroutine for e. The WaitGroup Add is
// performed under s.mu so it can never race with Stop's Wait.
func (s *Scheduler) queueDrain(e *entry, ctx context.Context) bool {
	s.mu.Lock()
	if !s.started || s.ctx == nil || s.ctx.Err() != nil || s.entries[e.target.key()] != e {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go s.drainQueued(e, ctx)
	return true
}

// drainQueued waits for the active run to finish, then triggers exactly one
// queued activation. Only one drain goroutine exists per target.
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
		live := s.started && s.entries[e.target.key()] == e
		ctx := s.ctx
		target := e.target
		s.mu.Unlock()
		if !live || ctx == nil || ctx.Err() != nil {
			e.pendingQueued = false
			e.fireMu.Unlock()
			return
		}
		// A global pause defers an already-queued activation instead of
		// dropping it: keep the pending slot occupied, re-check on each poll,
		// and fire it once after the pause is lifted (provided the target is
		// still registered and no run is active).
		if s.pausedFlag.Load() && backupPauseApplies(target) {
			e.fireMu.Unlock()
			continue
		}

		_, active, err := s.activeRun(ctx, target)
		if err != nil {
			e.fireMu.Unlock()
			s.logger.Error("scheduler: cannot determine active run while queued",
				"kind", target.kind.String(), "id", target.id(), "name", target.name(), "error", err)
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
	target := e.target
	s.mu.Unlock()

	now := s.now()
	next := locatedSchedule{base: e.spec, loc: e.loc, testTick: s.testTickInterval}.Next(now)
	if err := s.triggerTarget(ctx, target); err != nil {
		s.logger.Error("scheduler: trigger failed",
			"kind", target.kind.String(), "id", target.id(), "name", target.name(), "error", err)
		return
	}
	s.logger.Debug("scheduler: schedule triggered",
		"kind", target.kind.String(), "id", target.id(), "name", target.name(),
		"last_run_at", now, "next_run_at", next)

	lastRun, nextRun := now, next
	updated, err := s.updateTargetTimes(ctx, target, &lastRun, &nextRun)
	if err != nil {
		s.logger.Error("scheduler: persist run times failed",
			"kind", target.kind.String(), "id", target.id(), "name", target.name(), "error", err)
		return
	}
	s.mu.Lock()
	if s.entries[updated.key()] == e {
		e.target = updated
	}
	s.mu.Unlock()
}

func (s *Scheduler) triggerTarget(ctx context.Context, target target) error {
	switch target.kind {
	case targetBackup:
		if target.backup == nil {
			return errors.New("scheduler: backup target is missing")
		}
		return s.trigger.TriggerBackup(ctx, *target.backup)
	default:
		if target.job == nil {
			return errors.New("scheduler: job target is missing")
		}
		return s.trigger.TriggerJob(ctx, *target.job)
	}
}

func (s *Scheduler) persistNextRun(ctx context.Context, target target, next time.Time) {
	if ctx == nil {
		return
	}
	value := next
	if _, err := s.updateTargetTimes(ctx, target, nil, &value); err != nil {
		s.logger.Error("scheduler: persist next run failed",
			"kind", target.kind.String(), "id", target.id(), "error", err)
	}
}

func (s *Scheduler) updateTargetTimes(ctx context.Context, target target, lastRunAt, nextRunAt *time.Time) (target, error) {
	switch target.kind {
	case targetBackup:
		updated, err := s.store.UpdateBackupScheduleRunTimes(ctx, target.id(), lastRunAt, nextRunAt)
		if err != nil {
			return target, err
		}
		backup := *updated
		target.backup = &backup
		target.schedule = backup.Schedule
		return target, nil
	default:
		updated, err := s.store.UpdateJobScheduleRunTimes(ctx, target.id(), lastRunAt, nextRunAt)
		if err != nil {
			return target, err
		}
		job := *updated
		target.job = &job
		target.schedule = job.Schedule
		return target, nil
	}
}

// activeRun reports whether the newest run of the backup/job is still
// running (or, for jobs, waiting for approval).
func (s *Scheduler) activeRun(ctx context.Context, target target) (string, bool, error) {
	switch target.kind {
	case targetBackup:
		runs, err := s.store.ListRunsByBackup(ctx, target.id())
		if err != nil {
			return "", false, err
		}
		if len(runs) == 0 {
			return "", false, nil
		}
		status := runs[0].Status
		return string(status), status == store.RunStatusRunning, nil
	default:
		runs, err := s.store.ListJobRunsByJob(ctx, target.id(), 1)
		if err != nil {
			return "", false, err
		}
		if len(runs) == 0 {
			return "", false, nil
		}
		status := runs[0].Status
		active := status == store.JobRunRunning || status == store.JobRunWaitingApproval
		return string(status), active, nil
	}
}

// locatedSchedule evaluates a 5-field cron spec in its schedule's timezone.
// This is equivalent to running the job on a cron.Cron configured with
// cron.WithLocation(loc), but lets one engine host schedules in many zones.
type locatedSchedule struct {
	base     cron.Schedule
	loc      *time.Location
	testTick time.Duration
}

// Next implements cron.Schedule. When the test-only tick interval is
// configured, schedules advance by that interval instead of the real crontab
// gap; otherwise the expression is evaluated in the schedule's timezone.
func (l locatedSchedule) Next(t time.Time) time.Time {
	if l.testTick > 0 {
		return t.Add(l.testTick)
	}
	return l.base.Next(t.In(l.loc))
}

// prepareTarget validates a stored target and normalizes its defaults.
func prepareTarget(stored target) (target, cron.Schedule, *time.Location, error) {
	normalized, spec, loc, err := prepareSchedule(stored.schedule)
	if err != nil {
		return target{}, nil, nil, fmt.Errorf("%s %q: %w", stored.kind.String(), stored.id(), err)
	}
	stored.schedule = normalized
	return stored, spec, loc, nil
}

// prepareSchedule validates a stored schedule and normalizes defaults.
func prepareSchedule(schedule store.Schedule) (store.Schedule, cron.Schedule, *time.Location, error) {
	normalized := schedule
	normalized.CronExpr = strings.TrimSpace(schedule.CronExpr)
	if normalized.CronExpr == "" {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: empty cron expression", ErrInvalidSchedule)
	}
	if strings.HasPrefix(strings.ToUpper(normalized.CronExpr), "CRON_TZ=") {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: use the timezone field, not CRON_TZ", ErrInvalidSchedule)
	}

	loc := time.UTC
	timezone := strings.TrimSpace(schedule.Timezone)
	if timezone != "" {
		loaded, err := time.LoadLocation(timezone)
		if err != nil {
			return store.Schedule{}, nil, nil, fmt.Errorf("%w: unknown timezone %q", ErrInvalidSchedule, timezone)
		}
		loc = loaded
	}
	normalized.Timezone = loc.String()

	spec, err := fiveFieldParser.Parse(normalized.CronExpr)
	if err != nil {
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: invalid 5-field cron expression %q: %v",
			ErrInvalidSchedule, normalized.CronExpr, err)
	}

	switch normalized.OverlapPolicy {
	case "":
		normalized.OverlapPolicy = store.ScheduleOverlapSkip
	case store.ScheduleOverlapSkip, store.ScheduleOverlapQueue:
	default:
		return store.Schedule{}, nil, nil, fmt.Errorf("%w: unsupported overlap policy %q",
			ErrInvalidSchedule, normalized.OverlapPolicy)
	}

	return normalized, spec, loc, nil
}

// cronLogAdapter forwards robfig/cron logs to slog.
type cronLogAdapter struct {
	logger *slog.Logger
}

// Info implements cron.Logger.
func (a cronLogAdapter) Info(msg string, keysAndValues ...any) {
	a.logger.Debug("scheduler cron: "+msg, keysAndValues...)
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
