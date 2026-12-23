package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// --- fakes ------------------------------------------------------------------

type scheduleUpdate struct {
	kind      targetKind
	id        string
	lastRunAt *time.Time
	nextRunAt *time.Time
}

type fakeStore struct {
	mu         sync.Mutex
	backups    map[string]store.Backup
	jobs       map[string]store.Job
	backupRuns map[string][]store.Run
	jobRuns    map[string][]store.JobRun
	updates    []scheduleUpdate
	listErr    error
	updateErr  error
	paused     bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		backups:    make(map[string]store.Backup),
		jobs:       make(map[string]store.Job),
		backupRuns: make(map[string][]store.Run),
		jobRuns:    make(map[string][]store.JobRun),
	}
}

func (f *fakeStore) GetBackupsPaused(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused, nil
}

func (f *fakeStore) setBackupsPaused(paused bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paused = paused
}

func (f *fakeStore) ListEnabledBackupSchedules(context.Context) ([]store.Backup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]store.Backup, 0, len(f.backups))
	for _, backup := range f.backups {
		if backup.Schedule.Active() {
			out = append(out, backup)
		}
	}
	return out, nil
}

func (f *fakeStore) ListEnabledJobSchedules(context.Context) ([]store.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]store.Job, 0, len(f.jobs))
	for _, job := range f.jobs {
		if job.Schedule.Active() {
			out = append(out, job)
		}
	}
	return out, nil
}

func (f *fakeStore) ListRunsByBackup(_ context.Context, backupID string) ([]store.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Run(nil), f.backupRuns[backupID]...), nil
}

func (f *fakeStore) ListJobRunsByJob(_ context.Context, jobID string, limit ...int) ([]store.JobRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	runs := append([]store.JobRun(nil), f.jobRuns[jobID]...)
	if len(limit) > 0 && limit[0] > 0 && len(runs) > limit[0] {
		runs = runs[:limit[0]]
	}
	return runs, nil
}

func (f *fakeStore) UpdateBackupScheduleRunTimes(_ context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Backup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	backup, ok := f.backups[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if lastRunAt != nil {
		value := *lastRunAt
		backup.Schedule.LastRunAt = &value
	}
	if nextRunAt != nil {
		value := *nextRunAt
		backup.Schedule.NextRunAt = &value
	}
	f.backups[id] = backup
	f.updates = append(f.updates, scheduleUpdate{kind: targetBackup, id: id, lastRunAt: lastRunAt, nextRunAt: nextRunAt})
	result := backup
	return &result, nil
}

func (f *fakeStore) UpdateJobScheduleRunTimes(_ context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	job, ok := f.jobs[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if lastRunAt != nil {
		value := *lastRunAt
		job.Schedule.LastRunAt = &value
	}
	if nextRunAt != nil {
		value := *nextRunAt
		job.Schedule.NextRunAt = &value
	}
	f.jobs[id] = job
	f.updates = append(f.updates, scheduleUpdate{kind: targetJob, id: id, lastRunAt: lastRunAt, nextRunAt: nextRunAt})
	result := job
	return &result, nil
}

func (f *fakeStore) setBackups(backups ...store.Backup) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backups = make(map[string]store.Backup, len(backups))
	for _, backup := range backups {
		f.backups[backup.ID] = backup
	}
}

func (f *fakeStore) setJobs(jobs ...store.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = make(map[string]store.Job, len(jobs))
	for _, job := range jobs {
		f.jobs[job.ID] = job
	}
}

func (f *fakeStore) setActiveBackupRun(backupID string, status store.RunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backupRuns[backupID] = []store.Run{{ID: "run-" + backupID, Status: status, StartedAt: time.Now()}}
}

func (f *fakeStore) setActiveJobRun(jobID string, status store.JobRunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobRuns[jobID] = []store.JobRun{{
		ID: "prun-" + jobID, Status: status, StartedAt: time.Now(),
	}}
}

func (f *fakeStore) setJobRuns(id string, runs ...store.JobRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobRuns[id] = runs
}

func (f *fakeStore) backup(id string) (store.Backup, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	backup, ok := f.backups[id]
	return backup, ok
}

func (f *fakeStore) job(id string) (store.Job, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	job, ok := f.jobs[id]
	return job, ok
}

func (f *fakeStore) updateHistory() []scheduleUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scheduleUpdate(nil), f.updates...)
}

type fakeTrigger struct {
	mu      sync.Mutex
	backups []store.Backup
	jobs    []store.Job
	err     error
	hook    func()
}

func (t *fakeTrigger) TriggerBackup(_ context.Context, backup store.Backup) error {
	t.mu.Lock()
	t.backups = append(t.backups, backup)
	hook := t.hook
	err := t.err
	t.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (t *fakeTrigger) TriggerJob(_ context.Context, job store.Job) error {
	t.mu.Lock()
	t.jobs = append(t.jobs, job)
	hook := t.hook
	err := t.err
	t.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (t *fakeTrigger) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.backups) + len(t.jobs)
}

func (t *fakeTrigger) calledBackups() []store.Backup {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]store.Backup(nil), t.backups...)
}

func (t *fakeTrigger) calledJobs() []store.Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]store.Job(nil), t.jobs...)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testLogger() (*slog.Logger, *syncBuffer) {
	buffer := &syncBuffer{}
	return slog.New(slog.NewTextHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})), buffer
}

func testSchedule(expr, tz string, policy store.ScheduleOverlapPolicy) store.Schedule {
	return store.Schedule{
		Enabled: true, CronExpr: expr, Timezone: tz, OverlapPolicy: policy,
	}
}

func testBackup(id, expr, tz string, policy store.ScheduleOverlapPolicy) store.Backup {
	return store.Backup{ID: id, Name: "backup-" + id, Schedule: testSchedule(expr, tz, policy)}
}

func testJob(id, expr, tz string, policy store.ScheduleOverlapPolicy) store.Job {
	return store.Job{ID: id, Name: "job-" + id, Schedule: testSchedule(expr, tz, policy)}
}

func backupKey(id string) string { return targetBackup.String() + ":" + id }
func jobKey(id string) string    { return targetJob.String() + ":" + id }

func startScheduler(t *testing.T, st Store, trigger Trigger, opts ...Option) *Scheduler {
	t.Helper()
	options := append([]Option{WithQueuePollInterval(2 * time.Millisecond)}, opts...)
	scheduler, err := New(st, trigger, options...)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := scheduler.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return scheduler
}

func testEntry(t *testing.T, s *Scheduler, key string) *entry {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok {
		t.Fatalf("entry %q is not registered", key)
	}
	return e
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// --- cron and timezone validation ------------------------------------------

func TestPrepareScheduleValidatesFiveFieldCron(t *testing.T) {
	valid := []struct {
		name string
		expr string
		tz   string
	}{
		{name: "every five minutes", expr: "*/5 * * * *"},
		{name: "daily utc", expr: "0 2 * * *"},
		{name: "weekday names", expr: "30 6 * * MON-FRI"},
		{name: "month names", expr: "0 0 1 JAN *"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			normalized, spec, loc, err := prepareSchedule(testSchedule(tc.expr, tc.tz, store.ScheduleOverlapSkip))
			if err != nil {
				t.Fatalf("prepareSchedule(%q) error = %v", tc.expr, err)
			}
			if spec == nil || loc == nil {
				t.Fatalf("prepareSchedule(%q) returned nil spec or location", tc.expr)
			}
			if normalized.Timezone != "UTC" {
				t.Fatalf("timezone = %q, want UTC", normalized.Timezone)
			}
		})
	}

	invalid := []struct {
		name     string
		schedule store.Schedule
	}{
		{name: "empty expression", schedule: testSchedule("", "UTC", store.ScheduleOverlapSkip)},
		{name: "six fields", schedule: testSchedule("0 0 2 * * *", "UTC", store.ScheduleOverlapSkip)},
		{name: "descriptor", schedule: testSchedule("@daily", "UTC", store.ScheduleOverlapSkip)},
		{name: "interval descriptor", schedule: testSchedule("@every 1h", "UTC", store.ScheduleOverlapSkip)},
		{name: "natural language", schedule: testSchedule("every day at 2am", "UTC", store.ScheduleOverlapSkip)},
		{name: "CRON_TZ prefix", schedule: testSchedule("CRON_TZ=UTC 0 2 * * *", "UTC", store.ScheduleOverlapSkip)},
		{name: "unknown timezone", schedule: testSchedule("0 2 * * *", "Mars/Olympus", store.ScheduleOverlapSkip)},
		{name: "unknown policy", schedule: testSchedule("0 2 * * *", "UTC", "parallel")},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := prepareSchedule(tc.schedule); !errors.Is(err, ErrInvalidSchedule) {
				t.Fatalf("prepareSchedule() error = %v, want ErrInvalidSchedule", err)
			}
		})
	}
}

func TestPrepareScheduleAppliesTimezone(t *testing.T) {
	reference := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)

	utc, utcSpec, utcLoc, err := prepareSchedule(testSchedule("0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	if err != nil {
		t.Fatalf("prepareSchedule(UTC) error = %v", err)
	}
	if got, want := (locatedSchedule{base: utcSpec, loc: utcLoc}).Next(reference), time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("UTC next = %v, want %v", got, want)
	}
	if utc.Timezone != "UTC" {
		t.Fatalf("normalized UTC timezone = %q", utc.Timezone)
	}

	berlin, berlinSpec, berlinLoc, err := prepareSchedule(testSchedule("0 9 * * *", "Europe/Berlin", store.ScheduleOverlapSkip))
	if err != nil {
		t.Fatalf("prepareSchedule(Europe/Berlin) error = %v", err)
	}
	if got, want := (locatedSchedule{base: berlinSpec, loc: berlinLoc}).Next(reference), time.Date(2026, time.January, 15, 8, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("Berlin next = %v, want %v", got, want)
	}
	if berlin.Timezone != "Europe/Berlin" {
		t.Fatalf("normalized Berlin timezone = %q", berlin.Timezone)
	}
}

func TestTimezoneSurvivesDSTTransition(t *testing.T) {
	_, spec, loc, err := prepareSchedule(testSchedule("0 9 * * *", "America/New_York", store.ScheduleOverlapSkip))
	if err != nil {
		t.Fatalf("prepareSchedule() error = %v", err)
	}
	evaluator := locatedSchedule{base: spec, loc: loc}
	before := time.Date(2026, time.March, 7, 12, 0, 0, 0, time.UTC)
	first := evaluator.Next(before)
	if want := time.Date(2026, time.March, 7, 14, 0, 0, 0, time.UTC); !first.Equal(want) {
		t.Fatalf("first next = %v, want %v", first, want)
	}
	second := evaluator.Next(first)
	if want := time.Date(2026, time.March, 8, 13, 0, 0, 0, time.UTC); !second.Equal(want) {
		t.Fatalf("second next = %v, want %v", second, want)
	}
}

// --- lifecycle --------------------------------------------------------------

func TestNewRequiresStoreAndTrigger(t *testing.T) {
	if _, err := New(nil, &fakeTrigger{}); err == nil {
		t.Fatal("New(nil store) error = nil, want error")
	}
	if _, err := New(newFakeStore(), nil); err == nil {
		t.Fatal("New(nil trigger) error = nil, want error")
	}
}

func TestStartLoadsBackupsAndJobsAndPersistsNextRun(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore()
	fake.setBackups(
		testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip),
		testBackup("b", "30 9 * * *", "Europe/Berlin", store.ScheduleOverlapQueue),
		func() store.Backup {
			disabled := testBackup("disabled", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
			disabled.Schedule.Enabled = false
			return disabled
		}(),
	)
	fake.setJobs(testJob("p", "15 8 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.mu.Lock()
	registered := len(scheduler.entries)
	_, backupA := scheduler.entries[backupKey("a")]
	_, proc := scheduler.entries[jobKey("p")]
	scheduler.mu.Unlock()
	if registered != 3 || !backupA || !proc {
		t.Fatalf("registered = %d (backup a=%v job p=%v), want 3", registered, backupA, proc)
	}

	wantNext := map[string]time.Time{
		backupKey("a"): time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC),
		backupKey("b"): time.Date(2026, time.January, 15, 8, 30, 0, 0, time.UTC),
		jobKey("p"):    time.Date(2026, time.January, 15, 8, 15, 0, 0, time.UTC),
	}
	seen := make(map[string]bool)
	for _, update := range fake.updateHistory() {
		if update.nextRunAt == nil {
			continue
		}
		key := update.kind.String() + ":" + update.id
		seen[key] = true
		if !update.nextRunAt.Equal(wantNext[key]) {
			t.Fatalf("schedule %q next_run_at = %v, want %v", key, update.nextRunAt, wantNext[key])
		}
	}
	if len(seen) != 3 {
		t.Fatalf("persisted next_run_at for %v, want all three", seen)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls = %d, want 0", trigger.count())
	}
}

func TestStartSkipsInvalidStoredSchedules(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	fake.setBackups(testBackup("good", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setJobs(testJob("bad", "not a cron", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithLogger(logger))

	scheduler.mu.Lock()
	_, good := scheduler.entries[backupKey("good")]
	_, bad := scheduler.entries[jobKey("bad")]
	scheduler.mu.Unlock()
	if !good || bad {
		t.Fatalf("entries good=%v bad=%v, want good only", good, bad)
	}
	if !strings.Contains(logs.String(), "skipping invalid schedule") {
		t.Fatalf("log = %q, want invalid-schedule warning", logs.String())
	}
}

func TestStartReturnsStoreError(t *testing.T) {
	fake := newFakeStore()
	fake.listErr = errors.New("database down")
	scheduler, err := New(fake, &fakeTrigger{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "database down") {
		t.Fatalf("Start() error = %v, want store error", err)
	}
	if err := scheduler.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() after failed Start error = %v", err)
	}
}

func TestStartTwiceReturnsAlreadyStarted(t *testing.T) {
	scheduler := startScheduler(t, newFakeStore(), &fakeTrigger{})
	if err := scheduler.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() error = %v, want ErrAlreadyStarted", err)
	}
}

func TestReloadRequiresStart(t *testing.T) {
	scheduler, err := New(newFakeStore(), &fakeTrigger{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Reload(context.Background()); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Reload() error = %v, want ErrNotStarted", err)
	}
}

func TestReloadReconcilesBackupsAndJobs(t *testing.T) {
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setJobs(testJob("p", "0 8 * * *", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{})
	original := testEntry(t, scheduler, backupKey("a"))
	originalCronID := original.cronID

	fake.setBackups(
		testBackup("a", "0 10 * * *", "UTC", store.ScheduleOverlapSkip),
		testBackup("b", "0 11 * * *", "Europe/Berlin", store.ScheduleOverlapSkip),
	)
	fake.setJobs(
		testJob("p", "0 8 * * *", "UTC", store.ScheduleOverlapSkip),
		testJob("q", "0 12 * * *", "UTC", store.ScheduleOverlapQueue),
	)
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	updated := testEntry(t, scheduler, backupKey("a"))
	if updated.cronID == originalCronID {
		t.Fatal("changed schedule was not re-registered on reload")
	}
	if updated.target.schedule.CronExpr != "0 10 * * *" {
		t.Fatalf("schedule a cron = %q", updated.target.schedule.CronExpr)
	}
	testEntry(t, scheduler, backupKey("b"))
	testEntry(t, scheduler, jobKey("p"))
	testEntry(t, scheduler, jobKey("q"))

	fake.setBackups(testBackup("c", "0 12 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setJobs()
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload(second) error = %v", err)
	}
	scheduler.mu.Lock()
	_, hasA := scheduler.entries[backupKey("a")]
	_, hasB := scheduler.entries[backupKey("b")]
	_, hasC := scheduler.entries[backupKey("c")]
	_, hasP := scheduler.entries[jobKey("p")]
	scheduler.mu.Unlock()
	if hasA || hasB || !hasC || hasP {
		t.Fatalf("after reload a=%v b=%v c=%v p=%v, want only c", hasA, hasB, hasC, hasP)
	}
}

// --- overlap policies -------------------------------------------------------

func TestSkipPolicySkipsWhileRunActive(t *testing.T) {
	t.Run("backup", func(t *testing.T) {
		logger, logs := testLogger()
		fake := newFakeStore()
		fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
		trigger := &fakeTrigger{}
		scheduler := startScheduler(t, fake, trigger, WithLogger(logger))
		fake.setActiveBackupRun("a", store.RunStatusRunning)

		scheduler.fire(testEntry(t, scheduler, backupKey("a")))

		if trigger.count() != 0 {
			t.Fatalf("trigger calls = %d, want 0 for active run", trigger.count())
		}
		if !strings.Contains(logs.String(), "tick skipped") {
			t.Fatalf("log = %q, want skip message", logs.String())
		}
		for _, update := range fake.updateHistory() {
			if update.lastRunAt != nil {
				t.Fatal("skipped tick must not persist last_run_at")
			}
		}
	})
	for _, status := range []store.JobRunStatus{
		store.JobRunRunning,
		store.JobRunWaitingApproval,
	} {
		t.Run("job/"+string(status), func(t *testing.T) {
			logger, logs := testLogger()
			fake := newFakeStore()
			fake.setJobs(testJob("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
			trigger := &fakeTrigger{}
			scheduler := startScheduler(t, fake, trigger, WithLogger(logger))
			fake.setActiveJobRun("p", status)

			scheduler.fire(testEntry(t, scheduler, jobKey("p")))

			if trigger.count() != 0 {
				t.Fatalf("trigger calls = %d, want 0 for active run", trigger.count())
			}
			if !strings.Contains(logs.String(), "tick skipped") {
				t.Fatalf("log = %q, want skip message", logs.String())
			}
		})
	}
}

func TestSkipPolicyFiresWhenIdleAndPersistsRunTimes(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.fire(testEntry(t, scheduler, backupKey("a")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
	if got := trigger.calledBackups()[0]; got.ID != "a" {
		t.Fatalf("triggered backup = %+v", got)
	}
	stored, _ := fake.backup("a")
	if stored.Schedule.LastRunAt == nil || !stored.Schedule.LastRunAt.Equal(fixed) {
		t.Fatalf("last_run_at = %v, want %v", stored.Schedule.LastRunAt, fixed)
	}
	if stored.Schedule.NextRunAt == nil || !stored.Schedule.NextRunAt.Equal(fixed.Add(90*time.Minute)) {
		t.Fatalf("next_run_at = %v, want %v", stored.Schedule.NextRunAt, fixed.Add(90*time.Minute))
	}
}

func TestJobScheduleTriggersJobRun(t *testing.T) {
	fake := newFakeStore()
	fake.setJobs(testJob("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)

	scheduler.fire(testEntry(t, scheduler, jobKey("p")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
	if got := trigger.calledJobs(); len(got) != 1 || got[0].ID != "p" {
		t.Fatalf("triggered jobs = %+v", got)
	}
}

func TestSkipPolicyTreatsTerminalNewestRunAsIdle(t *testing.T) {
	fake := newFakeStore()
	fake.setJobs(testJob("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)
	fake.setJobRuns("p",
		store.JobRun{ID: "newest", Status: store.JobRunCompleted},
		store.JobRun{ID: "older", Status: store.JobRunRunning},
	)

	scheduler.fire(testEntry(t, scheduler, jobKey("p")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 (only the newest run decides)", trigger.count())
	}
}

func TestQueuePolicyKeepsSinglePendingSlot(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger,
		WithLogger(logger), WithQueuePollInterval(time.Millisecond))
	e := testEntry(t, scheduler, backupKey("a"))

	fake.setActiveBackupRun("a", store.RunStatusRunning)
	for i := 0; i < 5; i++ {
		scheduler.fire(e)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls = %d, want 0 while previous run is active", trigger.count())
	}
	e.fireMu.Lock()
	pending := e.pendingQueued
	e.fireMu.Unlock()
	if !pending {
		t.Fatal("queued tick did not occupy the single pending slot")
	}
	if !strings.Contains(logs.String(), "queue slot already occupied") {
		t.Fatalf("log = %q, want queue-full message", logs.String())
	}

	fake.setActiveBackupRun("a", store.RunStatusCompleted)
	waitFor(t, 2*time.Second, "queued activation", func() bool { return trigger.count() == 1 })
	waitFor(t, 2*time.Second, "pending slot release", func() bool {
		e.fireMu.Lock()
		defer e.fireMu.Unlock()
		return !e.pendingQueued
	})

	fake.setActiveBackupRun("a", store.RunStatusRunning)
	scheduler.fire(e)
	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 before the second run finishes", trigger.count())
	}
	fake.setActiveBackupRun("a", store.RunStatusCompleted)
	waitFor(t, 2*time.Second, "second queued activation", func() bool { return trigger.count() == 2 })

	if len(fake.updateHistory()) < 2 {
		t.Fatalf("update history = %d, want at least 2", len(fake.updateHistory()))
	}
}

func TestQueuePolicyFiresImmediatelyWhenIdle(t *testing.T) {
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)

	scheduler.fire(testEntry(t, scheduler, backupKey("a")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
}

func TestTriggerErrorIsLoggedAndDoesNotPersistLastRun(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{err: errors.New("engine unavailable")}
	scheduler := startScheduler(t, fake, trigger, WithLogger(logger))

	scheduler.fire(testEntry(t, scheduler, backupKey("a")))

	if !strings.Contains(logs.String(), "trigger failed") {
		t.Fatalf("log = %q, want trigger failure", logs.String())
	}
	for _, update := range fake.updateHistory() {
		if update.lastRunAt != nil {
			t.Fatal("failed trigger must not persist last_run_at")
		}
	}
}

// --- shutdown ---------------------------------------------------------------

func TestStopCancelsPendingQueueAndIsIdempotent(t *testing.T) {
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler, err := New(fake, trigger, WithQueuePollInterval(time.Millisecond))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	fake.setActiveBackupRun("a", store.RunStatusRunning)
	e := testEntry(t, scheduler, backupKey("a"))
	scheduler.fire(e)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := scheduler.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls after Stop = %d, want 0", trigger.count())
	}

	fake.setActiveBackupRun("a", store.RunStatusCompleted)
	time.Sleep(20 * time.Millisecond)
	if trigger.count() != 0 {
		t.Fatalf("queued tick fired after Stop: %d calls", trigger.count())
	}

	scheduler.fire(e)
	if trigger.count() != 0 {
		t.Fatalf("stale entry fired after Stop: %d calls", trigger.count())
	}

	if err := scheduler.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("restart Start() error = %v", err)
	}
	if err := scheduler.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() after restart error = %v", err)
	}
}

func TestStopHonoursContextDeadline(t *testing.T) {
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- scheduler.Stop(ctx) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop() error = %v, want nil or context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() hung")
	}
}

func TestConcurrentLifecycle(t *testing.T) {
	fake := newFakeStore()
	fake.setBackups(testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setJobs(testJob("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithQueuePollInterval(time.Millisecond))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				switch worker % 3 {
				case 0:
					_ = scheduler.Reload(context.Background())
				case 1:
					scheduler.mu.Lock()
					e := scheduler.entries[backupKey("a")]
					scheduler.mu.Unlock()
					if e != nil {
						scheduler.fire(e)
					}
				case 2:
					scheduler.mu.Lock()
					e := scheduler.entries[jobKey("p")]
					scheduler.mu.Unlock()
					if e != nil {
						scheduler.fire(e)
					}
				}
			}
		}(i)
	}
	wg.Wait()

	scheduler.mu.Lock()
	for key, e := range scheduler.entries {
		if e.target.key() != key {
			t.Fatalf("entry %q holds target %q", key, e.target.key())
		}
	}
	scheduler.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := scheduler.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}

func TestSchedulerWithRealStorePersistsNextRun(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	job, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "real-store", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
		Schedule: &store.Schedule{Enabled: true, CronExpr: "0 4 * * *", Timezone: "Europe/Berlin"},
	})
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}

	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	scheduler := startScheduler(t, st, &fakeTrigger{}, WithClock(func() time.Time { return fixed }))
	if scheduler == nil {
		t.Fatal("scheduler is nil")
	}

	stored, err := st.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if stored.Schedule.NextRunAt == nil {
		t.Fatal("next_run_at was not persisted through the real store")
	}
	if want := time.Date(2026, time.January, 16, 3, 0, 0, 0, time.UTC); !stored.Schedule.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at = %v, want %v", stored.Schedule.NextRunAt, want)
	}
}

func TestQueuePolicyDefersPendingActivationDuringGlobalPause(t *testing.T) {
	fake := newFakeStore()
	backup := testBackup("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue)
	backup.ManagedBy = store.DefaultManagedBy
	fake.setBackups(backup)
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithQueuePollInterval(time.Millisecond))
	e := testEntry(t, scheduler, backupKey("a"))

	fake.setActiveBackupRun("a", store.RunStatusRunning)
	scheduler.fire(e)
	waitFor(t, time.Second, "pending queued slot", func() bool {
		e.fireMu.Lock()
		defer e.fireMu.Unlock()
		return e.pendingQueued
	})

	// Enable global pause before the active run completes. The pending queued
	// activation must be deferred rather than silently dropped.
	scheduler.SetBackupsPaused(true)
	fake.setActiveBackupRun("a", store.RunStatusCompleted)
	time.Sleep(30 * time.Millisecond)
	if trigger.count() != 0 {
		t.Fatalf("trigger calls while paused = %d, want 0", trigger.count())
	}
	e.fireMu.Lock()
	pendingWhilePaused := e.pendingQueued
	e.fireMu.Unlock()
	if !pendingWhilePaused {
		t.Fatal("queued activation was dropped by global pause")
	}

	scheduler.SetBackupsPaused(false)
	waitFor(t, 2*time.Second, "deferred queued activation after resume", func() bool {
		return trigger.count() == 1
	})
	waitFor(t, time.Second, "pending slot release after resume", func() bool {
		e.fireMu.Lock()
		defer e.fireMu.Unlock()
		return !e.pendingQueued
	})
	time.Sleep(20 * time.Millisecond)
	if trigger.count() != 1 {
		t.Fatalf("trigger calls after resume = %d, want exactly 1", trigger.count())
	}
}

func TestGlobalPauseSkipsNonGitBackupsAndJobsButNotGitOps(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	uiBackup := testBackup("ui", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	uiBackup.ManagedBy = store.DefaultManagedBy
	gitBackup := testBackup("git", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	gitBackup.ManagedBy = "git:prod"
	fake.setBackups(uiBackup, gitBackup)
	uiJob := testJob("ui-job", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	uiJob.ManagedBy = store.DefaultManagedBy
	gitJob := testJob("git-job", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	gitJob.ManagedBy = "git:prod"
	fake.setJobs(uiJob, gitJob)
	fake.setBackupsPaused(true)
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithLogger(logger))

	if !scheduler.BackupsPaused() {
		t.Fatal("Start() did not load persisted backups_paused setting")
	}
	scheduler.fire(testEntry(t, scheduler, backupKey("ui")))
	scheduler.fire(testEntry(t, scheduler, backupKey("git")))
	scheduler.fire(testEntry(t, scheduler, jobKey("ui-job")))
	scheduler.fire(testEntry(t, scheduler, jobKey("git-job")))

	if got := trigger.calledBackups(); len(got) != 1 || got[0].ID != "git" {
		t.Fatalf("triggered backups while paused = %+v, want only git backup", got)
	}
	if got := trigger.calledJobs(); len(got) != 1 || got[0].ID != "git-job" {
		t.Fatalf("triggered jobs while paused = %+v, want only git job", got)
	}
	if !strings.Contains(logs.String(), "backup paused globally") {
		t.Fatalf("log = %q, want paused skip message", logs.String())
	}

	scheduler.SetBackupsPaused(false)
	scheduler.fire(testEntry(t, scheduler, backupKey("ui")))
	scheduler.fire(testEntry(t, scheduler, jobKey("ui-job")))
	if got := trigger.calledBackups(); len(got) != 2 || got[1].ID != "ui" {
		t.Fatalf("triggered backups after resume = %+v, want ui backup", got)
	}
	if got := trigger.calledJobs(); len(got) != 2 || got[1].ID != "ui-job" {
		t.Fatalf("triggered jobs after resume = %+v, want ui job", got)
	}
}

func TestStrayTestTickEnvWithoutExplicitOptionHasNoEffect(t *testing.T) {
	t.Setenv("DREY_SCHEDULER_TEST_TICK_INTERVAL", "1ms")
	s, err := New(newFakeStore(), &fakeTrigger{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if s.testTickInterval != 0 {
		t.Fatalf("New() honored stray tick env without explicit option: %v", s.testTickInterval)
	}
	spec, err := fiveFieldParser.Parse("* * * * *")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	next := locatedSchedule{base: spec, loc: time.UTC, testTick: s.testTickInterval}.Next(now)
	wantNext := time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC)
	if !next.Equal(wantNext) {
		t.Fatalf("Next() with stray env = %v, want %v", next, wantNext)
	}
	opted, err := New(newFakeStore(), &fakeTrigger{}, WithTestTickInterval(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if opted.testTickInterval != 2*time.Second {
		t.Fatalf("WithTestTickInterval() = %v, want 2s", opted.testTickInterval)
	}
}
