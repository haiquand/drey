package job

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

type v014CopyResolver struct {
	repos map[string]string
}

func (r *v014CopyResolver) ResolveBackupByName(context.Context, string) (string, error) {
	return "", errors.New("unused")
}
func (r *v014CopyResolver) ResolveHookByName(context.Context, string) (string, error) {
	return "", errors.New("unused")
}
func (r *v014CopyResolver) ResolveRepoByName(_ context.Context, name string) (string, error) {
	if id, ok := r.repos[name]; ok {
		return id, nil
	}
	return "", errors.New("repo not found")
}
func (r *v014CopyResolver) ResolveBackupNameByID(context.Context, string) (string, error) {
	return "", errors.New("unused")
}
func (r *v014CopyResolver) ResolveHookNameByID(context.Context, string) (string, error) {
	return "", errors.New("unused")
}
func (r *v014CopyResolver) ResolveRepoNameByID(_ context.Context, id string) (string, error) {
	for name, repoID := range r.repos {
		if repoID == id {
			return name, nil
		}
	}
	return "", errors.New("repo id not found")
}

func TestCopyActionValidateResolveAndRenderRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := &v014CopyResolver{
		repos: map[string]string{"primary": "repo-1", "cold": "repo-2"},
	}

	rawYAML := `version: 1
name: copy-job
steps:
  - id: copy-cold
    uses: copy
    with:
      from_repo: primary
      to_repo: cold
      tags: [nightly]
      hosts: [nas-01]
      paths: [/data]
      snapshot_ids: [a1b2c3d4]
`
	parsed, err := ParseYAML([]byte(rawYAML))
	if err != nil {
		t.Fatalf("ParseYAML() error = %v", err)
	}
	if parsed.Steps[0].Uses != CopyActionName {
		t.Fatalf("uses = %q, want copy", parsed.Steps[0].Uses)
	}

	spec := CopyActionSpec{}
	resolved, err := spec.ResolveParams(ctx, parsed.Steps[0].With, r)
	if err != nil {
		t.Fatalf("ResolveParams() error = %v", err)
	}
	if resolved.Action != ActionCopy || resolved.Params["from_repo_id"] != "repo-1" || resolved.Params["to_repo_id"] != "repo-2" {
		t.Fatalf("resolved = %+v", resolved)
	}

	renderedWith, err := spec.RenderParams(ctx, resolved, r)
	if err != nil {
		t.Fatalf("RenderParams() error = %v", err)
	}
	if renderedWith["from_repo"] != "primary" || renderedWith["to_repo"] != "cold" {
		t.Fatalf("rendered = %+v", renderedWith)
	}

	// Render round-trip idempotency via FormatYAML.
	formatted, err := FormatYAML([]byte(rawYAML))
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	formatted2, err := FormatYAML(formatted)
	if err != nil {
		t.Fatalf("second FormatYAML() error = %v", err)
	}
	if string(formatted) != string(formatted2) {
		t.Fatalf("FormatYAML not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", formatted, formatted2)
	}

	// Validation errors.
	badCases := []struct {
		name string
		with map[string]any
	}{
		{"missing from_repo", map[string]any{"to_repo": "cold"}},
		{"missing to_repo", map[string]any{"from_repo": "primary"}},
		{"self copy by name", map[string]any{"from_repo": "primary", "to_repo": "primary"}},
		{"self copy by id", map[string]any{"from_repo_id": "repo-1", "to_repo_id": "repo-1"}},
		{"unknown field", map[string]any{"from_repo": "primary", "to_repo": "cold", "extra": true}},
		{"bad tags type", map[string]any{"from_repo": "primary", "to_repo": "cold", "tags": "nightly"}},
		{"blank snapshot_id entry", map[string]any{"from_repo": "primary", "to_repo": "cold", "snapshot_ids": []string{"  "}}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := spec.ValidateParams(tc.with); err == nil {
				t.Fatalf("ValidateParams(%s) = nil, want error", tc.name)
			}
		})
	}
}

func TestContinueOnAlwaysCanceledAliasesAndArrays(t *testing.T) {
	t.Parallel()

	// YAML scalar, alias, and array round-trip.
	raw := `version: 1
name: cold-backup
steps:
  - id: mount
    http:
      url: http://sidecar.local/mount
      method: POST
  - id: copy
    uses: copy
    with:
      from_repo: primary
      to_repo: cold
  - id: unmount
    continue_on: always
    http:
      url: http://sidecar.local/unmount
      method: POST
  - id: notify
    continue_on: [cancelled, failed]
    http:
      url: http://sidecar.local/notify
      method: POST
`
	formatted, err := FormatYAML([]byte(raw))
	if err != nil {
		t.Fatalf("FormatYAML() error = %v", err)
	}
	text := string(formatted)
	if !strings.Contains(text, "continue_on: always") {
		t.Fatalf("formatted YAML missing continue_on: always:\n%s", text)
	}
	if !strings.Contains(text, "continue_on: [canceled, failure]") {
		t.Fatalf("formatted YAML missing normalized sorted array:\n%s", text)
	}

	// JSON Step accepts both single string (with alias) and array.
	var stepSingle, stepArray Step
	if err := json.Unmarshal([]byte(`{"id":"u","action":"http","continue_on":"cancelled"}`), &stepSingle); err != nil {
		t.Fatalf("unmarshal single continue_on error = %v", err)
	}
	if !slices.Equal(stepSingle.ContinueOn, []ContinueCondition{ContinueOnCanceled}) {
		t.Fatalf("single continue_on = %v, want [canceled]", stepSingle.ContinueOn)
	}
	if err := json.Unmarshal([]byte(`{"id":"u","action":"http","continue_on":["failed","cancelled","failure"]}`), &stepArray); err != nil {
		t.Fatalf("unmarshal array continue_on error = %v", err)
	}
	if !slices.Equal(stepArray.ContinueOn, []ContinueCondition{ContinueOnCanceled, ContinueOnFailure}) {
		t.Fatalf("array continue_on = %v, want [canceled failure]", stepArray.ContinueOn)
	}

	// Invalid value rejected with ErrInvalidContinueOn.
	bad := `version: 1
name: bad
steps:
  - id: a
    uses: backup
    continue_on: sometimes
    with:
      backup_name: b
`
	if _, err := ParseYAML([]byte(bad)); !errors.Is(err, ErrInvalidContinueOn) {
		t.Fatalf("ParseYAML(invalid continue_on) error = %v, want ErrInvalidContinueOn", err)
	}
}

func TestEngineContinueOnAlwaysAndCanceledDAG(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		copyStatus     StepStatus
		copyErr        error
		continueOn     []ContinueCondition
		wantUnmountRun bool
	}{
		{"copy failed with always runs unmount", StepFailed, errors.New("boom"), []ContinueCondition{ContinueOnAlways}, true},
		{"copy timed_out with always runs unmount", StepTimedOut, nil, []ContinueCondition{ContinueOnAlways}, true},
		{"copy canceled with always runs unmount", StepCanceled, nil, []ContinueCondition{ContinueOnAlways}, true},
		{"copy interrupted with always runs unmount", StepInterrupted, nil, []ContinueCondition{ContinueOnAlways}, true},
		{"copy skipped with always runs unmount", StepSkipped, nil, []ContinueCondition{ContinueOnAlways}, true},
		{"copy canceled with canceled runs unmount", StepCanceled, nil, []ContinueCondition{ContinueOnCanceled}, true},
		{"copy canceled with [failure, canceled] runs unmount", StepCanceled, nil, []ContinueCondition{ContinueOnFailure, ContinueOnCanceled}, true},
		{"copy failed without continue_on skips unmount", StepFailed, errors.New("boom"), nil, false},
		{"copy canceled with failure only skips unmount", StepCanceled, nil, []ContinueCondition{ContinueOnFailure}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var ran []string
			runner := StepRunnerFunc(func(_ context.Context, inv StepInvocation) (StepResult, error) {
				mu.Lock()
				ran = append(ran, inv.StepID)
				mu.Unlock()
				if inv.StepID == "copy" {
					return StepResult{Status: tc.copyStatus, Error: "copy failed"}, tc.copyErr
				}
				return StepResult{Status: StepCompleted}, nil
			})
			eng := NewEngine(EngineConfig{Runner: runner})
			res, err := eng.Run(context.Background(), RunRequest{
				RunID:   "r-" + tc.name,
				JobName: "cold",
				Mode:    ModeGraph,
				Definition: Definition{
					Steps: []Step{
						{ID: "mount", Action: ActionHTTP, Params: map[string]any{"http": map[string]any{"url": "http://127.0.0.1/mount", "method": "POST"}}},
						{ID: "copy", Action: ActionCopy, Depends: []string{"mount"}, Params: map[string]any{"from_repo_id": "r1", "to_repo_id": "r2"}},
						{ID: "unmount", Action: ActionHTTP, Depends: []string{"copy"}, ContinueOn: tc.continueOn, Params: map[string]any{"http": map[string]any{"url": "http://127.0.0.1/unmount", "method": "POST"}}},
					},
				},
			})
			if err != nil {
				t.Fatalf("Engine.Run() unexpected error = %v", err)
			}
			didUnmount := slices.Contains(ran, "unmount")
			if didUnmount != tc.wantUnmountRun {
				t.Fatalf("unmount executed = %v, want %v (ran=%v, steps=%+v)", didUnmount, tc.wantUnmountRun, ran, res.Steps)
			}
		})
	}
}

type StepRunnerFunc func(ctx context.Context, inv StepInvocation) (StepResult, error)

func (f StepRunnerFunc) RunStep(ctx context.Context, inv StepInvocation) (StepResult, error) {
	return f(ctx, inv)
}

func TestEngineRealCancelRunsContinueOnAlwaysAndCanceled(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		continueOn     []ContinueCondition
		wantUnmountRun bool
	}{
		{"always runs cleanup on real cancel", []ContinueCondition{ContinueOnAlways}, true},
		{"canceled runs cleanup on real cancel", []ContinueCondition{ContinueOnCanceled}, true},
		{"no continue_on skips cleanup on real cancel", nil, false},
		{"failure only skips cleanup on real cancel", []ContinueCondition{ContinueOnFailure}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var (
				mu                  sync.Mutex
				ran                 []string
				unmountCtxActive    bool
				unmountHasDeadline  bool
			)
			runner := StepRunnerFunc(func(stepCtx context.Context, inv StepInvocation) (StepResult, error) {
				mu.Lock()
				ran = append(ran, inv.StepID)
				mu.Unlock()
				switch inv.StepID {
				case "mount":
					return StepResult{Status: StepCompleted}, nil
				case "copy":
					cancel()
					<-stepCtx.Done()
					return StepResult{Status: StepCanceled, Error: "run canceled"}, stepCtx.Err()
				case "unmount":
					_, hasDeadline := stepCtx.Deadline()
					mu.Lock()
					unmountCtxActive = stepCtx.Err() == nil
					unmountHasDeadline = hasDeadline
					mu.Unlock()
					return StepResult{Status: StepCompleted}, nil
				default:
					return StepResult{Status: StepCompleted}, nil
				}
			})

			eng := NewEngine(EngineConfig{Runner: runner})
			res, err := eng.Run(ctx, RunRequest{
				RunID:   "real-cancel-" + tc.name,
				JobName: "cold-cancel",
				Mode:    ModeGraph,
				Definition: Definition{
					Steps: []Step{
						{ID: "mount", Action: ActionHTTP, Params: map[string]any{"http": map[string]any{"url": "http://127.0.0.1/mount", "method": "POST"}}},
						{ID: "copy", Action: ActionCopy, Depends: []string{"mount"}, Params: map[string]any{"from_repo_id": "r1", "to_repo_id": "r2"}},
						{ID: "unmount", Action: ActionHTTP, Depends: []string{"copy"}, ContinueOn: tc.continueOn, Params: map[string]any{"http": map[string]any{"url": "http://127.0.0.1/unmount", "method": "POST"}}},
					},
				},
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("Engine.Run() unexpected error = %v", err)
			}
			if res.Status != RunCanceled {
				t.Fatalf("job status = %s, want canceled (steps=%+v)", res.Status, res.Steps)
			}
			mu.Lock()
			didUnmount := slices.Contains(ran, "unmount")
			active := unmountCtxActive
			deadline := unmountHasDeadline
			mu.Unlock()
			if didUnmount != tc.wantUnmountRun {
				t.Fatalf("unmount executed = %v, want %v (ran=%v)", didUnmount, tc.wantUnmountRun, ran)
			}
			if tc.wantUnmountRun && (!active || !deadline) {
				t.Fatalf("cleanup unmount context invalid: active=%v hasDeadline=%v", active, deadline)
			}
		})
	}
}
