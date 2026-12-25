package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

func TestJobStepRunnerLinksLegacyRunBeforeStepCompletes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newGuardTestStore(t)
	for _, action := range []job.Action{job.ActionBackup, job.ActionCheck, job.ActionForget} {
		t.Run(string(action), func(t *testing.T) {
			fixture := newM3JobFixture(t, st, "link-"+string(action))
			jobRun, err := st.CreateJobRun(ctx, store.CreateJobRunParams{Trigger: store.JobTriggerManual})
			if err != nil {
				t.Fatalf("CreateJobRun() error = %v", err)
			}
			if _, err := st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
				JobRunID: jobRun.ID, StepID: "work", Action: store.JobStepAction(action),
				Status: store.JobStepRunning,
			}); err != nil {
				t.Fatalf("CreateJobStepRun() error = %v", err)
			}
			started := filepath.Join(t.TempDir(), "started")
			runner := m3FakeRunner(t, "wait", "", started)
			stepRunner := &jobStepRunner{st: st, runner: runner, logger: m3DiscardLogger()}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := stepRunner.RunStep(runCtx, job.StepInvocation{
					RunID: jobRun.ID, StepID: "work", Action: action,
					Params: m3ActionParams(action, fixture),
				})
				done <- err
			}()

			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(started); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("fake restic did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			step, err := st.GetJobStepRunByStep(ctx, jobRun.ID, "work")
			if err != nil {
				t.Fatalf("GetJobStepRunByStep() error = %v", err)
			}
			if step.RunID == nil || *step.RunID == "" {
				t.Fatalf("running job step has no linked legacy run: %+v", step)
			}
			legacy, err := st.GetRun(ctx, *step.RunID)
			if err != nil {
				t.Fatalf("GetRun(%q) error = %v", *step.RunID, err)
			}
			if legacy.Status != store.RunStatusRunning {
				t.Fatalf("legacy run status = %q, want running while step executes", legacy.Status)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("RunStep() did not return after cancellation")
			}
		})
	}
}

func TestRemoteJobStepLinksLegacyRunBeforeDispatchCompletes(t *testing.T) {
	t.Parallel()
	env := newRemoteJobLogEnv(t)
	dispatch := env.startJobAndReadDispatch()

	runs, err := env.st.ListJobRuns(env.ctx, 10)
	if err != nil {
		t.Fatalf("ListJobRuns() error = %v", err)
	}
	var jobRun *store.JobRun
	for i := range runs {
		if runs[i].JobID != nil && *runs[i].JobID == env.job.ID {
			jobRun = &runs[i]
			break
		}
	}
	if jobRun == nil || jobRun.Status != store.JobRunRunning {
		t.Fatalf("running job run = %+v, want running", jobRun)
	}
	steps, err := env.st.ListJobStepRuns(env.ctx, jobRun.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("ListJobStepRuns() = %+v, %v", steps, err)
	}
	if steps[0].RunID == nil || *steps[0].RunID != dispatch.RunID {
		t.Fatalf("running remote job step run_id = %v, want %q before result", steps[0].RunID, dispatch.RunID)
	}
	legacy, err := env.st.GetRun(env.ctx, dispatch.RunID)
	if err != nil {
		t.Fatalf("GetRun(%q) error = %v", dispatch.RunID, err)
	}
	if legacy.Status != store.RunStatusRunning {
		t.Fatalf("remote legacy run status = %q, want running", legacy.Status)
	}

	writeRemoteJobAgentFrame(t, env.conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: dispatch.RunID, Status: "completed", ExitCode: 0,
		SnapshotID: "snap-m65-linked",
	})
	finished := env.waitJobRun(store.JobRunCompleted)
	steps, err = env.st.ListJobStepRuns(env.ctx, finished.ID)
	if err != nil || len(steps) != 1 || steps[0].RunID == nil || *steps[0].RunID != dispatch.RunID {
		t.Fatalf("finished job step link = %+v, %v, want %q", steps, err, dispatch.RunID)
	}
}

func TestJobStepRunnerSnapshotsSourceNameOnBackup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newGuardTestStore(t)
	fixture := newM3JobFixture(t, st, "source-name-local")
	srcDir := t.TempDir()
	source, err := st.CreateSource(ctx, store.CreateSourceParams{
		Name: "job-local-source", Paths: []string{srcDir},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	if _, err := st.UpdateBackup(ctx, fixture.backup.ID, store.UpdateBackupParams{
		SourceID: &source.ID, Sources: &source.Paths,
	}); err != nil {
		t.Fatalf("UpdateBackup() error = %v", err)
	}
	jobRun, err := st.CreateJobRun(ctx, store.CreateJobRunParams{Trigger: store.JobTriggerManual})
	if err != nil {
		t.Fatalf("CreateJobRun() error = %v", err)
	}
	if _, err := st.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "work", Action: store.JobStepBackup,
		Status: store.JobStepRunning,
	}); err != nil {
		t.Fatalf("CreateJobStepRun() error = %v", err)
	}
	stepRunner := &jobStepRunner{st: st, runner: m3FakeRunner(t, "lock", "", ""), logger: m3DiscardLogger()}
	// The fake restic helper returns a lock error after the legacy run row is
	// created; verify source_name was persisted at run creation time.
	_, _ = stepRunner.RunStep(ctx, job.StepInvocation{
		RunID: jobRun.ID, StepID: "work", Action: job.ActionBackup,
		Params: m3ActionParams(job.ActionBackup, fixture),
	})
	step, err := st.GetJobStepRunByStep(ctx, jobRun.ID, "work")
	if err != nil || step.RunID == nil || *step.RunID == "" {
		t.Fatalf("GetJobStepRunByStep() = %+v, %v", step, err)
	}
	legacy, err := st.GetRun(ctx, *step.RunID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if legacy.SourceName != "job-local-source" {
		t.Fatalf("local job backup run SourceName = %q, want %q", legacy.SourceName, "job-local-source")
	}
}
