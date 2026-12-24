package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

const (
	m3FakeResticModeEnv    = "DREY_M3_FAKE_RESTIC_MODE"
	m3FakeResticCounterEnv = "DREY_M3_FAKE_RESTIC_COUNTER"
	m3FakeResticStartedEnv = "DREY_M3_FAKE_RESTIC_STARTED"
	m3FakeResticPassword   = "m3-job-lock-password-very-secret"
)

// TestM3FakeResticHelperProcess acts as a minimal restic binary that either
// fails with a real external repository lock or blocks until context cancel.
func TestM3FakeResticHelperProcess(t *testing.T) {
	mode := os.Getenv(m3FakeResticModeEnv)
	if mode == "" {
		return
	}
	if counter := os.Getenv(m3FakeResticCounterEnv); counter != "" {
		f, err := os.OpenFile(counter, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, "attempt")
			_ = f.Close()
		}
	}
	switch mode {
	case "lock":
		fmt.Fprintf(os.Stderr,
			"Fatal: unable to create lock in backend: repository is already locked by another restic process (password=%s)\n",
			os.Getenv("RESTIC_PASSWORD"))
		os.Exit(1)
	case "wait":
		if started := os.Getenv(m3FakeResticStartedEnv); started != "" {
			_ = os.WriteFile(started, []byte("started"), 0o600)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		fmt.Fprintln(os.Stderr, "fake restic: unknown mode")
		os.Exit(2)
	}
}

type m3JobFixture struct {
	repo   *store.Repository
	backup *store.Backup
}

func newM3JobFixture(t *testing.T, st *store.Store, name string) m3JobFixture {
	t.Helper()
	ctx := context.Background()
	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:     name,
		Type:     store.RepoTypeLocal,
		Location: "fake://" + name,
		Origin:   store.RepoOriginAttach,
		Password: []byte(m3FakeResticPassword),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	existing := t.TempDir()
	backup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name:    name + "-backup",
		RepoID:  repo.ID,
		Sources: []string{existing},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}
	return m3JobFixture{repo: repo, backup: backup}
}

func m3ActionParams(action job.Action, fixture m3JobFixture) map[string]any {
	switch action {
	case job.ActionBackup:
		return map[string]any{"backup_id": fixture.backup.ID}
	case job.ActionCheck, job.ActionForget:
		return map[string]any{"repo_id": fixture.repo.ID}
	default:
		return nil
	}
}

func m3FakeRunner(t *testing.T, mode, counter, started string) *core.Runner {
	t.Helper()
	env := []string{m3FakeResticModeEnv + "=" + mode}
	if counter != "" {
		env = append(env, m3FakeResticCounterEnv+"="+counter)
	}
	if started != "" {
		env = append(env, m3FakeResticStartedEnv+"="+started)
	}
	return core.NewRunner(core.RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=^TestM3FakeResticHelperProcess$"},
		Env:        env,
	})
}

func m3DiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func assertM3Sanitized(t *testing.T, label, text string) {
	t.Helper()
	if strings.Contains(text, m3FakeResticPassword) {
		t.Fatalf("%s leaked repository password: %q", label, text)
	}
	if !strings.Contains(text, "locked") {
		t.Fatalf("%s = %q, want external lock error message", label, text)
	}
}

func TestJobStepRunnerPreservesTypedExternalLockError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newGuardTestStore(t)
	for _, action := range []job.Action{job.ActionBackup, job.ActionCheck, job.ActionForget} {
		t.Run(string(action), func(t *testing.T) {
			fixture := newM3JobFixture(t, st, "typed-lock-"+string(action))
			runner := m3FakeRunner(t, "lock", "", "")
			stepRunner := &jobStepRunner{st: st, runner: runner, logger: m3DiscardLogger()}

			result, err := stepRunner.RunStep(ctx, job.StepInvocation{
				Action: action,
				Params: m3ActionParams(action, fixture),
			})
			if err == nil {
				t.Fatal("RunStep() error = nil, want external lock failure")
			}
			if !errors.Is(err, core.ErrExternalLock) {
				t.Fatalf("RunStep() error = %v, want core.ErrExternalLock", err)
			}
			var lockErr *core.ExternalLockError
			if !errors.As(err, &lockErr) {
				t.Fatalf("RunStep() error type = %T, want *core.ExternalLockError", err)
			}
			if !errors.Is(result.Err, core.ErrExternalLock) {
				t.Fatalf("StepResult.Err = %v, want core.ErrExternalLock", result.Err)
			}
			if result.Status != job.StepFailed {
				t.Fatalf("step status = %q, want failed", result.Status)
			}
			assertM3Sanitized(t, "StepResult.Error", result.Error)

			runID, _ := result.Output["run_id"].(string)
			if runID == "" {
				t.Fatalf("run_id missing from output: %+v", result.Output)
			}
			run, err := st.GetRun(ctx, runID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			assertM3Sanitized(t, "persisted run error", run.ErrorMsg)
			logEntry, err := st.GetRunLog(ctx, runID)
			if err != nil {
				t.Fatalf("GetRunLog() error = %v", err)
			}
			assertM3Sanitized(t, "persisted run log", logEntry.Content)
		})
	}
}

func TestJobEngineDoesNotRetryExternalLockJobStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newGuardTestStore(t)
	for _, action := range []job.Action{job.ActionBackup, job.ActionCheck, job.ActionForget} {
		t.Run(string(action), func(t *testing.T) {
			fixture := newM3JobFixture(t, st, "retry-lock-"+string(action))
			counter := filepath.Join(t.TempDir(), "attempts")
			runner := m3FakeRunner(t, "lock", counter, "")
			stepRunner := &jobStepRunner{st: st, runner: runner, logger: m3DiscardLogger()}
			jobRun, err := st.CreateJobRun(ctx, store.CreateJobRunParams{Trigger: store.JobTriggerManual})
			if err != nil {
				t.Fatalf("CreateJobRun() error = %v", err)
			}
			engine := job.NewEngine(job.EngineConfig{Runner: stepRunner, State: &jobStateAdapter{st: st}})
			result, err := engine.Run(ctx, job.RunRequest{
				RunID:   jobRun.ID,
				JobName: "lock-" + string(action),
				Mode:    job.ModeGraph,
				Definition: job.Definition{Steps: []job.Step{{
					ID:          "locked",
					Action:      action,
					Params:      m3ActionParams(action, fixture),
					RetryPolicy: &job.RetryPolicy{Limit: 2},
				}}},
			})
			if err != nil {
				t.Fatalf("Engine.Run() error = %v", err)
			}
			if result.Status != job.RunFailed || len(result.Steps) != 1 {
				t.Fatalf("run result = %+v, want failed single step", result)
			}
			step := result.Steps[0]
			if step.Attempts != 1 {
				t.Fatalf("step attempts = %d, want 1 (external lock must not be retried)", step.Attempts)
			}
			if step.Status != job.StepFailed {
				t.Fatalf("step status = %q, want failed", step.Status)
			}
			assertM3Sanitized(t, "surfaced step error", step.Error)
			data, err := os.ReadFile(counter)
			if err != nil {
				t.Fatalf("read attempt counter: %v", err)
			}
			if got := strings.Count(string(data), "attempt"); got != 1 {
				t.Fatalf("restic invocations = %d, want exactly 1", got)
			}
			storedRun, err := st.GetJobRun(ctx, jobRun.ID)
			if err != nil {
				t.Fatalf("GetJobRun() error = %v", err)
			}
			assertM3Sanitized(t, "job run error", storedRun.ErrorMsg)
			steps, err := st.ListJobStepRuns(ctx, jobRun.ID)
			if err != nil || len(steps) != 1 {
				t.Fatalf("ListJobStepRuns() = %+v, %v", steps, err)
			}
			assertM3Sanitized(t, "job step run error", steps[0].ErrorMsg)

			runID, _ := step.Output["run_id"].(string)
			if runID == "" {
				t.Fatalf("run_id missing from step output: %+v", step.Output)
			}
			legacyRun, err := st.GetRun(ctx, runID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			assertM3Sanitized(t, "legacy run error", legacyRun.ErrorMsg)
			logEntry, err := st.GetRunLog(ctx, runID)
			if err != nil {
				t.Fatalf("GetRunLog() error = %v", err)
			}
			assertM3Sanitized(t, "legacy run log", logEntry.Content)
		})
	}
}

func TestJobStepRunnerPreservesContextCanceledClassification(t *testing.T) {
	t.Parallel()
	st := newGuardTestStore(t)
	for _, action := range []job.Action{job.ActionBackup, job.ActionCheck, job.ActionForget} {
		t.Run(string(action), func(t *testing.T) {
			fixture := newM3JobFixture(t, st, "cancel-"+string(action))
			started := filepath.Join(t.TempDir(), "started")
			runner := m3FakeRunner(t, "wait", "", started)
			stepRunner := &jobStepRunner{st: st, runner: runner, logger: m3DiscardLogger()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			type outcome struct {
				result job.StepResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := stepRunner.RunStep(ctx, job.StepInvocation{
					Action: action,
					Params: m3ActionParams(action, fixture),
				})
				done <- outcome{result: result, err: err}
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
			cancel()

			var got outcome
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("RunStep() did not return after context cancellation")
			}
			if got.err == nil {
				t.Fatal("RunStep() error = nil, want context canceled")
			}
			if !errors.Is(got.err, context.Canceled) {
				t.Fatalf("RunStep() error = %v, want context.Canceled classification", got.err)
			}
			if !errors.Is(got.result.Err, context.Canceled) {
				t.Fatalf("StepResult.Err = %v, want context.Canceled classification", got.result.Err)
			}
			if got.result.Status != job.StepFailed {
				t.Fatalf("step status = %q, want failed wrapper around cancellation", got.result.Status)
			}
			runID, _ := got.result.Output["run_id"].(string)
			if runID == "" {
				t.Fatalf("run_id missing from output: %+v", got.result.Output)
			}
			legacyRun, err := st.GetRun(context.Background(), runID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			if legacyRun.Status != store.RunStatusCanceled || legacyRun.ErrorMsg != "run canceled" {
				t.Fatalf("legacy run = %+v, want canceled", legacyRun)
			}
		})
	}
}
