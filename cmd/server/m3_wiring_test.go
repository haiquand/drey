package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestM3WiringManualJobRunCompletes(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator: adapter, Repositories: adapter, HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("restserver.New() error = %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps, err := newM3Dependencies(st, runner, bus, restHandler, "", logger)
	if err != nil {
		t.Fatalf("newM3Dependencies() error = %v", err)
	}
	defer func() {
		_ = deps.runtime.Close(context.Background())
		_ = deps.scheduler.Stop(context.Background())
		_ = deps.hooks.Close()
		deps.apiServer.Close()
	}()

	handler := newMux(deps.apiServer.Router(), restHandler, http.NotFoundHandler())
	server := httptest.NewServer(handler)
	defer server.Close()

	postJSON := func(path string, payload any) *http.Response {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("json.Marshal() error = %v", err)
		}
		resp, err := http.Post(server.URL+path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s error = %v", path, err)
		}
		return resp
	}

	resp := postJSON("/api/v1/jobs", map[string]any{
		"name": "server-wiring", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
	})
	if resp.StatusCode != http.StatusCreated {
		body, _ := httputil.DumpResponse(resp, true)
		resp.Body.Close()
		t.Fatalf("create job status = %d: %s", resp.StatusCode, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	resp = postJSON("/api/v1/jobs/"+created.ID+"/run", nil)
	if resp.StatusCode != http.StatusAccepted {
		body, _ := httputil.DumpResponse(resp, true)
		resp.Body.Close()
		t.Fatalf("run job status = %d: %s", resp.StatusCode, body)
	}
	var trigger struct {
		JobRunID string `json:"job_run_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&trigger)
	resp.Body.Close()
	if trigger.JobRunID == "" {
		t.Fatal("job_run_id is empty")
	}

	deadline := time.Now().Add(3 * time.Second)
	var run *store.JobRun
	for time.Now().Before(deadline) {
		run, err = st.GetJobRun(ctx, trigger.JobRunID)
		if err != nil {
			t.Fatalf("GetJobRun() error = %v", err)
		}
		if run.Status == store.JobRunCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if run == nil || run.Status != store.JobRunCompleted {
		t.Fatalf("job run = %+v, want completed", run)
	}
	steps, err := st.ListJobStepRuns(ctx, run.ID)
	if err != nil || len(steps) != 1 || steps[0].Status != store.JobStepCompleted {
		t.Fatalf("job steps = %+v, %v", steps, err)
	}

	resp, err = http.Get(server.URL + "/api/v1/job-runs/" + run.ID)
	if err != nil {
		t.Fatalf("GET job run error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get job run status = %d", resp.StatusCode)
	}
	var detail struct {
		Status string `json:"status"`
		Steps  []struct {
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatalf("decode job run detail: %v", err)
	}
	if detail.Status != "completed" || len(detail.Steps) != 1 || detail.Steps[0].Status != "completed" {
		t.Fatalf("job run detail = %+v", detail)
	}
}

type blockingCheckRunner struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingCheckRunner) RunStep(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
	if invocation.Action == job.ActionCheck {
		r.once.Do(func() { close(r.started) })
		select {
		case <-r.release:
			return job.StepResult{Status: job.StepCompleted}, nil
		case <-ctx.Done():
			return job.StepResult{Status: job.StepCanceled}, ctx.Err()
		}
	}
	return job.StepResult{Status: job.StepCompleted}, nil
}

func TestM3ApprovalTransitionsRunBackToRunningBeforeCompletion(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	bus := core.NewEventBus()
	defer bus.Close()
	proc, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "approval-check", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "approve", "action": "approval"},
			map[string]any{"id": "check", "action": "check", "depends": []any{"approve"}},
		}},
	})
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	run, err := st.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &proc.ID, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatalf("CreateJobRun() error = %v", err)
	}
	runner := &blockingCheckRunner{started: make(chan struct{}), release: make(chan struct{})}
	state := &jobStateAdapter{st: st}
	approvals := job.NewApprovalManager(job.ApprovalManagerConfig{
		Events: bus, State: &approvalStateAdapter{st: st},
	})
	engine := job.NewEngine(job.EngineConfig{Runner: runner, State: state, Approvals: approvals})
	runtime := newJobRuntime(st, engine, approvals)
	defer func() { _ = runtime.Close(context.Background()) }()
	if err := runtime.StartJobRun(ctx, run, proc); err != nil {
		t.Fatalf("StartJobRun() error = %v", err)
	}

	waitForRunStatus(t, st, run.ID, store.JobRunWaitingApproval, 2*time.Second)
	if err := runtime.ApproveJobStep(ctx, run.ID, "approve", "alice"); err != nil {
		t.Fatalf("ApproveJobStep() error = %v", err)
	}
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("step 2 did not start after approval")
	}
	during, err := st.GetJobRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetJobRun(during) error = %v", err)
	}
	if during.Status != store.JobRunRunning {
		t.Fatalf("run status while step 2 executes = %q, want running", during.Status)
	}
	if during.ErrorMsg != "" {
		t.Fatalf("run error_msg during execution = %q, want empty", during.ErrorMsg)
	}
	steps, err := st.ListJobStepRuns(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListJobStepRuns() error = %v", err)
	}
	statusByStep := make(map[string]store.JobStepStatus, len(steps))
	for _, step := range steps {
		statusByStep[step.StepID] = step.Status
	}
	if statusByStep["approve"] != store.JobStepCompleted || statusByStep["check"] != store.JobStepRunning {
		t.Fatalf("step statuses during execution = %v", statusByStep)
	}

	close(runner.release)
	waitForRunStatus(t, st, run.ID, store.JobRunCompleted, 3*time.Second)
}

func waitForRunStatus(t *testing.T, st *store.Store, runID string, want store.JobRunStatus, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		run, err := st.GetJobRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("GetJobRun() error = %v", err)
		}
		if run.Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, _ := st.GetJobRun(context.Background(), runID)
	t.Fatalf("job run status = %q, want %q", run.Status, want)
}
