package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

type engineFinishedApprovalRuntime struct {
	st      *store.Store
	adapter *approvalStateAdapter
}

func (r *engineFinishedApprovalRuntime) StartJobRun(context.Context, *store.JobRun, *store.Job) error {
	return nil
}

func (r *engineFinishedApprovalRuntime) CancelJobRun(context.Context, string) error { return nil }

func (r *engineFinishedApprovalRuntime) ApproveJobStep(ctx context.Context, runID, stepID, actor string) error {
	// Deterministically reproduce the old race: the engine wakes and finishes
	// the approval step + run before MarkApprovalOutcome persists the decision.
	step, err := r.st.GetJobStepRunByStep(ctx, runID, stepID)
	if err != nil {
		return err
	}
	completed := store.JobStepCompleted
	if _, err := r.st.UpdateJobStepRun(ctx, step.ID, store.UpdateJobStepRunParams{Status: &completed}); err != nil {
		return err
	}
	if _, err := r.st.FinishJobRun(ctx, runID, store.FinishJobRunParams{Status: store.JobRunCompleted}); err != nil {
		return err
	}
	return r.adapter.MarkApprovalOutcome(ctx, job.ApprovalRequest{RunID: runID, StepID: stepID}, job.ApprovalOutcome{
		Decision: job.ApprovalApproved,
		Actor:    actor,
	})
}

func (r *engineFinishedApprovalRuntime) RejectJobStep(ctx context.Context, runID, stepID, actor, reason string) error {
	return r.adapter.MarkApprovalOutcome(ctx, job.ApprovalRequest{RunID: runID, StepID: stepID}, job.ApprovalOutcome{
		Decision: job.ApprovalRejected,
		Actor:    actor,
		Reason:   reason,
	})
}

func TestApprovalAPISucceedsAndAuditsWhenEngineFinishedBeforeOutcomePersistence(t *testing.T) {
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

	proc, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "approval-race", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "approve", "action": "approval"},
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
	if _, err := st.MarkWaitingApproval(ctx, run.ID, "approve", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("MarkWaitingApproval() error = %v", err)
	}

	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	runtime := &engineFinishedApprovalRuntime{st: st, adapter: &approvalStateAdapter{st: st}}
	server, err := api.New(api.Config{Store: st, Restic: runner, Jobs: runtime})
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}
	defer server.Close()
	httpServer := httptest.NewServer(server.Router())
	defer httpServer.Close()

	body, _ := json.Marshal(map[string]string{"approved_by": "alice"})
	req, err := http.NewRequest(http.MethodPost,
		httpServer.URL+"/api/v1/job-runs/"+run.ID+"/steps/approve/approve", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST approve error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		dump, _ := httputil.DumpResponse(resp, true)
		t.Fatalf("approve status = %d, want 202: %s", resp.StatusCode, dump)
	}
	_, _ = io.Copy(io.Discard, resp.Body)

	storedRun, err := st.GetJobRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetJobRun() error = %v", err)
	}
	if storedRun.Status != store.JobRunCompleted {
		t.Fatalf("run status after late approval = %q, want completed", storedRun.Status)
	}
	storedStep, err := st.GetJobStepRunByStep(ctx, run.ID, "approve")
	if err != nil {
		t.Fatalf("GetJobStepRunByStep() error = %v", err)
	}
	if storedStep.Status != store.JobStepCompleted || storedStep.ApprovedBy != "alice" {
		t.Fatalf("approval step after late approval = %+v, want completed by alice", storedStep)
	}

	audits, err := st.ListAudits(ctx, store.AuditFilter{Action: "job.approve", Limit: 10})
	if err != nil {
		t.Fatalf("ListAudits() error = %v", err)
	}
	if len(audits) != 1 {
		t.Fatalf("job.approve audits = %d, want exactly 1: %+v", len(audits), audits)
	}
	if audits[0].ResourceID != run.ID || audits[0].Status != store.AuditStatusSucceeded {
		t.Fatalf("approval audit = %+v", audits[0])
	}
}

func TestApprovalStateAdapterPreservesTerminalRunAndStepError(t *testing.T) {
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

	proc, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "approval-terminal", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "approve", "action": "approval"},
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
	if _, err := st.MarkWaitingApproval(ctx, run.ID, "approve", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("MarkWaitingApproval() error = %v", err)
	}
	step, err := st.GetJobStepRunByStep(ctx, run.ID, "approve")
	if err != nil {
		t.Fatalf("GetJobStepRunByStep() error = %v", err)
	}
	failedStep := store.JobStepFailed
	engineStepError := "job: approval rejected: change freeze"
	if _, err := st.UpdateJobStepRun(ctx, step.ID, store.UpdateJobStepRunParams{
		Status: &failedStep, ErrorMsg: &engineStepError,
	}); err != nil {
		t.Fatalf("UpdateJobStepRun() error = %v", err)
	}
	engineRunError := "approval rejected: change freeze"
	if _, err := st.FinishJobRun(ctx, run.ID, store.FinishJobRunParams{
		Status: store.JobRunFailed, ErrorMsg: engineRunError,
	}); err != nil {
		t.Fatalf("FinishJobRun() error = %v", err)
	}

	adapter := &approvalStateAdapter{st: st}
	if err := adapter.MarkApprovalOutcome(ctx, job.ApprovalRequest{RunID: run.ID, StepID: "approve"}, job.ApprovalOutcome{
		Decision: job.ApprovalRejected, Actor: "bob", Reason: "change freeze",
	}); err != nil {
		t.Fatalf("MarkApprovalOutcome() error = %v, want nil for already-terminal run", err)
	}
	storedRun, err := st.GetJobRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetJobRun() error = %v", err)
	}
	if storedRun.Status != store.JobRunFailed || storedRun.ErrorMsg != engineRunError {
		t.Fatalf("terminal run overwritten: %+v", storedRun)
	}
	storedStep, err := st.GetJobStepRunByStep(ctx, run.ID, "approve")
	if err != nil {
		t.Fatalf("GetJobStepRunByStep() error = %v", err)
	}
	if storedStep.Status != store.JobStepFailed || storedStep.ErrorMsg != engineStepError || storedStep.ApprovedBy != "bob" {
		t.Fatalf("terminal step overwritten: %+v", storedStep)
	}
}
