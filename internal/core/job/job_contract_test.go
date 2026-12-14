package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
)

type runnerFunc func(context.Context, job.StepInvocation) (job.StepResult, error)

func (f runnerFunc) RunStep(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
	return f(ctx, invocation)
}

func completed(output map[string]any) (job.StepResult, error) {
	return job.StepResult{Status: job.StepCompleted, Output: output}, nil
}

func TestCompileGraphAndStages(t *testing.T) {
	tests := []struct {
		name       string
		mode       job.Mode
		definition any
		wantOrder  []string
		check      func(*testing.T, *job.Plan)
	}{
		{
			name: "graph",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}},
				{ID: "c", Action: job.ActionForget, Depends: []string{"a"}},
			}},
			wantOrder: []string{"a", "b", "c"},
			check: func(t *testing.T, plan *job.Plan) {
				if !reflect.DeepEqual(plan.Node("b").Depends, []string{"a"}) {
					t.Fatalf("b depends = %v", plan.Node("b").Depends)
				}
			},
		},
		{
			name: "stages object form with barriers",
			mode: job.ModeStages,
			definition: json.RawMessage(`{
				"stages": [
					{"name":"first", "steps":[{"id":"a","action":"backup"},{"id":"b","action":"check"}]},
					{"name":"second", "steps":[{"id":"c","action":"forget"},{"id":"d","action":"plan"}]}
				]
			}`),
			wantOrder: []string{"a", "b", "c", "d"},
			check: func(t *testing.T, plan *job.Plan) {
				if !reflect.DeepEqual(plan.Node("c").Depends, []string{"a", "b"}) {
					t.Fatalf("c depends = %v, want stage barrier [a b]", plan.Node("c").Depends)
				}
				if !reflect.DeepEqual(plan.Node("d").Depends, []string{"a", "b"}) {
					t.Fatalf("d depends = %v, want stage barrier [a b]", plan.Node("d").Depends)
				}
			},
		},
		{
			name: "stages array form and JSON aliases",
			mode: job.ModeStages,
			definition: json.RawMessage(`{
				"stages": [
					[{"step_id":"a","action":"backup","timeout":5,"retry_policy":{"limit":1,"interval_sec":0,"backoff":"fixed"}}],
					[{"id":"b","action":"check"}]
				]
			}`),
			wantOrder: []string{"a", "b"},
			check: func(t *testing.T, plan *job.Plan) {
				if plan.Node("a").Step.TimeoutSec != 5 {
					t.Fatalf("timeout alias not parsed: %+v", plan.Node("a").Step)
				}
				if !reflect.DeepEqual(plan.Node("b").Depends, []string{"a"}) {
					t.Fatalf("b depends = %v", plan.Node("b").Depends)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := job.Compile(test.mode, test.definition)
			if err != nil {
				t.Fatalf("Compile() error = %v", err)
			}
			if !reflect.DeepEqual(plan.Order, test.wantOrder) {
				t.Fatalf("order = %v, want %v", plan.Order, test.wantOrder)
			}
			if err := plan.Validate(); err != nil {
				t.Fatalf("Plan.Validate() error = %v", err)
			}
			test.check(t, plan)
		})
	}
}

func TestValidateRejectsInvalidDefinitions(t *testing.T) {
	tests := []struct {
		name       string
		mode       job.Mode
		definition job.Definition
		want       error
		contains   string
	}{
		{
			name: "cycle",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, Depends: []string{"b"}},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}},
			}},
			want:     job.ErrCycle,
			contains: "a, b",
		},
		{
			name: "missing dependency",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, Depends: []string{"missing"}},
			}},
			want: job.ErrMissingDependency,
		},
		{
			name: "duplicate step id",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup},
				{ID: "a", Action: job.ActionCheck},
			}},
			want: job.ErrDuplicateStep,
		},
		{
			name: "invalid action",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: "restore"},
			}},
			want: job.ErrInvalidAction,
		},
		{
			name: "invalid retry limit",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: -1}},
			}},
			want: job.ErrInvalidRetryPolicy,
		},
		{
			name: "invalid retry interval",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{IntervalSec: -3}},
			}},
			want: job.ErrInvalidRetryPolicy,
		},
		{
			name: "invalid backoff",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Backoff: "random"}},
			}},
			want: job.ErrInvalidRetryPolicy,
		},
		{
			name: "invalid timeout",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, Timeout: -time.Second},
			}},
			want: job.ErrInvalidTimeout,
		},
		{
			name: "invalid continue_on",
			mode: job.ModeGraph,
			definition: job.Definition{Steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, ContinueOn: []job.ContinueCondition{"sometimes"}},
			}},
			want: job.ErrInvalidContinueOn,
		},
		{
			name:       "empty job",
			mode:       job.ModeGraph,
			definition: job.Definition{},
			want:       job.ErrInvalidDefinition,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := job.Compile(test.mode, test.definition)
			if !errors.Is(err, test.want) {
				t.Fatalf("Compile() error = %v, want errors.Is(%v)", err, test.want)
			}
			if test.contains != "" && !strings.Contains(err.Error(), test.contains) {
				t.Fatalf("error = %q, want it to contain %q", err, test.contains)
			}
		})
	}
}

func TestEngineRunsZeroIndegreeStepsInParallel(t *testing.T) {
	barrier := make(chan struct{})
	var started int32
	runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
		if atomic.AddInt32(&started, 1) == 2 {
			close(barrier)
		}
		select {
		case <-barrier:
			return completed(nil)
		case <-ctx.Done():
			return job.StepResult{}, ctx.Err()
		}
	})
	engine := job.NewEngine(job.EngineConfig{Runner: runner})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	result, err := engine.Run(ctx, job.RunRequest{
		RunID:   "parallel",
		JobName: "parallel",
		Mode:    job.ModeGraph,
		Definition: job.Definition{Steps: []job.Step{
			{ID: "a", Action: job.ActionBackup},
			{ID: "b", Action: job.ActionCheck},
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Status != job.RunCompleted {
		t.Fatalf("status = %q, want completed; steps = %+v", result.Status, result.Steps)
	}
	if atomic.LoadInt32(&started) != 2 {
		t.Fatalf("started = %d, want both steps", started)
	}
}

func TestInterpolationAndExplicitMissingField(t *testing.T) {
	var got any
	runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
		switch invocation.StepID {
		case "a":
			return completed(map[string]any{"snapshot": "snap-1", "nested": map[string]any{"id": "inner"}})
		case "b":
			got = invocation.Params["ref"]
			return completed(nil)
		default:
			t.Fatalf("unexpected runner call for %q", invocation.StepID)
			return job.StepResult{}, nil
		}
	})
	engine := job.NewEngine(job.EngineConfig{Runner: runner})
	result, err := engine.Run(context.Background(), job.RunRequest{
		Mode: job.ModeGraph,
		Definition: job.Definition{Steps: []job.Step{
			{ID: "a", Action: job.ActionBackup},
			{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, Params: map[string]any{
				"ref":    "${STEPS.a.output.snapshot}",
				"nested": "${STEPS.a.output.nested.id}",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Status != job.RunCompleted || got != "snap-1" {
		t.Fatalf("status = %q got = %v", result.Status, got)
	}

	var called int32
	missingRunner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
		if invocation.StepID == "b" {
			atomic.AddInt32(&called, 1)
		}
		return completed(map[string]any{"snapshot": "snap-1"})
	})
	result, err = job.NewEngine(job.EngineConfig{Runner: missingRunner}).Run(context.Background(), job.RunRequest{
		Mode: job.ModeGraph,
		Definition: job.Definition{Steps: []job.Step{
			{ID: "a", Action: job.ActionBackup},
			{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, Params: map[string]any{
				"ref": "${STEPS.a.output.missing}",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("Run(missing output) error = %v", err)
	}
	if result.Status != job.RunFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if atomic.LoadInt32(&called) != 0 {
		t.Fatal("runner ran despite a missing interpolation field")
	}
	if !strings.Contains(result.Steps[1].Error, `output field "missing" is missing`) {
		t.Fatalf("step error = %q, want explicit missing-field error", result.Steps[1].Error)
	}
}

func TestConditionsAndContinueOnGating(t *testing.T) {
	tests := []struct {
		name      string
		steps     []job.Step
		runner    runnerFunc
		wantRun   job.RunStatus
		wantCalls map[string]int32
		check     func(*testing.T, *job.RunResult)
	}{
		{
			name: "condition true and false",
			steps: []job.Step{
				{ID: "a", Action: job.ActionBackup},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, When: `${STEPS.a.output.snapshot} == "snap-1"`},
				{ID: "c", Action: job.ActionForget, Depends: []string{"b"}, When: `${STEPS.a.output.snapshot} == "other"`},
			},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				if invocation.StepID == "a" {
					return completed(map[string]any{"snapshot": "snap-1"})
				}
				return completed(nil)
			},
			wantRun:   job.RunCompleted,
			wantCalls: map[string]int32{"a": 1, "b": 1, "c": 0},
			check: func(t *testing.T, result *job.RunResult) {
				if result.Steps[2].Status != job.StepSkipped {
					t.Fatalf("c status = %q, want skipped", result.Steps[2].Status)
				}
				if !strings.Contains(result.Steps[2].SkippedReason, "condition") {
					t.Fatalf("c skipped reason = %q", result.Steps[2].SkippedReason)
				}
			},
		},
		{
			name: "failure can continue",
			steps: []job.Step{
				{ID: "a", Action: job.ActionBackup},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, ContinueOn: []job.ContinueCondition{job.ContinueOnFailure}},
				{ID: "c", Action: job.ActionForget, Depends: []string{"a"}},
			},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				if invocation.StepID == "a" {
					return job.StepResult{Status: job.StepFailed, Error: "boom"}, nil
				}
				return completed(nil)
			},
			wantRun:   job.RunFailed,
			wantCalls: map[string]int32{"a": 1, "b": 1, "c": 0},
			check: func(t *testing.T, result *job.RunResult) {
				if result.Steps[2].Status != job.StepSkipped {
					t.Fatalf("c status = %q, want skipped", result.Steps[2].Status)
				}
			},
		},
		{
			name: "error can continue",
			steps: []job.Step{
				{ID: "a", Action: job.ActionBackup},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, ContinueOn: []job.ContinueCondition{job.ContinueOnError}},
			},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				if invocation.StepID == "a" {
					return job.StepResult{}, errors.New("runner error")
				}
				return completed(nil)
			},
			wantRun:   job.RunFailed,
			wantCalls: map[string]int32{"a": 1, "b": 1},
		},
		{
			name: "skipped can continue",
			steps: []job.Step{
				{ID: "a", Action: job.ActionBackup, When: "false"},
				{ID: "b", Action: job.ActionCheck, Depends: []string{"a"}, ContinueOn: []job.ContinueCondition{job.ContinueOnSkipped}},
				{ID: "c", Action: job.ActionForget, Depends: []string{"a"}},
			},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return completed(nil)
			},
			wantRun:   job.RunCompleted,
			wantCalls: map[string]int32{"a": 0, "b": 1, "c": 0},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			calls := make(map[string]int32)
			runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				mu.Lock()
				calls[invocation.StepID]++
				mu.Unlock()
				return test.runner(ctx, invocation)
			})
			result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
				Mode:       job.ModeGraph,
				Definition: job.Definition{Steps: test.steps},
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if result.Status != test.wantRun {
				t.Fatalf("status = %q, want %q; steps = %+v", result.Status, test.wantRun, result.Steps)
			}
			for id, want := range test.wantCalls {
				if calls[id] != want {
					t.Fatalf("calls[%s] = %d, want %d; all = %v", id, calls[id], want, calls)
				}
			}
			if test.check != nil {
				test.check(t, result)
			}
		})
	}
}

type typedLockError struct{}

func (typedLockError) Error() string      { return "repository already locked" }
func (typedLockError) ExternalLock() bool { return true }

func TestTimeoutAndRetryPolicy(t *testing.T) {
	t.Run("timeout is not retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&calls, 1)
			<-ctx.Done()
			return job.StepResult{}, ctx.Err()
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "slow", Action: job.ActionBackup, Timeout: 20 * time.Millisecond,
					RetryPolicy: &job.RetryPolicy{Limit: 3}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if result.Status != job.RunFailed || result.Steps[0].Status != job.StepTimedOut {
			t.Fatalf("timeout result = %+v", result)
		}
		if calls != 1 || result.Steps[0].Attempts != 1 {
			t.Fatalf("timeout attempts = %d/%d, want 1/1", calls, result.Steps[0].Attempts)
		}
	})

	t.Run("retries error then succeeds", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			attempt := atomic.AddInt32(&calls, 1)
			if attempt < 3 {
				return job.StepResult{}, errors.New("temporary")
			}
			return completed(map[string]any{"ok": true})
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "retry", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 2}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if result.Status != job.RunCompleted || result.Steps[0].Attempts != 3 || calls != 3 {
			t.Fatalf("retry result = %+v calls=%d", result, calls)
		}
	})

	t.Run("failed status is retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			if atomic.AddInt32(&calls, 1) == 1 {
				return job.StepResult{Status: job.StepFailed, Error: "failed"}, nil
			}
			return completed(nil)
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "retry", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 1}},
			}},
		})
		if err != nil || result.Status != job.RunCompleted || result.Steps[0].Attempts != 2 {
			t.Fatalf("failed-status retry = %+v, %v", result, err)
		}
	})

	t.Run("external lock is never retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&calls, 1)
			return job.StepResult{}, fmt.Errorf("repository locked: %w", job.ErrExternalLock)
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "locked", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 5}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if calls != 1 || result.Steps[0].Attempts != 1 || result.Status != job.RunFailed {
			t.Fatalf("external lock result = %+v calls=%d", result, calls)
		}
	})

	t.Run("core.ErrExternalLock is never retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&calls, 1)
			return job.StepResult{}, core.ErrExternalLock
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "locked", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 5}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if calls != 1 || result.Steps[0].Attempts != 1 || result.Status != job.RunFailed {
			t.Fatalf("core external lock retried: calls=%d attempts=%d result=%+v", calls, result.Steps[0].Attempts, result)
		}
	})

	t.Run("typed external-lock interface is never retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&calls, 1)
			return job.StepResult{}, typedLockError{}
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "locked", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 5}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if calls != 1 || result.Steps[0].Attempts != 1 {
			t.Fatalf("typed external lock retried: calls=%d attempts=%d", calls, result.Steps[0].Attempts)
		}
	})

	t.Run("canceled is never retried", func(t *testing.T) {
		var calls int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&calls, 1)
			return job.StepResult{Status: job.StepCanceled}, nil
		})
		result, err := job.NewEngine(job.EngineConfig{Runner: runner}).Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "canceled", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{Limit: 3}},
			}},
		})
		if err != nil || calls != 1 || result.Status != job.RunCanceled {
			t.Fatalf("canceled result = %+v calls=%d err=%v", result, calls, err)
		}
	})

	t.Run("exponential backoff uses injected sleeper", func(t *testing.T) {
		var (
			calls  int32
			mu     sync.Mutex
			delays []time.Duration
			runner runnerFunc
		)
		runner = func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			if atomic.AddInt32(&calls, 1) < 3 {
				return job.StepResult{}, errors.New("temporary")
			}
			return completed(nil)
		}
		engine := job.NewEngine(job.EngineConfig{
			Runner: runner,
			Sleep: func(ctx context.Context, delay time.Duration) error {
				mu.Lock()
				delays = append(delays, delay)
				mu.Unlock()
				return nil
			},
		})
		_, err := engine.Run(context.Background(), job.RunRequest{
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "backoff", Action: job.ActionBackup, RetryPolicy: &job.RetryPolicy{
					Limit: 2, IntervalSec: 1, Backoff: job.BackoffExponential,
				}},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if !reflect.DeepEqual(delays, []time.Duration{time.Second, 2 * time.Second}) {
			t.Fatalf("delays = %v, want [1s 2s]", delays)
		}
	})
}

type recordingHooks struct {
	mu       sync.Mutex
	triggers []job.HookTrigger
}

func (h *recordingHooks) Dispatch(ctx context.Context, event job.HookEvent) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.triggers = append(h.triggers, event.Trigger)
	return nil
}

func (h *recordingHooks) snapshot() []job.HookTrigger {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]job.HookTrigger(nil), h.triggers...)
}

func TestHookLifecycle(t *testing.T) {
	tests := []struct {
		name   string
		step   job.Step
		runner runnerFunc
		want   []job.HookTrigger
	}{
		{
			name: "success",
			step: job.Step{ID: "a", Action: job.ActionBackup},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return completed(nil)
			},
			want: []job.HookTrigger{job.HookOnStart, job.HookOnSuccess},
		},
		{
			name: "completed with warnings still counts as success",
			step: job.Step{ID: "a", Action: job.ActionBackup},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return job.StepResult{Status: job.StepCompletedWithWarnings, Warnings: []string{"exit code 3"}}, nil
			},
			want: []job.HookTrigger{job.HookOnStart, job.HookOnSuccess},
		},
		{
			name: "failed",
			step: job.Step{ID: "a", Action: job.ActionBackup},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return job.StepResult{Status: job.StepFailed, Error: "boom"}, nil
			},
			want: []job.HookTrigger{job.HookOnStart, job.HookOnFailure},
		},
		{
			name: "timed out",
			step: job.Step{ID: "a", Action: job.ActionBackup, Timeout: 10 * time.Millisecond},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				<-ctx.Done()
				return job.StepResult{}, ctx.Err()
			},
			want: []job.HookTrigger{job.HookOnStart, job.HookOnFailure},
		},
		{
			name: "canceled does not trigger success",
			step: job.Step{ID: "a", Action: job.ActionBackup},
			runner: func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return job.StepResult{Status: job.StepCanceled}, nil
			},
			want: []job.HookTrigger{job.HookOnStart},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hooks := &recordingHooks{}
			result, err := job.NewEngine(job.EngineConfig{
				Runner: test.runner,
				Hooks:  hooks,
			}).Run(context.Background(), job.RunRequest{
				Mode:       job.ModeGraph,
				Definition: job.Definition{Steps: []job.Step{test.step}},
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if !reflect.DeepEqual(hooks.snapshot(), test.want) {
				t.Fatalf("hooks = %v, want %v; result=%+v", hooks.snapshot(), test.want, result)
			}
		})
	}
}

type recordingState struct {
	mu     sync.Mutex
	events []string
}

func (s *recordingState) record(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *recordingState) StartRun(ctx context.Context, request job.RunRequest) error {
	s.record("start-run")
	return nil
}

func (s *recordingState) StartStep(ctx context.Context, runID string, step job.Step) error {
	s.record("start-step:" + step.ID)
	return nil
}

func (s *recordingState) FinishStep(ctx context.Context, runID string, stepID string, result job.StepResult) error {
	s.record("finish-step:" + stepID + ":" + string(result.Status))
	return nil
}

func (s *recordingState) FinishRun(ctx context.Context, runID string, result job.RunResult) error {
	s.record("finish-run:" + string(result.Status))
	return nil
}

func (s *recordingState) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.events...)
}

func TestStateStoreLifecycle(t *testing.T) {
	state := &recordingState{}
	runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
		return completed(nil)
	})
	result, err := job.NewEngine(job.EngineConfig{Runner: runner, State: state}).Run(context.Background(), job.RunRequest{
		RunID: "state-run",
		Mode:  job.ModeGraph,
		Definition: job.Definition{Steps: []job.Step{
			{ID: "a", Action: job.ActionBackup},
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Status != job.RunCompleted {
		t.Fatalf("status = %q", result.Status)
	}
	want := []string{"start-run", "start-step:a", "finish-step:a:completed", "finish-run:completed"}
	if !reflect.DeepEqual(state.snapshot(), want) {
		t.Fatalf("state events = %v, want %v", state.snapshot(), want)
	}
}

type approvalFunc func(context.Context, job.ApprovalRequest) (job.ApprovalDecision, error)

func (f approvalFunc) AwaitApproval(ctx context.Context, request job.ApprovalRequest) (job.ApprovalDecision, error) {
	return f(ctx, request)
}

func TestApprovalStep(t *testing.T) {
	var runnerCalls int32
	runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
		atomic.AddInt32(&runnerCalls, 1)
		return completed(nil)
	})
	engine := job.NewEngine(job.EngineConfig{
		Runner: runner,
		Approvals: approvalFunc(func(ctx context.Context, request job.ApprovalRequest) (job.ApprovalDecision, error) {
			if request.StepID != "approve" || request.Deadline.IsZero() {
				t.Fatalf("approval request = %+v", request)
			}
			return job.ApprovalApproved, nil
		}),
	})
	result, err := engine.Run(context.Background(), job.RunRequest{
		Mode: job.ModeGraph,
		Definition: job.Definition{Steps: []job.Step{
			{ID: "approve", Action: job.ActionApproval},
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Status != job.RunCompleted || result.Steps[0].Status != job.StepCompleted {
		t.Fatalf("approval result = %+v", result)
	}
	if runnerCalls != 0 {
		t.Fatal("approval action was delegated to the step runner")
	}
}
