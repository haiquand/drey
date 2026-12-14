package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestRecordHookFailurePersistsWarningsWithoutFlippingRun(t *testing.T) {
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
	procedure, err := st.CreateProcedure(ctx, store.CreateProcedureParams{
		Name: "hook-warning", Mode: store.ProcedureModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateProcedure() error = %v", err)
	}
	run, err := st.CreateProcedureRun(ctx, store.CreateProcedureRunParams{
		ProcedureID: &procedure.ID, Trigger: store.ProcedureTriggerManual,
	})
	if err != nil {
		t.Fatalf("CreateProcedureRun() error = %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sink := recordHookFailure(st, bus, logger)
	sub := bus.SubscribeBuffer(context.Background(), 8)
	defer sub.Close()

	at := time.Date(2026, 6, 1, 2, 3, 4, 0, time.UTC)
	sink(hooks.Event{
		Time: at, HookID: "hook-1", HookName: "notify",
		Trigger: hooks.TriggerSuccess, RunID: run.ID, StatusCode: 500,
		Err: errors.New("hooks: hook returned a non-2xx status: HTTP 500"),
	})

	stored, err := st.GetProcedureRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetProcedureRun() error = %v", err)
	}
	if stored.Status != store.ProcedureRunRunning {
		t.Fatalf("procedure run status = %q, want running (hook failure must not flip it)", stored.Status)
	}
	if len(stored.Warnings) != 1 {
		t.Fatalf("warnings = %+v, want 1", stored.Warnings)
	}
	warning := stored.Warnings[0]
	if warning.HookID != "hook-1" || warning.HookName != "notify" ||
		warning.Trigger != "on_success" || warning.StatusCode != 500 ||
		!strings.Contains(warning.Message, "HTTP 500") || !warning.At.Equal(at) {
		t.Fatalf("warning = %+v", warning)
	}

	select {
	case event := <-sub.Events():
		if event.Type != core.EventRunWarning || event.RunID != run.ID ||
			!strings.Contains(event.Message, "HTTP 500") || len(event.Warnings) != 1 {
			t.Fatalf("warning event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for warning event")
	}

	// Successful deliveries and events without a run id never add warnings.
	sink(hooks.Event{RunID: run.ID, HookID: "hook-1", Trigger: hooks.TriggerSuccess})
	sink(hooks.Event{HookID: "hook-1", Trigger: hooks.TriggerSuccess, Err: errors.New("no run")})
	stored, _ = st.GetProcedureRun(ctx, run.ID)
	if len(stored.Warnings) != 1 {
		t.Fatalf("warnings after success/runless events = %+v, want unchanged", stored.Warnings)
	}
}
