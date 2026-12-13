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
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestM3WiringManualProcedureRunCompletes(t *testing.T) {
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

	resp := postJSON("/api/v1/procedures", map[string]any{
		"name": "server-wiring", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
	})
	if resp.StatusCode != http.StatusCreated {
		body, _ := httputil.DumpResponse(resp, true)
		resp.Body.Close()
		t.Fatalf("create procedure status = %d: %s", resp.StatusCode, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	resp = postJSON("/api/v1/procedures/"+created.ID+"/run", nil)
	if resp.StatusCode != http.StatusAccepted {
		body, _ := httputil.DumpResponse(resp, true)
		resp.Body.Close()
		t.Fatalf("run procedure status = %d: %s", resp.StatusCode, body)
	}
	var trigger struct {
		ProcedureRunID string `json:"procedure_run_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&trigger)
	resp.Body.Close()
	if trigger.ProcedureRunID == "" {
		t.Fatal("procedure_run_id is empty")
	}

	deadline := time.Now().Add(3 * time.Second)
	var run *store.ProcedureRun
	for time.Now().Before(deadline) {
		run, err = st.GetProcedureRun(ctx, trigger.ProcedureRunID)
		if err != nil {
			t.Fatalf("GetProcedureRun() error = %v", err)
		}
		if run.Status == store.ProcedureRunCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if run == nil || run.Status != store.ProcedureRunCompleted {
		t.Fatalf("procedure run = %+v, want completed", run)
	}
	steps, err := st.ListProcedureStepRuns(ctx, run.ID)
	if err != nil || len(steps) != 1 || steps[0].Status != store.ProcedureStepCompleted {
		t.Fatalf("procedure steps = %+v, %v", steps, err)
	}

	resp, err = http.Get(server.URL + "/api/v1/procedure-runs/" + run.ID)
	if err != nil {
		t.Fatalf("GET procedure run error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get procedure run status = %d", resp.StatusCode)
	}
	var detail struct {
		Status string `json:"status"`
		Steps  []struct {
			Status string `json:"status"`
		} `json:"steps"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatalf("decode procedure run detail: %v", err)
	}
	if detail.Status != "completed" || len(detail.Steps) != 1 || detail.Steps[0].Status != "completed" {
		t.Fatalf("procedure run detail = %+v", detail)
	}
}
