package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

type fakeJobRuntime struct {
	mu       sync.Mutex
	starts   []string
	cancels  []string
	approves []string
	rejects  []string
}

func (f *fakeJobRuntime) StartJobRun(_ context.Context, run *store.JobRun, _ *store.Job) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, run.ID)
	return nil
}

func (f *fakeJobRuntime) CancelJobRun(_ context.Context, runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, runID)
	return nil
}

func (f *fakeJobRuntime) ApproveJobStep(_ context.Context, runID, stepID, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approves = append(f.approves, runID+"/"+stepID+"/"+actor)
	return nil
}

func (f *fakeJobRuntime) RejectJobStep(_ context.Context, runID, stepID, actor, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejects = append(f.rejects, runID+"/"+stepID+"/"+actor+"/"+reason)
	return nil
}

func (f *fakeJobRuntime) snapshot() (starts, cancels, approves, rejects []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.starts...), append([]string(nil), f.cancels...),
		append([]string(nil), f.approves...), append([]string(nil), f.rejects...)
}

type fakeScheduleNotifier struct {
	mu      sync.Mutex
	reloads int
}

func (f *fakeScheduleNotifier) Reload(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloads++
	return nil
}

func (f *fakeScheduleNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reloads
}

type fakeHookTester struct {
	mu      sync.Mutex
	tested  []string
	configs []hooks.Config
	secrets [][]byte
	result  hooks.Result
	err     error
}

func (f *fakeHookTester) TestHook(_ context.Context, hookID string) (hooks.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tested = append(f.tested, hookID)
	return f.result, f.err
}

func (f *fakeHookTester) TestConfig(_ context.Context, cfg hooks.Config, secret []byte) (hooks.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs = append(f.configs, cfg)
	f.secrets = append(f.secrets, append([]byte(nil), secret...))
	return f.result, f.err
}

func createM3Job(t *testing.T, st *store.Store, name string) *store.Job {
	t.Helper()
	proc, err := st.CreateJob(t.Context(), store.CreateJobParams{
		Name: name, Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateJob(%q) error = %v", name, err)
	}
	return proc
}

func TestJobCRUDAndDAGValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	valid := map[string]any{
		"name": "nightly", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
			map[string]any{"id": "check", "action": "check", "depends": []any{"backup"}},
		}},
		"hooks": map[string]any{"on_success": []any{}},
	}
	rec := env.request(http.MethodPost, "/api/v1/jobs", valid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created jobResponse
	decodeBody(t, rec, &created)
	if created.Name != "nightly" || created.Mode != "graph" || created.ID == "" {
		t.Fatalf("created job = %+v", created)
	}

	rec = env.request(http.MethodGet, "/api/v1/jobs", nil)
	var list jobListResponse
	decodeBody(t, rec, &list)
	if rec.Code != http.StatusOK || len(list.Jobs) != 1 {
		t.Fatalf("list = %d %+v", rec.Code, list)
	}
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}

	update := map[string]any{
		"name": "nightly-v2",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
		}},
	}
	rec = env.request(http.MethodPut, "/api/v1/jobs/"+created.ID, update)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated jobResponse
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
	rec = env.request(http.MethodPost, "/api/v1/jobs", invalid)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid DAG status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(strings.ToLower(rec.Body.String()), "cycle") {
		t.Fatalf("invalid DAG error lost detail: %s", rec.Body.String())
	}

	if rec = env.request(http.MethodDelete, "/api/v1/jobs/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
}

func TestJobRunTriggerApproveRejectCancel(t *testing.T) {
	t.Parallel()
	runtime := &fakeJobRuntime{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Jobs = runtime })
	proc := createM3Job(t, env.store, "run-job")

	rec := env.request(http.MethodPost, "/api/v1/jobs/"+proc.ID+"/run", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run status = %d: %s", rec.Code, rec.Body.String())
	}
	var trigger jobRunTriggerResponse
	decodeBody(t, rec, &trigger)
	if trigger.JobRunID == "" {
		t.Fatal("run response has no job_run_id")
	}
	starts, _, _, _ := runtime.snapshot()
	if len(starts) != 1 || starts[0] != trigger.JobRunID {
		t.Fatalf("runtime starts = %v", starts)
	}
	if _, err := env.store.GetJobRun(t.Context(), trigger.JobRunID); err != nil {
		t.Fatalf("job run row missing: %v", err)
	}

	step, err := env.store.CreateJobStepRun(t.Context(), store.CreateJobStepRunParams{
		JobRunID: trigger.JobRunID, StepID: "approve", Action: store.JobStepApproval,
		Status: store.JobStepWaitingApproval,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun() error = %v", err)
	}
	rec = env.request(http.MethodGet, "/api/v1/job-runs/"+trigger.JobRunID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get run status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail jobRunResponse
	decodeBody(t, rec, &detail)
	if len(detail.Steps) != 1 || detail.Steps[0].StepID != "approve" {
		t.Fatalf("run detail = %+v", detail)
	}

	rec = env.request(http.MethodPost, "/api/v1/job-runs/"+trigger.JobRunID+"/steps/approve/approve", map[string]any{"approved_by": "alice"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, approves, _ := runtime.snapshot()
	if len(approves) != 1 || !strings.Contains(approves[0], "alice") {
		t.Fatalf("runtime approves = %v", approves)
	}

	rec = env.request(http.MethodPost, "/api/v1/job-runs/"+trigger.JobRunID+"/steps/approve/reject", map[string]any{"rejected_by": "bob", "reason": "freeze"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reject status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, _, rejects := runtime.snapshot()
	if len(rejects) != 1 || !strings.Contains(rejects[0], "freeze") {
		t.Fatalf("runtime rejects = %v", rejects)
	}

	// Keep the run active for cancel.
	_ = step
	rec = env.request(http.MethodPost, "/api/v1/job-runs/"+trigger.JobRunID+"/cancel", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d: %s", rec.Code, rec.Body.String())
	}
	_, cancels, _, _ := runtime.snapshot()
	if len(cancels) != 1 || cancels[0] != trigger.JobRunID {
		t.Fatalf("runtime cancels = %v", cancels)
	}
}

func TestJobApprovalAuditReadableNamesAndFallbacks(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.Jobs = &fakeJobRuntime{} })
	ctx := t.Context()

	proc := createM3Job(t, env.store, "weekly-offsite-verify")
	namedRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &proc.ID, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: namedRun.ID, StepID: "gate", Action: store.JobStepApproval, Status: store.JobStepWaitingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := env.request(http.MethodPost, "/api/v1/job-runs/"+namedRun.ID+"/steps/gate/approve", map[string]any{"approved_by": "alice"}); rec.Code != http.StatusAccepted {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}

	// Ad-hoc (nil JobID) run must fall back to "Ad-hoc job #<run_number>", never bare UUID.
	adhocRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: nil, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: adhocRun.ID, StepID: "gate", Action: store.JobStepApproval, Status: store.JobStepWaitingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	if rec := env.request(http.MethodPost, "/api/v1/job-runs/"+adhocRun.ID+"/steps/gate/reject", map[string]any{"rejected_by": "bob", "reason": "freeze"}); rec.Code != http.StatusAccepted {
		t.Fatalf("reject status = %d: %s", rec.Code, rec.Body.String())
	}

	// Deleted job (JobID cleared or missing) also falls back cleanly.
	deletedJob := createM3Job(t, env.store, "ephemeral-job")
	deletedRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &deletedJob.ID, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: deletedRun.ID, StepID: "gate", Action: store.JobStepApproval, Status: store.JobStepWaitingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.DeleteJob(ctx, deletedJob.ID); err != nil {
		t.Fatal(err)
	}
	if rec := env.request(http.MethodPost, "/api/v1/job-runs/"+deletedRun.ID+"/steps/gate/reject", map[string]any{"rejected_by": "carol", "reason": "gone"}); rec.Code != http.StatusAccepted {
		t.Fatalf("reject deleted job status = %d: %s", rec.Code, rec.Body.String())
	}

	audits, err := env.store.ListAudits(ctx, store.AuditFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	byRun := map[string]store.AuditLog{}
	for _, a := range audits {
		byRun[a.ResourceID] = a
	}
	if got := byRun[namedRun.ID]; got.Action != "job.approve" ||
		got.ResourceName != fmt.Sprintf("weekly-offsite-verify #%d", namedRun.RunNumber) ||
		got.Detail["decision"] != "approved" {
		t.Fatalf("named approve audit = %+v", got)
	}
	if got := byRun[adhocRun.ID]; got.Action != "job.reject" ||
		got.ResourceName != fmt.Sprintf("Ad-hoc job #%d", adhocRun.RunNumber) ||
		got.ResourceName == adhocRun.ID || got.Detail["decision"] != "rejected" {
		t.Fatalf("adhoc reject audit = %+v", got)
	}
	if got := byRun[deletedRun.ID]; got.Action != "job.reject" ||
		got.ResourceName != fmt.Sprintf("Ad-hoc job #%d", deletedRun.RunNumber) ||
		got.ResourceName == deletedRun.ID || got.Detail["decision"] != "rejected" {
		t.Fatalf("deleted job reject audit = %+v", got)
	}
}

func TestBackupAndJobEmbeddedScheduleAPI(t *testing.T) {
	t.Parallel()
	notifier := &fakeScheduleNotifier{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Schedules = notifier })
	repo := env.createRepositoryViaStore("scheduled-repo", "/srv/restic/scheduled", "schedule-secret")

	create := map[string]any{
		"name": "nightly", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{
			"cron_expr": "0 2 * * *", "timezone": "Europe/Berlin",
			"overlap_policy": "queue", "enabled": true,
		},
	}
	rec := env.request(http.MethodPost, "/api/v1/backups", create)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", rec.Code, rec.Body.String())
	}
	var created backupResponse
	decodeBody(t, rec, &created)
	if created.Schedule == nil || created.Schedule.Timezone != "Europe/Berlin" ||
		created.Schedule.OverlapPolicy != "queue" || !created.Schedule.Enabled {
		t.Fatalf("created backup schedule = %+v", created.Schedule)
	}
	if notifier.count() != 1 {
		t.Fatalf("notifier reloads = %d, want 1 after create", notifier.count())
	}

	rec = env.request(http.MethodPatch, "/api/v1/backups/"+created.ID, map[string]any{
		"schedule": map[string]any{"cron_expr": "30 1 * * *", "timezone": "UTC", "enabled": true},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update backup schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated backupResponse
	decodeBody(t, rec, &updated)
	if updated.Schedule == nil || updated.Schedule.CronExpr != "30 1 * * *" ||
		updated.Schedule.Timezone != "UTC" || !updated.Schedule.Enabled {
		t.Fatalf("updated backup schedule = %+v", updated.Schedule)
	}
	if notifier.count() != 2 {
		t.Fatalf("notifier reloads = %d, want 2 after update", notifier.count())
	}

	// A partial schedule update must preserve the omitted cron/timezone fields.
	rec = env.request(http.MethodPatch, "/api/v1/backups/"+created.ID, map[string]any{
		"schedule": map[string]any{"enabled": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable backup schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var disabled backupResponse
	decodeBody(t, rec, &disabled)
	if disabled.Schedule == nil || disabled.Schedule.Enabled ||
		disabled.Schedule.CronExpr != "30 1 * * *" || disabled.Schedule.Timezone != "UTC" {
		t.Fatalf("partial schedule update = %+v, want disabled with cron/timezone preserved", disabled.Schedule)
	}
	if notifier.count() != 3 {
		t.Fatalf("notifier reloads = %d, want 3 after partial update", notifier.count())
	}

	if rec = env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bad-cron", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{"cron_expr": "bad", "enabled": true},
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cron status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "bad-tz", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{"cron_expr": "* * * * *", "timezone": "Mars/Olympus", "enabled": true},
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad timezone status = %d: %s", rec.Code, rec.Body.String())
	}

	jobCreate := map[string]any{
		"name": "scheduled-job", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "backup", "action": "backup"},
		}},
		"schedule": map[string]any{"cron_expr": "0 3 * * *", "enabled": true},
	}
	rec = env.request(http.MethodPost, "/api/v1/jobs", jobCreate)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create job status = %d: %s", rec.Code, rec.Body.String())
	}
	var proc jobResponse
	decodeBody(t, rec, &proc)
	if proc.Schedule == nil || proc.Schedule.CronExpr != "0 3 * * *" || !proc.Schedule.Enabled ||
		proc.Schedule.Timezone != "UTC" {
		t.Fatalf("created job schedule = %+v", proc.Schedule)
	}
	rec = env.request(http.MethodPut, "/api/v1/jobs/"+proc.ID, map[string]any{
		"schedule": map[string]any{"enabled": false},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable job schedule status = %d: %s", rec.Code, rec.Body.String())
	}
	var disabledProc jobResponse
	decodeBody(t, rec, &disabledProc)
	if disabledProc.Schedule == nil || disabledProc.Schedule.Enabled ||
		disabledProc.Schedule.CronExpr != "0 3 * * *" || disabledProc.Schedule.Timezone != "UTC" {
		t.Fatalf("partial job schedule update = %+v", disabledProc.Schedule)
	}

	// The standalone schedule routes are gone.
	for _, path := range []string{"/api/v1/schedules", "/api/v1/schedules/" + proc.ID} {
		if rec = env.request(http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
		}
	}
}

func TestJobRunExposesHookWarnings(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	proc := createM3Job(t, env.store, "warning-job")
	run := createJobRunViaStore(t, env.store, &proc.ID, nil, store.JobRunRunning)
	if _, err := env.store.AppendJobRunWarnings(t.Context(), run.ID, store.JobRunWarning{
		HookID: "hook-1", HookName: "notify", Trigger: "on_success",
		Message: "hook returned 500", At: time.Date(2026, 6, 1, 2, 3, 4, 0, time.UTC),
	}); err != nil {
		t.Fatalf("AppendJobRunWarnings() error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/job-runs/"+run.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get job run status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail jobRunResponse
	decodeBody(t, rec, &detail)
	if len(detail.Warnings) != 1 || detail.Warnings[0].Message != "hook returned 500" ||
		detail.Warnings[0].HookID != "hook-1" {
		t.Fatalf("warnings = %+v", detail.Warnings)
	}
}

func TestHookCRUDAndTestNeverEchoesSecret(t *testing.T) {
	t.Parallel()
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

func TestStateIncludesActiveJobRuns(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	proc := createM3Job(t, env.store, "state-job")
	running := createJobRunViaStore(t, env.store, &proc.ID, nil, store.JobRunRunning)
	waiting := createJobRunViaStore(t, env.store, &proc.ID, &proc.ID, store.JobRunWaitingApproval)
	createJobRunViaStore(t, env.store, &proc.ID, nil, store.JobRunCompleted)

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	var state stateResponse
	decodeBody(t, rec, &state)
	if len(state.ActiveJobRuns) != 2 {
		t.Fatalf("active job runs = %+v", state.ActiveJobRuns)
	}
	ids := map[string]bool{running.ID: false, waiting.ID: false}
	for _, run := range state.ActiveJobRuns {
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
	if state.Counts.Jobs != 1 || state.Counts.JobRuns != 2 {
		t.Fatalf("counts = %+v", state.Counts)
	}
}

func createJobRunViaStore(t *testing.T, st *store.Store, jobID, scheduleID *string, status store.JobRunStatus) *store.JobRun {
	t.Helper()
	run, err := st.CreateJobRun(t.Context(), store.CreateJobRunParams{
		JobID: jobID, ScheduleID: scheduleID, Trigger: store.JobTriggerManual, Status: status,
	})
	if err != nil {
		t.Fatalf("CreateJobRun() error = %v", err)
	}
	return run
}

func TestRecoverRunsMarksInterruptedJobRunsAndSteps(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	proc := createM3Job(t, env.store, "recover-job")
	run := createJobRunViaStore(t, env.store, &proc.ID, nil, store.JobRunRunning)
	step, err := env.store.CreateJobStepRun(t.Context(), store.CreateJobStepRunParams{
		JobRunID: run.ID, StepID: "backup", Action: store.JobStepBackup,
	})
	if err != nil {
		t.Fatalf("CreateJobStepRun() error = %v", err)
	}
	recovered, err := RecoverRuns(t.Context(), env.store, nil)
	if err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	gotRun, err := env.store.GetJobRun(t.Context(), run.ID)
	if err != nil || gotRun.Status != store.JobRunInterrupted || gotRun.FinishedAt == nil {
		t.Fatalf("job run after recovery = %+v, %v", gotRun, err)
	}
	gotStep, err := env.store.GetJobStepRun(t.Context(), step.ID)
	if err != nil || gotStep.Status != store.JobStepInterrupted || gotStep.FinishedAt == nil {
		t.Fatalf("job step after recovery = %+v, %v", gotStep, err)
	}
}
