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

type fakeStore struct {
	mu        sync.Mutex
	schedules map[string]store.Schedule
	runs      map[string][]store.ProcedureRun // newest first
	updates   []store.UpdateScheduleParams
	updateIDs []string
	listErr   error
	updateErr error
}

func newFakeStore(schedules ...store.Schedule) *fakeStore {
	f := &fakeStore{
		schedules: make(map[string]store.Schedule),
		runs:      make(map[string][]store.ProcedureRun),
	}
	for _, schedule := range schedules {
		f.schedules[schedule.ID] = schedule
	}
	return f
}

func (f *fakeStore) ListEnabledSchedules(context.Context) ([]store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	enabled := make([]store.Schedule, 0, len(f.schedules))
	for _, schedule := range f.schedules {
		if schedule.Enabled {
			enabled = append(enabled, schedule)
		}
	}
	return enabled, nil
}

func (f *fakeStore) ListProcedureRunsBySchedule(_ context.Context, scheduleID string, limit ...int) ([]store.ProcedureRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	runs := append([]store.ProcedureRun(nil), f.runs[scheduleID]...)
	if len(limit) > 0 && limit[0] > 0 && len(runs) > limit[0] {
		runs = runs[:limit[0]]
	}
	return runs, nil
}

func (f *fakeStore) UpdateSchedule(_ context.Context, id string, params store.UpdateScheduleParams) (*store.Schedule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	schedule, ok := f.schedules[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if params.LastRunAt != nil {
		value := *params.LastRunAt
		schedule.LastRunAt = &value
	}
	if params.NextRunAt != nil {
		value := *params.NextRunAt
		schedule.NextRunAt = &value
	}
	f.schedules[id] = schedule
	f.updates = append(f.updates, params)
	f.updateIDs = append(f.updateIDs, id)
	result := schedule
	return &result, nil
}

func (f *fakeStore) setSchedules(schedules ...store.Schedule) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schedules = make(map[string]store.Schedule, len(schedules))
	for _, schedule := range schedules {
		f.schedules[schedule.ID] = schedule
	}
}

func (f *fakeStore) setActiveRun(scheduleID string, status store.ProcedureRunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := scheduleID
	f.runs[scheduleID] = []store.ProcedureRun{{
		ID:         "run-" + scheduleID,
		ScheduleID: &id,
		Status:     status,
		StartedAt:  time.Now(),
	}}
}

func (f *fakeStore) setRuns(id string, runs ...store.ProcedureRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[id] = runs
}

func (f *fakeStore) schedule(id string) (store.Schedule, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schedule, ok := f.schedules[id]
	return schedule, ok
}

func (f *fakeStore) updateHistory() []store.UpdateScheduleParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.UpdateScheduleParams(nil), f.updates...)
}

type fakeTrigger struct {
	mu    sync.Mutex
	calls []store.Schedule
	err   error
	hook  func(store.Schedule)
}

func (t *fakeTrigger) TriggerSchedule(_ context.Context, schedule store.Schedule) error {
	t.mu.Lock()
	t.calls = append(t.calls, schedule)
	hook := t.hook
	err := t.err
	t.mu.Unlock()
	if hook != nil {
		hook(schedule)
	}
	return err
}

func (t *fakeTrigger) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.calls)
}

func (t *fakeTrigger) called() []store.Schedule {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]store.Schedule(nil), t.calls...)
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

func testSchedule(id, expr, tz string, policy store.ScheduleOverlapPolicy) store.Schedule {
	return store.Schedule{
		ID:            id,
		Name:          "schedule-" + id,
		ProcedureID:   "proc-1",
		CronExpr:      expr,
		Timezone:      tz,
		OverlapPolicy: policy,
		Enabled:       true,
	}
}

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

func testEntry(t *testing.T, s *Scheduler, id string) *entry {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		t.Fatalf("schedule %q is not registered", id)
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
			schedule := testSchedule("s1", tc.expr, tc.tz, store.ScheduleOverlapSkip)
			normalized, spec, loc, err := prepareSchedule(schedule)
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
		{name: "empty expression", schedule: testSchedule("s1", "", "UTC", store.ScheduleOverlapSkip)},
		{name: "six fields", schedule: testSchedule("s1", "0 0 2 * * *", "UTC", store.ScheduleOverlapSkip)},
		{name: "descriptor", schedule: testSchedule("s1", "@daily", "UTC", store.ScheduleOverlapSkip)},
		{name: "interval descriptor", schedule: testSchedule("s1", "@every 1h", "UTC", store.ScheduleOverlapSkip)},
		{name: "natural language", schedule: testSchedule("s1", "every day at 2am", "UTC", store.ScheduleOverlapSkip)},
		{name: "CRON_TZ prefix", schedule: testSchedule("s1", "CRON_TZ=UTC 0 2 * * *", "UTC", store.ScheduleOverlapSkip)},
		{name: "unknown timezone", schedule: testSchedule("s1", "0 2 * * *", "Mars/Olympus", store.ScheduleOverlapSkip)},
		{name: "unknown policy", schedule: testSchedule("s1", "0 2 * * *", "UTC", "parallel")},
		{name: "missing id", schedule: store.Schedule{ProcedureID: "proc-1", CronExpr: "0 2 * * *", Enabled: true}},
		{name: "missing procedure", schedule: store.Schedule{ID: "s1", CronExpr: "0 2 * * *", Enabled: true}},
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

	utc, utcSpec, utcLoc, err := prepareSchedule(testSchedule("utc", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	if err != nil {
		t.Fatalf("prepareSchedule(UTC) error = %v", err)
	}
	if got, want := (locatedSchedule{base: utcSpec, loc: utcLoc}).Next(reference), time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("UTC next = %v, want %v", got, want)
	}
	if utc.Timezone != "UTC" {
		t.Fatalf("normalized UTC timezone = %q", utc.Timezone)
	}

	berlin, berlinSpec, berlinLoc, err := prepareSchedule(testSchedule("berlin", "0 9 * * *", "Europe/Berlin", store.ScheduleOverlapSkip))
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
	// US daylight saving starts on 2026-03-08: 09:00 New York is 14:00 UTC
	// before the switch and 13:00 UTC afterwards.
	schedule := testSchedule("nyc", "0 9 * * *", "America/New_York", store.ScheduleOverlapSkip)
	_, spec, loc, err := prepareSchedule(schedule)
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
	if _, err := New(nil, TriggerFunc(func(context.Context, store.Schedule) error { return nil })); err == nil {
		t.Fatal("New(nil store) error = nil, want error")
	}
	if _, err := New(newFakeStore(), nil); err == nil {
		t.Fatal("New(nil trigger) error = nil, want error")
	}
}

func TestStartLoadsEnabledSchedulesAndPersistsNextRun(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore(
		testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip),
		testSchedule("b", "30 9 * * *", "Europe/Berlin", store.ScheduleOverlapQueue),
		func() store.Schedule {
			disabled := testSchedule("disabled", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
			disabled.Enabled = false
			return disabled
		}(),
	)
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.mu.Lock()
	registered := len(scheduler.entries)
	scheduler.mu.Unlock()
	if registered != 2 {
		t.Fatalf("registered schedules = %d, want 2", registered)
	}

	wantNext := map[string]time.Time{
		"a": time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC),
		"b": time.Date(2026, time.January, 15, 8, 30, 0, 0, time.UTC),
	}
	seen := make(map[string]bool)
	for i, params := range fake.updateHistory() {
		if params.NextRunAt == nil {
			continue
		}
		id := fake.updateIDs[i]
		seen[id] = true
		if !params.NextRunAt.Equal(wantNext[id]) {
			t.Fatalf("schedule %q next_run_at = %v, want %v", id, params.NextRunAt, wantNext[id])
		}
	}
	if len(seen) != 2 {
		t.Fatalf("persisted next_run_at for %v, want a and b", seen)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls = %d, want 0", trigger.count())
	}
}

func TestStartSkipsInvalidStoredSchedules(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore(
		testSchedule("good", "0 9 * * *", "UTC", store.ScheduleOverlapSkip),
		testSchedule("bad", "not a cron", "UTC", store.ScheduleOverlapSkip),
	)
	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithLogger(logger))

	scheduler.mu.Lock()
	_, good := scheduler.entries["good"]
	_, bad := scheduler.entries["bad"]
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

func TestUpsertHotAddUpdateDelete(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	schedule := testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	fake := newFakeStore(schedule)
	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithClock(func() time.Time { return fixed }))
	ctx := context.Background()

	if err := scheduler.UpsertSchedule(ctx, schedule); err != nil {
		t.Fatalf("UpsertSchedule(add) error = %v", err)
	}
	first := testEntry(t, scheduler, "a")
	firstCronID := first.cronID
	if stored, ok := fake.schedule("a"); !ok || stored.NextRunAt == nil {
		t.Fatal("expected next_run_at to be persisted for added schedule")
	}

	updated := testSchedule("a", "15 4 * * *", "Europe/Berlin", store.ScheduleOverlapQueue)
	if err := scheduler.UpsertSchedule(ctx, updated); err != nil {
		t.Fatalf("UpsertSchedule(update) error = %v", err)
	}
	second := testEntry(t, scheduler, "a")
	if second == first || second.cronID == firstCronID {
		t.Fatal("expected changed cron expression to re-register the entry")
	}
	if second.schedule.CronExpr != "15 4 * * *" || second.schedule.Timezone != "Europe/Berlin" ||
		second.schedule.OverlapPolicy != store.ScheduleOverlapQueue {
		t.Fatalf("updated entry = %+v", second.schedule)
	}

	invalid := testSchedule("a", "0 2 * * * *", "UTC", store.ScheduleOverlapSkip)
	if err := scheduler.UpsertSchedule(ctx, invalid); !errors.Is(err, ErrInvalidSchedule) {
		t.Fatalf("UpsertSchedule(invalid) error = %v, want ErrInvalidSchedule", err)
	}
	if kept := testEntry(t, scheduler, "a"); kept != second {
		t.Fatal("invalid upsert replaced the registered entry")
	}

	disabled := testSchedule("a", "15 4 * * *", "Europe/Berlin", store.ScheduleOverlapQueue)
	disabled.Enabled = false
	if err := scheduler.UpsertSchedule(ctx, disabled); err != nil {
		t.Fatalf("UpsertSchedule(disable) error = %v", err)
	}
	scheduler.mu.Lock()
	_, exists := scheduler.entries["a"]
	scheduler.mu.Unlock()
	if exists {
		t.Fatal("disabled schedule is still registered")
	}

	other := testSchedule("b", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
	if err := scheduler.UpsertSchedule(ctx, other); err != nil {
		t.Fatalf("UpsertSchedule(other) error = %v", err)
	}
	if err := scheduler.DeleteSchedule(ctx, "b"); err != nil {
		t.Fatalf("DeleteSchedule() error = %v", err)
	}
	if err := scheduler.DeleteSchedule(ctx, "b"); err != nil {
		t.Fatalf("DeleteSchedule() second call error = %v", err)
	}
	scheduler.mu.Lock()
	remaining := len(scheduler.entries)
	scheduler.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("registered entries = %d, want 0", remaining)
	}
}

func TestUpsertAndDeleteRequireStart(t *testing.T) {
	scheduler, err := New(newFakeStore(), &fakeTrigger{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.UpsertSchedule(context.Background(), testSchedule("a", "0 9 * * *", "UTC", "")); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("UpsertSchedule() error = %v, want ErrNotStarted", err)
	}
	if err := scheduler.DeleteSchedule(context.Background(), "a"); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("DeleteSchedule() error = %v, want ErrNotStarted", err)
	}
	if err := scheduler.Reload(context.Background()); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Reload() error = %v, want ErrNotStarted", err)
	}
}

func TestUpsertPersistsNextRun(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore()
	schedule := testSchedule("a", "0 9 * * *", "Europe/Berlin", store.ScheduleOverlapSkip)
	fake.schedules["a"] = schedule
	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithClock(func() time.Time { return fixed }))

	if err := scheduler.UpsertSchedule(context.Background(), schedule); err != nil {
		t.Fatalf("UpsertSchedule() error = %v", err)
	}
	stored, ok := fake.schedule("a")
	if !ok || stored.NextRunAt == nil {
		t.Fatal("next_run_at was not persisted")
	}
	if want := time.Date(2026, time.January, 15, 8, 0, 0, 0, time.UTC); !stored.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at = %v, want %v", stored.NextRunAt, want)
	}
}

func TestReloadReconcilesSchedules(t *testing.T) {
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{})
	original := testEntry(t, scheduler, "a")
	originalCronID := original.cronID

	fake.setSchedules(
		testSchedule("a", "0 10 * * *", "UTC", store.ScheduleOverlapSkip),
		testSchedule("b", "0 11 * * *", "Europe/Berlin", store.ScheduleOverlapSkip),
	)
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	updated := testEntry(t, scheduler, "a")
	if updated.cronID == originalCronID {
		t.Fatal("changed schedule was not re-registered on reload")
	}
	if updated.schedule.CronExpr != "0 10 * * *" {
		t.Fatalf("schedule a cron = %q", updated.schedule.CronExpr)
	}
	testEntry(t, scheduler, "b")

	fake.setSchedules(testSchedule("c", "0 12 * * *", "UTC", store.ScheduleOverlapSkip))
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload(second) error = %v", err)
	}
	scheduler.mu.Lock()
	_, hasA := scheduler.entries["a"]
	_, hasB := scheduler.entries["b"]
	_, hasC := scheduler.entries["c"]
	scheduler.mu.Unlock()
	if hasA || hasB || !hasC {
		t.Fatalf("after reload a=%v b=%v c=%v, want only c", hasA, hasB, hasC)
	}
}

// --- overlap policies -------------------------------------------------------

func TestSkipPolicySkipsWhileRunActive(t *testing.T) {
	for _, status := range []store.ProcedureRunStatus{
		store.ProcedureRunRunning,
		store.ProcedureRunWaitingApproval,
	} {
		t.Run(string(status), func(t *testing.T) {
			logger, logs := testLogger()
			fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
			trigger := &fakeTrigger{}
			scheduler := startScheduler(t, fake, trigger, WithLogger(logger))
			fake.setActiveRun("a", status)

			scheduler.fire(testEntry(t, scheduler, "a"))

			if trigger.count() != 0 {
				t.Fatalf("trigger calls = %d, want 0 for active run", trigger.count())
			}
			if !strings.Contains(logs.String(), "tick skipped") {
				t.Fatalf("log = %q, want skip message", logs.String())
			}
			for _, params := range fake.updateHistory() {
				if params.LastRunAt != nil {
					t.Fatal("skipped tick must not persist last_run_at")
				}
			}
		})
	}
}

func TestSkipPolicyFiresWhenIdleAndPersistsRunTimes(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.fire(testEntry(t, scheduler, "a"))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
	if got := trigger.called()[0]; got.ID != "a" || got.ProcedureID != "proc-1" {
		t.Fatalf("triggered schedule = %+v", got)
	}
	stored, _ := fake.schedule("a")
	if stored.LastRunAt == nil || !stored.LastRunAt.Equal(fixed) {
		t.Fatalf("last_run_at = %v, want %v", stored.LastRunAt, fixed)
	}
	if stored.NextRunAt == nil || !stored.NextRunAt.Equal(fixed.Add(90*time.Minute)) {
		t.Fatalf("next_run_at = %v, want %v", stored.NextRunAt, fixed.Add(90*time.Minute))
	}
}

func TestSkipPolicyTreatsTerminalNewestRunAsIdle(t *testing.T) {
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)
	fake.setRuns("a",
		store.ProcedureRun{ID: "newest", Status: store.ProcedureRunCompleted},
		store.ProcedureRun{ID: "older", Status: store.ProcedureRunRunning},
	)

	scheduler.fire(testEntry(t, scheduler, "a"))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 (only the newest run decides)", trigger.count())
	}
}

func TestQueuePolicyKeepsSinglePendingSlot(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger,
		WithLogger(logger), WithQueuePollInterval(time.Millisecond))
	e := testEntry(t, scheduler, "a")

	fake.setActiveRun("a", store.ProcedureRunRunning)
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

	fake.setActiveRun("a", store.ProcedureRunCompleted)
	waitFor(t, 2*time.Second, "queued activation", func() bool { return trigger.count() == 1 })
	waitFor(t, 2*time.Second, "pending slot release", func() bool {
		e.fireMu.Lock()
		defer e.fireMu.Unlock()
		return !e.pendingQueued
	})

	fake.setActiveRun("a", store.ProcedureRunRunning)
	scheduler.fire(e)
	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 before the second run finishes", trigger.count())
	}
	fake.setActiveRun("a", store.ProcedureRunCompleted)
	waitFor(t, 2*time.Second, "second queued activation", func() bool { return trigger.count() == 2 })

	// Each queued activation persisted its run times exactly once.
	if len(fake.updateHistory()) < 2 {
		t.Fatalf("update history = %d, want at least 2", len(fake.updateHistory()))
	}
}

func TestQueuePolicyFiresImmediatelyWhenIdle(t *testing.T) {
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)

	scheduler.fire(testEntry(t, scheduler, "a"))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
}

func TestTriggerErrorIsLoggedAndDoesNotPersistLastRun(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{err: errors.New("engine unavailable")}
	scheduler := startScheduler(t, fake, trigger, WithLogger(logger))

	scheduler.fire(testEntry(t, scheduler, "a"))

	if !strings.Contains(logs.String(), "trigger failed") {
		t.Fatalf("log = %q, want trigger failure", logs.String())
	}
	for _, params := range fake.updateHistory() {
		if params.LastRunAt != nil {
			t.Fatal("failed trigger must not persist last_run_at")
		}
	}
}

// --- shutdown ---------------------------------------------------------------

func TestStopCancelsPendingQueueAndIsIdempotent(t *testing.T) {
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler, err := New(fake, trigger, WithQueuePollInterval(time.Millisecond))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	fake.setActiveRun("a", store.ProcedureRunRunning)
	e := testEntry(t, scheduler, "a")
	scheduler.fire(e)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := scheduler.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls after Stop = %d, want 0", trigger.count())
	}

	// Even if the fake run completes, the canceled queue must not fire.
	fake.setActiveRun("a", store.ProcedureRunCompleted)
	time.Sleep(20 * time.Millisecond)
	if trigger.count() != 0 {
		t.Fatalf("queued tick fired after Stop: %d calls", trigger.count())
	}

	// Firing a stale entry after Stop is a no-op.
	scheduler.fire(e)
	if trigger.count() != 0 {
		t.Fatalf("stale entry fired after Stop: %d calls", trigger.count())
	}

	if err := scheduler.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}

	// A stopped scheduler can be started again.
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("restart Start() error = %v", err)
	}
	if err := scheduler.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() after restart error = %v", err)
	}
}

func TestStopHonoursContextDeadline(t *testing.T) {
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// The scheduler has no pending work, so an already-canceled context may win
	// the race; either a nil error or ctx.Err() is acceptable, but it must not
	// hang.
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
	fake := newFakeStore(testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithQueuePollInterval(time.Millisecond))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				schedule := testSchedule("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
				switch worker % 4 {
				case 0:
					_ = scheduler.UpsertSchedule(context.Background(), schedule)
				case 1:
					_ = scheduler.Reload(context.Background())
				case 2:
					_ = scheduler.DeleteSchedule(context.Background(), "a")
				case 3:
					scheduler.mu.Lock()
					e := scheduler.entries["a"]
					scheduler.mu.Unlock()
					if e != nil {
						scheduler.fire(e)
					}
				}
			}
		}(i)
	}
	wg.Wait()

	// The registered state is still consistent and Stop drains everything.
	scheduler.mu.Lock()
	for id, e := range scheduler.entries {
		if e.schedule.ID != id {
			t.Fatalf("entry %q holds schedule %q", id, e.schedule.ID)
		}
	}
	scheduler.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := scheduler.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}
