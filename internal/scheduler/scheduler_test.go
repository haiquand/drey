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
	mu            sync.Mutex
	plans         map[string]store.Plan
	procedures    map[string]store.Procedure
	planRuns      map[string][]store.Run
	procedureRuns map[string][]store.ProcedureRun
	updates       []scheduleUpdate
	listErr       error
	updateErr     error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		plans:         make(map[string]store.Plan),
		procedures:    make(map[string]store.Procedure),
		planRuns:      make(map[string][]store.Run),
		procedureRuns: make(map[string][]store.ProcedureRun),
	}
}

func (f *fakeStore) ListEnabledPlanSchedules(context.Context) ([]store.Plan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]store.Plan, 0, len(f.plans))
	for _, plan := range f.plans {
		if plan.Schedule.Active() {
			out = append(out, plan)
		}
	}
	return out, nil
}

func (f *fakeStore) ListEnabledProcedureSchedules(context.Context) ([]store.Procedure, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]store.Procedure, 0, len(f.procedures))
	for _, procedure := range f.procedures {
		if procedure.Schedule.Active() {
			out = append(out, procedure)
		}
	}
	return out, nil
}

func (f *fakeStore) ListRunsByPlan(_ context.Context, planID string) ([]store.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Run(nil), f.planRuns[planID]...), nil
}

func (f *fakeStore) ListProcedureRunsByProcedure(_ context.Context, procedureID string, limit ...int) ([]store.ProcedureRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	runs := append([]store.ProcedureRun(nil), f.procedureRuns[procedureID]...)
	if len(limit) > 0 && limit[0] > 0 && len(runs) > limit[0] {
		runs = runs[:limit[0]]
	}
	return runs, nil
}

func (f *fakeStore) UpdatePlanScheduleRunTimes(_ context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Plan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	plan, ok := f.plans[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if lastRunAt != nil {
		value := *lastRunAt
		plan.Schedule.LastRunAt = &value
	}
	if nextRunAt != nil {
		value := *nextRunAt
		plan.Schedule.NextRunAt = &value
	}
	f.plans[id] = plan
	f.updates = append(f.updates, scheduleUpdate{kind: targetPlan, id: id, lastRunAt: lastRunAt, nextRunAt: nextRunAt})
	result := plan
	return &result, nil
}

func (f *fakeStore) UpdateProcedureScheduleRunTimes(_ context.Context, id string, lastRunAt, nextRunAt *time.Time) (*store.Procedure, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	procedure, ok := f.procedures[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if lastRunAt != nil {
		value := *lastRunAt
		procedure.Schedule.LastRunAt = &value
	}
	if nextRunAt != nil {
		value := *nextRunAt
		procedure.Schedule.NextRunAt = &value
	}
	f.procedures[id] = procedure
	f.updates = append(f.updates, scheduleUpdate{kind: targetProcedure, id: id, lastRunAt: lastRunAt, nextRunAt: nextRunAt})
	result := procedure
	return &result, nil
}

func (f *fakeStore) setPlans(plans ...store.Plan) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.plans = make(map[string]store.Plan, len(plans))
	for _, plan := range plans {
		f.plans[plan.ID] = plan
	}
}

func (f *fakeStore) setProcedures(procedures ...store.Procedure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.procedures = make(map[string]store.Procedure, len(procedures))
	for _, procedure := range procedures {
		f.procedures[procedure.ID] = procedure
	}
}

func (f *fakeStore) setActivePlanRun(planID string, status store.RunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planRuns[planID] = []store.Run{{ID: "run-" + planID, Status: status, StartedAt: time.Now()}}
}

func (f *fakeStore) setActiveProcedureRun(procedureID string, status store.ProcedureRunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.procedureRuns[procedureID] = []store.ProcedureRun{{
		ID: "prun-" + procedureID, Status: status, StartedAt: time.Now(),
	}}
}

func (f *fakeStore) setProcedureRuns(id string, runs ...store.ProcedureRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.procedureRuns[id] = runs
}

func (f *fakeStore) plan(id string) (store.Plan, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plan, ok := f.plans[id]
	return plan, ok
}

func (f *fakeStore) procedure(id string) (store.Procedure, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	procedure, ok := f.procedures[id]
	return procedure, ok
}

func (f *fakeStore) updateHistory() []scheduleUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scheduleUpdate(nil), f.updates...)
}

type fakeTrigger struct {
	mu         sync.Mutex
	plans      []store.Plan
	procedures []store.Procedure
	err        error
	hook       func()
}

func (t *fakeTrigger) TriggerPlan(_ context.Context, plan store.Plan) error {
	t.mu.Lock()
	t.plans = append(t.plans, plan)
	hook := t.hook
	err := t.err
	t.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (t *fakeTrigger) TriggerProcedure(_ context.Context, procedure store.Procedure) error {
	t.mu.Lock()
	t.procedures = append(t.procedures, procedure)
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
	return len(t.plans) + len(t.procedures)
}

func (t *fakeTrigger) calledPlans() []store.Plan {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]store.Plan(nil), t.plans...)
}

func (t *fakeTrigger) calledProcedures() []store.Procedure {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]store.Procedure(nil), t.procedures...)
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

func testPlan(id, expr, tz string, policy store.ScheduleOverlapPolicy) store.Plan {
	return store.Plan{ID: id, Name: "plan-" + id, Schedule: testSchedule(expr, tz, policy)}
}

func testProcedure(id, expr, tz string, policy store.ScheduleOverlapPolicy) store.Procedure {
	return store.Procedure{ID: id, Name: "procedure-" + id, Schedule: testSchedule(expr, tz, policy)}
}

func planKey(id string) string      { return targetPlan.String() + ":" + id }
func procedureKey(id string) string { return targetProcedure.String() + ":" + id }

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

func TestStartLoadsPlansAndProceduresAndPersistsNextRun(t *testing.T) {
	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	fake := newFakeStore()
	fake.setPlans(
		testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip),
		testPlan("b", "30 9 * * *", "Europe/Berlin", store.ScheduleOverlapQueue),
		func() store.Plan {
			disabled := testPlan("disabled", "0 9 * * *", "UTC", store.ScheduleOverlapSkip)
			disabled.Schedule.Enabled = false
			return disabled
		}(),
	)
	fake.setProcedures(testProcedure("p", "15 8 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.mu.Lock()
	registered := len(scheduler.entries)
	_, planA := scheduler.entries[planKey("a")]
	_, proc := scheduler.entries[procedureKey("p")]
	scheduler.mu.Unlock()
	if registered != 3 || !planA || !proc {
		t.Fatalf("registered = %d (plan a=%v procedure p=%v), want 3", registered, planA, proc)
	}

	wantNext := map[string]time.Time{
		planKey("a"):      time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC),
		planKey("b"):      time.Date(2026, time.January, 15, 8, 30, 0, 0, time.UTC),
		procedureKey("p"): time.Date(2026, time.January, 15, 8, 15, 0, 0, time.UTC),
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
	fake.setPlans(testPlan("good", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setProcedures(testProcedure("bad", "not a cron", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{}, WithLogger(logger))

	scheduler.mu.Lock()
	_, good := scheduler.entries[planKey("good")]
	_, bad := scheduler.entries[procedureKey("bad")]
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

func TestReloadReconcilesPlansAndProcedures(t *testing.T) {
	fake := newFakeStore()
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setProcedures(testProcedure("p", "0 8 * * *", "UTC", store.ScheduleOverlapSkip))
	scheduler := startScheduler(t, fake, &fakeTrigger{})
	original := testEntry(t, scheduler, planKey("a"))
	originalCronID := original.cronID

	fake.setPlans(
		testPlan("a", "0 10 * * *", "UTC", store.ScheduleOverlapSkip),
		testPlan("b", "0 11 * * *", "Europe/Berlin", store.ScheduleOverlapSkip),
	)
	fake.setProcedures(
		testProcedure("p", "0 8 * * *", "UTC", store.ScheduleOverlapSkip),
		testProcedure("q", "0 12 * * *", "UTC", store.ScheduleOverlapQueue),
	)
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	updated := testEntry(t, scheduler, planKey("a"))
	if updated.cronID == originalCronID {
		t.Fatal("changed schedule was not re-registered on reload")
	}
	if updated.target.schedule.CronExpr != "0 10 * * *" {
		t.Fatalf("schedule a cron = %q", updated.target.schedule.CronExpr)
	}
	testEntry(t, scheduler, planKey("b"))
	testEntry(t, scheduler, procedureKey("p"))
	testEntry(t, scheduler, procedureKey("q"))

	fake.setPlans(testPlan("c", "0 12 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setProcedures()
	if err := scheduler.Reload(context.Background()); err != nil {
		t.Fatalf("Reload(second) error = %v", err)
	}
	scheduler.mu.Lock()
	_, hasA := scheduler.entries[planKey("a")]
	_, hasB := scheduler.entries[planKey("b")]
	_, hasC := scheduler.entries[planKey("c")]
	_, hasP := scheduler.entries[procedureKey("p")]
	scheduler.mu.Unlock()
	if hasA || hasB || !hasC || hasP {
		t.Fatalf("after reload a=%v b=%v c=%v p=%v, want only c", hasA, hasB, hasC, hasP)
	}
}

// --- overlap policies -------------------------------------------------------

func TestSkipPolicySkipsWhileRunActive(t *testing.T) {
	t.Run("plan", func(t *testing.T) {
		logger, logs := testLogger()
		fake := newFakeStore()
		fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
		trigger := &fakeTrigger{}
		scheduler := startScheduler(t, fake, trigger, WithLogger(logger))
		fake.setActivePlanRun("a", store.RunStatusRunning)

		scheduler.fire(testEntry(t, scheduler, planKey("a")))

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
	for _, status := range []store.ProcedureRunStatus{
		store.ProcedureRunRunning,
		store.ProcedureRunWaitingApproval,
	} {
		t.Run("procedure/"+string(status), func(t *testing.T) {
			logger, logs := testLogger()
			fake := newFakeStore()
			fake.setProcedures(testProcedure("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
			trigger := &fakeTrigger{}
			scheduler := startScheduler(t, fake, trigger, WithLogger(logger))
			fake.setActiveProcedureRun("p", status)

			scheduler.fire(testEntry(t, scheduler, procedureKey("p")))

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
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger, WithClock(func() time.Time { return fixed }))

	scheduler.fire(testEntry(t, scheduler, planKey("a")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
	if got := trigger.calledPlans()[0]; got.ID != "a" {
		t.Fatalf("triggered plan = %+v", got)
	}
	stored, _ := fake.plan("a")
	if stored.Schedule.LastRunAt == nil || !stored.Schedule.LastRunAt.Equal(fixed) {
		t.Fatalf("last_run_at = %v, want %v", stored.Schedule.LastRunAt, fixed)
	}
	if stored.Schedule.NextRunAt == nil || !stored.Schedule.NextRunAt.Equal(fixed.Add(90*time.Minute)) {
		t.Fatalf("next_run_at = %v, want %v", stored.Schedule.NextRunAt, fixed.Add(90*time.Minute))
	}
}

func TestProcedureScheduleTriggersProcedureRun(t *testing.T) {
	fake := newFakeStore()
	fake.setProcedures(testProcedure("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)

	scheduler.fire(testEntry(t, scheduler, procedureKey("p")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
	if got := trigger.calledProcedures(); len(got) != 1 || got[0].ID != "p" {
		t.Fatalf("triggered procedures = %+v", got)
	}
}

func TestSkipPolicyTreatsTerminalNewestRunAsIdle(t *testing.T) {
	fake := newFakeStore()
	fake.setProcedures(testProcedure("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)
	fake.setProcedureRuns("p",
		store.ProcedureRun{ID: "newest", Status: store.ProcedureRunCompleted},
		store.ProcedureRun{ID: "older", Status: store.ProcedureRunRunning},
	)

	scheduler.fire(testEntry(t, scheduler, procedureKey("p")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 (only the newest run decides)", trigger.count())
	}
}

func TestQueuePolicyKeepsSinglePendingSlot(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger,
		WithLogger(logger), WithQueuePollInterval(time.Millisecond))
	e := testEntry(t, scheduler, planKey("a"))

	fake.setActivePlanRun("a", store.RunStatusRunning)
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

	fake.setActivePlanRun("a", store.RunStatusCompleted)
	waitFor(t, 2*time.Second, "queued activation", func() bool { return trigger.count() == 1 })
	waitFor(t, 2*time.Second, "pending slot release", func() bool {
		e.fireMu.Lock()
		defer e.fireMu.Unlock()
		return !e.pendingQueued
	})

	fake.setActivePlanRun("a", store.RunStatusRunning)
	scheduler.fire(e)
	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1 before the second run finishes", trigger.count())
	}
	fake.setActivePlanRun("a", store.RunStatusCompleted)
	waitFor(t, 2*time.Second, "second queued activation", func() bool { return trigger.count() == 2 })

	if len(fake.updateHistory()) < 2 {
		t.Fatalf("update history = %d, want at least 2", len(fake.updateHistory()))
	}
}

func TestQueuePolicyFiresImmediatelyWhenIdle(t *testing.T) {
	fake := newFakeStore()
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler := startScheduler(t, fake, trigger)

	scheduler.fire(testEntry(t, scheduler, planKey("a")))

	if trigger.count() != 1 {
		t.Fatalf("trigger calls = %d, want 1", trigger.count())
	}
}

func TestTriggerErrorIsLoggedAndDoesNotPersistLastRun(t *testing.T) {
	logger, logs := testLogger()
	fake := newFakeStore()
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	trigger := &fakeTrigger{err: errors.New("engine unavailable")}
	scheduler := startScheduler(t, fake, trigger, WithLogger(logger))

	scheduler.fire(testEntry(t, scheduler, planKey("a")))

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
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapQueue))
	trigger := &fakeTrigger{}
	scheduler, err := New(fake, trigger, WithQueuePollInterval(time.Millisecond))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := scheduler.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	fake.setActivePlanRun("a", store.RunStatusRunning)
	e := testEntry(t, scheduler, planKey("a"))
	scheduler.fire(e)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := scheduler.Stop(ctx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if trigger.count() != 0 {
		t.Fatalf("trigger calls after Stop = %d, want 0", trigger.count())
	}

	fake.setActivePlanRun("a", store.RunStatusCompleted)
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
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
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
	fake.setPlans(testPlan("a", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
	fake.setProcedures(testProcedure("p", "0 9 * * *", "UTC", store.ScheduleOverlapSkip))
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
					e := scheduler.entries[planKey("a")]
					scheduler.mu.Unlock()
					if e != nil {
						scheduler.fire(e)
					}
				case 2:
					scheduler.mu.Lock()
					e := scheduler.entries[procedureKey("p")]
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

	procedure, err := st.CreateProcedure(ctx, store.CreateProcedureParams{
		Name: "real-store", Mode: store.ProcedureModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
		Schedule: &store.Schedule{Enabled: true, CronExpr: "0 4 * * *", Timezone: "Europe/Berlin"},
	})
	if err != nil {
		t.Fatalf("CreateProcedure() error = %v", err)
	}

	fixed := time.Date(2026, time.January, 15, 7, 30, 0, 0, time.UTC)
	scheduler := startScheduler(t, st, &fakeTrigger{}, WithClock(func() time.Time { return fixed }))
	if scheduler == nil {
		t.Fatal("scheduler is nil")
	}

	stored, err := st.GetProcedure(ctx, procedure.ID)
	if err != nil {
		t.Fatalf("GetProcedure() error = %v", err)
	}
	if stored.Schedule.NextRunAt == nil {
		t.Fatal("next_run_at was not persisted through the real store")
	}
	if want := time.Date(2026, time.January, 16, 3, 0, 0, 0, time.UTC); !stored.Schedule.NextRunAt.Equal(want) {
		t.Fatalf("next_run_at = %v, want %v", stored.Schedule.NextRunAt, want)
	}
}
