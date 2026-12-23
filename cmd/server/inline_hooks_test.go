package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

type inlineRequest struct {
	Header http.Header
	Body   string
}

func newInlineHookTestStore(t *testing.T) *store.Store {
	t.Helper()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestInlineJobHookDispatchesThroughSSRFDispatcher(t *testing.T) {
	t.Setenv("DREY_SECRET_INLINE_DELIVERY", "resolved-inline-secret-value")
	requests := make(chan inlineRequest, 4)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- inlineRequest{Header: r.Header.Clone(), Body: string(body)}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	st := newInlineHookTestStore(t)
	dispatcher := hooks.NewDispatcher(st,
		hooks.WithAllowedHosts(hooks.AllowedHostsLoopback),
		hooks.WithTimeout(2*time.Second),
		hooks.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	t.Cleanup(func() { _ = dispatcher.Close() })

	inlineHooks := map[string]any{
		"on_success": []any{
			map[string]any{
				"name": "inline-alert",
				"http": map[string]any{
					"url":           target.URL,
					"method":        "POST",
					"headers":       map[string]any{"Content-Type": "application/json"},
					"body_template": `{"run":"{{run_id}}","status":"{{status}}"}`,
					"secret":        "env://DREY_SECRET_INLINE_DELIVERY",
				},
			},
		},
	}
	if err := job.ValidateHooksMap(inlineHooks); err != nil {
		t.Fatalf("ValidateHooksMap() error = %v", err)
	}
	proc, err := st.CreateJob(context.Background(), store.CreateJobParams{
		Name: "inline-hook-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "plan", "action": "plan"}}},
		Hooks:      inlineHooks,
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter := &jobHookAdapter{st: st, dispatcher: dispatcher, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := adapter.Dispatch(context.Background(), job.HookEvent{
		Trigger: job.HookOnSuccess, RunID: "run-inline", JobName: proc.Name, Status: job.RunCompleted,
	}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	select {
	case got := <-requests:
		if got.Header.Get("Authorization") != "Bearer resolved-inline-secret-value" {
			t.Fatalf("inline hook secret header = %q", got.Header.Get("Authorization"))
		}
		if !strings.Contains(got.Body, "run-inline") || !strings.Contains(got.Body, "completed") {
			t.Fatalf("inline hook body = %q", got.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for inline hook delivery")
	}
	stored, err := st.GetJob(context.Background(), proc.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawHooks := stored.Hooks["on_success"].([]any)
	httpMap := rawHooks[0].(map[string]any)["http"].(map[string]any)
	if httpMap["secret"] != "env://DREY_SECRET_INLINE_DELIVERY" {
		t.Fatalf("stored inline secret = %#v, want env reference only", httpMap["secret"])
	}
	if strings.Contains(httpMap["secret"].(string), "resolved-inline-secret-value") {
		t.Fatal("resolved inline secret persisted")
	}
}

func TestInlineJobHookNamedReferenceStillDispatches(t *testing.T) {
	requests := make(chan inlineRequest, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- inlineRequest{Header: r.Header.Clone(), Body: string(body)}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	st := newInlineHookTestStore(t)
	dispatcher := hooks.NewDispatcher(st,
		hooks.WithAllowedHosts(hooks.AllowedHostsLoopback),
		hooks.WithTimeout(2*time.Second),
		hooks.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	t.Cleanup(func() { _ = dispatcher.Close() })
	hook, err := st.CreateHook(context.Background(), store.CreateHookParams{
		Name: "named-alert", Type: store.HookTypeHTTP,
		Config: map[string]any{"url": target.URL, "method": "POST"}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	proc, err := st.CreateJob(context.Background(), store.CreateJobParams{
		Name: "named-hook-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "plan", "action": "plan"}}},
		Hooks:      map[string]any{"on_failure": []any{hook.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter := &jobHookAdapter{st: st, dispatcher: dispatcher, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := adapter.Dispatch(context.Background(), job.HookEvent{
		Trigger: job.HookOnFailure, RunID: "run-named", JobName: proc.Name, Status: job.RunFailed,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requests:
	case <-time.After(3 * time.Second):
		t.Fatal("named hook reference was not dispatched")
	}
}

func TestJobStepRunnerExecutesInlineHTTPAction(t *testing.T) {
	t.Setenv("DREY_SECRET_INLINE_STEP", "resolved-step-secret")
	requests := make(chan inlineRequest, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- inlineRequest{Header: r.Header.Clone(), Body: string(body)}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	st := newInlineHookTestStore(t)
	dispatcher := hooks.NewDispatcher(st,
		hooks.WithAllowedHosts(hooks.AllowedHostsLoopback),
		hooks.WithTimeout(2*time.Second),
		hooks.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	t.Cleanup(func() { _ = dispatcher.Close() })
	runner := &jobStepRunner{hooks: dispatcher, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	result, err := runner.RunStep(context.Background(), job.StepInvocation{
		RunID:   "run-step",
		JobName: "inline-step-job",
		Action:  job.ActionHTTP,
		StepID:  "notify",
		Params: map[string]any{"http": map[string]any{
			"url":           target.URL,
			"method":        "POST",
			"headers":       map[string]any{"Content-Type": "application/json"},
			"body_template": `{"run":"{{run_id}}"}`,
			"secret":        "env://DREY_SECRET_INLINE_STEP",
		}},
	})
	if err != nil {
		t.Fatalf("RunStep(ActionHTTP) error = %v", err)
	}
	if result.Status != job.StepCompleted {
		t.Fatalf("RunStep(ActionHTTP) status = %q error=%q", result.Status, result.Error)
	}
	if result.Output["status_code"] != http.StatusOK {
		t.Fatalf("RunStep(ActionHTTP) output = %+v", result.Output)
	}
	select {
	case got := <-requests:
		if got.Header.Get("Authorization") != "Bearer resolved-step-secret" {
			t.Fatalf("inline step secret header = %q", got.Header.Get("Authorization"))
		}
		if !strings.Contains(got.Body, "run-step") {
			t.Fatalf("inline step body = %q", got.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inline http step did not deliver request")
	}
}

func TestJobInlineHTTPStepExecutesThroughRealRuntimeAndPersistsHTTPAction(t *testing.T) {
	const resolvedSecret = "resolved-runtime-step-secret"
	t.Setenv("DREY_SECRET_RUNTIME_HTTP", resolvedSecret)
	requests := make(chan inlineRequest, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- inlineRequest{Header: r.Header.Clone(), Body: string(body)}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	st := newInlineHookTestStore(t)
	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator: adapter, Repositories: adapter, HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps, err := newM3DependenciesWithGitOpsSecurity(st, runner, bus, restHandler, "", "", false, logger, nil, nil, "", "", hooks.AllowedHostsLoopback)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = deps.runtime.Close(context.Background())
		_ = deps.scheduler.Stop(context.Background())
		_ = deps.hooks.Close()
		deps.apiServer.Close()
	}()
	server := httptest.NewServer(newMux(deps.apiServer.Router(), restHandler, http.NotFoundHandler()))
	defer server.Close()

	postJSON := func(path string, payload any) *http.Response {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Post(server.URL+path, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatalf("POST %s error = %v", path, err)
		}
		return resp
	}
	createResp := postJSON("/api/v1/jobs", map[string]any{
		"name": "runtime-inline-http-job", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{
				"id": "notify", "action": "http",
				"params": map[string]any{"http": map[string]any{
					"url":           target.URL,
					"method":        "POST",
					"headers":       map[string]any{"Content-Type": "application/json"},
					"body_template": `{"run_id":"{{run_id}}"}`,
					"secret":        "env://DREY_SECRET_RUNTIME_HTTP",
				}},
			},
		}},
	})
	if createResp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(createResp.Body)
		createResp.Body.Close()
		t.Fatalf("create job status = %d: %s", createResp.StatusCode, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createResp.Body.Close()

	runResp := postJSON("/api/v1/jobs/"+created.ID+"/run", nil)
	if runResp.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(runResp.Body)
		runResp.Body.Close()
		t.Fatalf("run job status = %d: %s", runResp.StatusCode, body)
	}
	var trigger struct {
		JobRunID string `json:"job_run_id"`
	}
	if err := json.NewDecoder(runResp.Body).Decode(&trigger); err != nil {
		t.Fatal(err)
	}
	runResp.Body.Close()

	deadline := time.Now().Add(5 * time.Second)
	var jobRun *store.JobRun
	for time.Now().Before(deadline) {
		jobRun, err = st.GetJobRun(context.Background(), trigger.JobRunID)
		if err != nil {
			t.Fatal(err)
		}
		if jobRun.Status.Terminal() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jobRun == nil || jobRun.Status != store.JobRunCompleted {
		t.Fatalf("job run = %+v, want completed", jobRun)
	}
	select {
	case got := <-requests:
		if got.Header.Get("Authorization") != "Bearer "+resolvedSecret {
			t.Fatalf("runtime inline step secret header = %q", got.Header.Get("Authorization"))
		}
		if !strings.Contains(got.Body, trigger.JobRunID) {
			t.Fatalf("runtime inline step body = %q, want run id %q", got.Body, trigger.JobRunID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runtime inline http step never reached target")
	}
	steps, err := st.ListJobStepRuns(context.Background(), jobRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Action != store.JobStepHTTP || steps[0].Status != store.JobStepCompleted {
		t.Fatalf("persisted job steps = %+v, want action=http status=completed", steps)
	}
}

func TestInlineJobHookSecretResolutionFailureRecordsWarningAndCompletesJob(t *testing.T) {
	t.Setenv("DREY_SECRET_MISSING", "")
	ctx := context.Background()
	st := newInlineHookTestStore(t)
	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator: adapter, Repositories: adapter, HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps, err := newM3DependenciesWithGitOpsSecurity(st, runner, bus, restHandler, "", "", false, logger, nil, nil, "", "", hooks.AllowedHostsLoopback)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = deps.runtime.Close(context.Background())
		_ = deps.scheduler.Stop(context.Background())
		_ = deps.hooks.Close()
		deps.apiServer.Close()
	}()

	proc, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "inline-hook-missing-secret", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "plan", "action": "plan"}}},
		Hooks: map[string]any{"on_success": []any{
			map[string]any{
				"name": "missing-secret-alert",
				"http": map[string]any{
					"url":    "https://hooks.example/hook",
					"method": "POST",
					"secret": "env://DREY_SECRET_MISSING",
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobRun, err := st.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &proc.ID, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub := bus.SubscribeRun(ctx, jobRun.ID, 16)
	defer sub.Close()
	if err := deps.runtime.StartJobRun(ctx, jobRun, proc); err != nil {
		t.Fatalf("StartJobRun() error = %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		jobRun, err = st.GetJobRun(ctx, jobRun.ID)
		if err != nil {
			t.Fatal(err)
		}
		if jobRun.Status.Terminal() && len(jobRun.Warnings) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jobRun.Status != store.JobRunCompleted {
		t.Fatalf("job run status = %q error=%q warnings=%+v, want completed", jobRun.Status, jobRun.ErrorMsg, jobRun.Warnings)
	}
	if len(jobRun.Warnings) != 1 {
		t.Fatalf("job run warnings = %+v, want 1", jobRun.Warnings)
	}
	warning := jobRun.Warnings[0]
	if warning.HookID != "inline" || warning.HookName != "missing-secret-alert" ||
		warning.Trigger != "on_success" || !strings.Contains(strings.ToLower(warning.Message), "hook") {
		t.Fatalf("warning = %+v, want inline hook failure", warning)
	}
	if strings.Contains(warning.Message, "DREY_SECRET_MISSING") {
		t.Fatalf("warning leaked secret reference or value: %q", warning.Message)
	}

	deadline = time.Now().Add(2 * time.Second)
	for {
		select {
		case event := <-sub.Events():
			if event.Type != core.EventRunWarning || event.RunID != jobRun.ID {
				continue
			}
			if !strings.Contains(strings.ToLower(event.Message), "hook") || len(event.Warnings) != 1 {
				t.Fatalf("warning event = %+v", event)
			}
			if strings.Contains(event.Message, "DREY_SECRET_MISSING") {
				t.Fatalf("warning event leaked secret reference or value: %q", event.Message)
			}
			return
		case <-time.After(time.Until(deadline)):
			t.Fatal("timed out waiting for hook warning event")
		}
	}
}
