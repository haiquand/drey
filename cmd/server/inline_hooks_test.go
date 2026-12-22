package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/hooks"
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
