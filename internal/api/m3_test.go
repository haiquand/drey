package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

type fakeProcedureRuntime struct {
	mu       sync.Mutex
	starts   []string
	cancels  []string
	approves []string
	rejects  []string
}

func (f *fakeProcedureRuntime) StartProcedureRun(_ context.Context, run *store.ProcedureRun, _ *store.Procedure) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, run.ID)
	return nil
}

func (f *fakeProcedureRuntime) CancelProcedureRun(_ context.Context, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, runID)
	return nil
}

func (f *fakeProcedureRuntime) ApproveProcedureStep(_ context.Context, runID, stepID, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approves = append(f.approves, runID+"/"+stepID+"/"+actor)
	return nil
}

func (f *fakeProcedureRuntime) RejectProcedureStep(_ context.Context, runID, stepID, actor, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejects = append(f.rejects, runID+"/"+stepID+"/"+actor+"/"+reason)
	return nil
}

func (f *fakeProcedureRuntime) snapshot() (starts, cancels, approves, rejects []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.starts...), append([]string(nil), f.cancels...),
		append([]string(nil), f.approves...), append([]string(nil), f.rejects...)
}

type fakeScheduleNotifier struct {
	mu      sync.Mutex
	upserts []store.Schedule
	deletes []string
}

func (f *fakeScheduleNotifier) UpsertSchedule(_ context.Context, schedule store.Schedule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, schedule)
	return nil
}

func (f *fakeScheduleNotifier) DeleteSchedule(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	return nil
}

func (f *fakeScheduleNotifier) snapshot() ([]store.Schedule, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Schedule(nil), f.upserts...), append([]string(nil), f.deletes...)
}

type fakeHookTester struct {
	mu     sync.Mutex
	tested []string
	result hooks.Result
	err    error
}

func (f *fakeHookTester) TestHook(_ context.Context, hookID string) (hooks.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tested = append(f.tested, hookID)
	return f.result, f.err
}

func createM3Procedure(t *testing.T, st *store.Store, name string) *store.Procedure {
	t.Helper()
	proc, err := st.CreateProcedure(t.Context(), store.CreateProcedureParams{
		Name: name, Mode: store.ProcedureModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateProcedure(%q) error = %v", name, err)
	}
	return proc
}

func TestProcedureCRUDAndDAGValidation(t *testing.T) {
	env := newTestEnv(t)
	valid := map[string]any{
		"name": "nightly", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
			map[string]any{"id": "check", "action": "check", "depends": []any{"backup"}},
		}},
		"hooks": map[string]any{"on_success": []any{}},
	}
	rec := env.request(http.MethodPost, "/api/v1/procedures", valid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created procedureResponse
	decodeBody(t, rec, &created)
	if created.Name != "nightly" || created.Mode != "graph" || created.ID == "" {
		t.Fatalf("created procedure = %+v", created)
	}

	rec = env.request(http.MethodGet, "/api/v1/procedures", nil)
	var list procedureListResponse
	decodeBody(t, rec, &list)
	if rec.Code != http.StatusOK || len(list.Procedures) != 1 {
		t.Fatalf("list = %d %+v", rec.Code, list)
	}
	rec = env.request(http.MethodGet, "/api/v1/procedures/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}

	update := map[string]any{
		"name": "nightly-v2",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
		}},
	}
	rec = env.request(http.MethodPut, "/api/v1/procedures/"+created.ID, update)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated procedureResponse
	decodeBody(t, rec, &updated)
	if updated.Name != "nightly-v2" || len(updated.Definition["steps"].([]any)) != 1 {
		t.Fatalf("updated = %+v", updated)
	}

	invalid := map[string]any{
		"name": "broken", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "a", "action": "backup", "depends": []any{"b"}},
			map[string]any{"id": "b", "action": "check", "depends": []any{"a"}},
		}},
	}
	rec = env.request(http.MethodPost, "/api/v1/procedures", invalid)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid DAG status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(strings.ToLower(rec.Body.String()), "cycle") {
		t.Fatalf("invalid DAG error lost detail: %s", rec.Body.String())
	}

	if rec = env.request(http.MethodDelete, "/api/v1/procedures/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
}

func TestProcedureRunTriggerApproveRejectCancel(t *testing.T) {
	runtime := &fakeProcedureRuntime{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Procedures = runtime })
	proc := createM3Procedure(t, env.store, "run-procedure")

	rec := env.request(http.MethodPost, "/api/v1/procedures/"+proc.ID+"/run", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run status = %d: %s", rec.Code, rec.Body.String())
	}
	var trigger procedureRunTriggerResponse
	decodeBody(t, rec, &trigger)
	if trigger.ProcedureRunID == "" {
		t.Fatal("run response has no procedure_run_id")
	}
	starts, _, _, _ := runtime.snapshot()
	if len(starts) != 1 || starts[0] != trigger.ProcedureRunID {
		t.Fatalf("runtime starts = %v", starts)
	}
	if _, err := env.store.GetProcedureRun(t.Context(), trigger.ProcedureRunID); err != nil {
		t.Fatalf("procedure run row missing: %v", err)
	}

	step, err := env.store.CreateProcedureStepRun(t.Context(), store.CreateProcedureStepRunParams{
		ProcedureRunID: trigger.ProcedureRunID, StepID: "approve", Action: store.ProcedureStepApproval,
		Status: store.ProcedureStepWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun() error = %v", err)
	}
	rec = env.request(http.MethodGet, "/api/v1/procedure-runs/"+trigger.ProcedureRunID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get run status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail procedureRunResponse
	decodeBody(t, rec, &detail)
	if len(detail.Steps) != 1 || detail.Steps[0].StepID != "approve" {
		t.Fatalf("run detail = %+v", detail)
	}

	rec = env.request(http.MethodPost, "/api/v1/procedure-runs/"+trigger.ProcedureRunID+"/steps/approve/approve", map[string]any{"approved_by": "alice"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, approves, _ := runtime.snapshot()
	if len(approves) != 1 || !strings.Contains(approves[0], "alice") {
		t.Fatalf("runtime approves = %v", approves)
	}

	rec = env.request(http.MethodPost, "/api/v1/procedure-runs/"+trigger.ProcedureRunID+"/steps/approve/reject", map[string]any{"rejected_by": "bob", "reason": "freeze"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reject status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, _, rejects := runtime.snapshot()
	if len(rejects) != 1 || !strings.Contains(rejects[0], "freeze") {
		t.Fatalf("runtime rejects = %v", rejects)
	}

	// Keep the run active for cancel.
	_ = step
	rec = env.request(http.MethodPost, "/api/v1/procedure-runs/"+trigger.ProcedureRunID+"/cancel", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d: %s", rec.Code, rec.Body.String())
	}
	_, cancels, _, _ := runtime.snapshot()
	if len(cancels) != 1 || cancels[0] != trigger.ProcedureRunID {
		t.Fatalf("runtime cancels = %v", cancels)
	}
}

func TestScheduleCRUDAndValidation(t *testing.T) {
	notifier := &fakeScheduleNotifier{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Schedules = notifier })
	proc := createM3Procedure(t, env.store, "scheduled")

	create := map[string]any{
		"name": "nightly", "procedure_id": proc.ID, "cron_expr": "0 2 * * *",
		"timezone": "Europe/Berlin", "overlap_policy": "queue", "enabled": false,
	}
	rec := env.request(http.MethodPost, "/api/v1/schedules", create)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var created scheduleResponse
	decodeBody(t, rec, &created)
	if created.Timezone != "Europe/Berlin" || created.OverlapPolicy != "queue" || created.Enabled {
		t.Fatalf("created schedule = %+v", created)
	}
	upserts, _ := notifier.snapshot()
	if len(upserts) != 1 || upserts[0].ID != created.ID {
		t.Fatalf("notifier upserts = %+v", upserts)
	}

	rec = env.request(http.MethodGet, "/api/v1/schedules", nil)
	var list scheduleListResponse
	decodeBody(t, rec, &list)
	if len(list.Schedules) != 1 {
		t.Fatalf("schedule list = %+v", list)
	}
	rec = env.request(http.MethodPut, "/api/v1/schedules/"+created.ID, map[string]any{
		"cron_expr": "30 1 * * *", "timezone": "UTC", "enabled": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated scheduleResponse
	decodeBody(t, rec, &updated)
	if updated.CronExpr != "30 1 * * *" || updated.Timezone != "UTC" || !updated.Enabled {
		t.Fatalf("updated schedule = %+v", updated)
	}

	rec = env.request(http.MethodPost, "/api/v1/schedules", map[string]any{
		"name": "bad-cron", "procedure_id": proc.ID, "cron_expr": "bad", "timezone": "UTC",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cron status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPost, "/api/v1/schedules", map[string]any{
		"name": "bad-tz", "procedure_id": proc.ID, "cron_expr": "* * * * *", "timezone": "Mars/Olympus",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad timezone status = %d: %s", rec.Code, rec.Body.String())
	}

	if rec = env.request(http.MethodDelete, "/api/v1/schedules/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete schedule status = %d", rec.Code)
	}
	_, deletes := notifier.snapshot()
	if len(deletes) != 1 || deletes[0] != created.ID {
		t.Fatalf("notifier deletes = %v", deletes)
	}
}

func TestHookCRUDAndTestNeverEchoesSecret(t *testing.T) {
	tester := &fakeHookTester{result: hooks.Result{StatusCode: http.StatusNoContent, Duration: 15 * time.Millisecond}}
	env := newTestEnv(t, func(cfg *Config) { cfg.Hooks = tester })
	const secret = "super-secret-hook-token"

	create := map[string]any{
		"name": "notify", "type": "http",
		"config": map[string]any{"url": "https://hooks.example/drey", "method": "POST"},
		"secret": secret, "enabled": true,
	}
	rec := env.request(http.MethodPost, "/api/v1/hooks", create)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create hook status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("create hook leaked secret: %s", rec.Body.String())
	}
	var created hookResponse
	decodeBody(t, rec, &created)
	if !created.HasSecret || created.Config["url"] != "https://hooks.example/drey" {
		t.Fatalf("created hook = %+v", created)
	}

	rec = env.request(http.MethodGet, "/api/v1/hooks", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("hook list leaked secret or failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodGet, "/api/v1/hooks/"+created.ID, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("hook get leaked secret or failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = env.request(http.MethodPost, "/api/v1/hooks/"+created.ID+"/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("hook test status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("hook test leaked secret: %s", rec.Body.String())
	}
	tester.mu.Lock()
	tested := append([]string(nil), tester.tested...)
	tester.mu.Unlock()
	if len(tested) != 1 || tested[0] != created.ID {
		t.Fatalf("tester calls = %v", tested)
	}

	rec = env.request(http.MethodPut, "/api/v1/hooks/"+created.ID, map[string]any{"name": "notify-v2", "enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("update hook status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated hookResponse
	decodeBody(t, rec, &updated)
	if updated.Name != "notify-v2" || updated.Enabled || !updated.HasSecret {
		t.Fatalf("updated hook = %+v", updated)
	}

	rec = env.request(http.MethodPost, "/api/v1/hooks", map[string]any{
		"name": "invalid", "type": "http", "config": map[string]any{"url": "ftp://example.com"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid hook config status = %d: %s", rec.Code, rec.Body.String())
	}

	if rec = env.request(http.MethodDelete, "/api/v1/hooks/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete hook status = %d", rec.Code)
	}
}

func TestStateIncludesActiveProcedureRunsAndSchedules(t *testing.T) {
	env := newTestEnv(t)
	proc := createM3Procedure(t, env.store, "state-procedure")
	schedule, err := env.store.CreateSchedule(t.Context(), store.CreateScheduleParams{
		Name: "state-schedule", ProcedureID: proc.ID, CronExpr: "0 2 * * *", Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateSchedule() error = %v", err)
	}
	running := createProcedureRunViaStore(t, env.store, &proc.ID, nil, store.ProcedureRunRunning)
	waiting := createProcedureRunViaStore(t, env.store, &proc.ID, &schedule.ID, store.ProcedureRunWaitingApproval)
	createProcedureRunViaStore(t, env.store, &proc.ID, nil, store.ProcedureRunCompleted)

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	var state stateResponse
	decodeBody(t, rec, &state)
	if len(state.ActiveProcedureRuns) != 2 {
		t.Fatalf("active procedure runs = %+v", state.ActiveProcedureRuns)
	}
	ids := map[string]bool{running.ID: false, waiting.ID: false}
	for _, run := range state.ActiveProcedureRuns {
		if _, ok := ids[run.ID]; !ok {
			t.Fatalf("unexpected active run %+v", run)
		}
		ids[run.ID] = true
	}
	for id, seen := range ids {
		if !seen {
			t.Fatalf("active run %s missing", id)
		}
	}
	if len(state.Schedules) != 1 || state.Schedules[0].ID != schedule.ID {
		t.Fatalf("schedules = %+v", state.Schedules)
	}
	if state.Counts.Procedures != 1 || state.Counts.ProcedureRuns != 2 || state.Counts.Schedules != 1 {
		t.Fatalf("counts = %+v", state.Counts)
	}
}

func createProcedureRunViaStore(t *testing.T, st *store.Store, procedureID, scheduleID *string, status store.ProcedureRunStatus) *store.ProcedureRun {
	t.Helper()
	run, err := st.CreateProcedureRun(t.Context(), store.CreateProcedureRunParams{
		ProcedureID: procedureID, ScheduleID: scheduleID, Trigger: store.ProcedureTriggerManual, Status: status,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun() error = %v", err)
	}
	return run
}

func TestRecoverRunsMarksInterruptedProcedureRunsAndSteps(t *testing.T) {
	env := newTestEnv(t)
	proc := createM3Procedure(t, env.store, "recover-procedure")
	run := createProcedureRunViaStore(t, env.store, &proc.ID, nil, store.ProcedureRunRunning)
	step, err := env.store.CreateProcedureStepRun(t.Context(), store.CreateProcedureStepRunParams{
		ProcedureRunID: run.ID, StepID: "backup", Action: store.ProcedureStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateProcedureStepRun() error = %v", err)
	}
	recovered, err := RecoverRuns(t.Context(), env.store, nil)
	if err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	gotRun, err := env.store.GetProcedureRun(t.Context(), run.ID)
	if err != nil || gotRun.Status != store.ProcedureRunInterrupted || gotRun.FinishedAt == nil {
		t.Fatalf("procedure run after recovery = %+v, %v", gotRun, err)
	}
	gotStep, err := env.store.GetProcedureStepRun(t.Context(), step.ID)
	if err != nil || gotStep.Status != store.ProcedureStepInterrupted || gotStep.FinishedAt == nil {
		t.Fatalf("procedure step after recovery = %+v, %v", gotStep, err)
	}
}
