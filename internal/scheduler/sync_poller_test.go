package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/store"
)

type pollerFakeStore struct {
	mu    sync.Mutex
	syncs []store.GitSync
	err   error
}

func (f *pollerFakeStore) ListGitSyncs(context.Context) ([]store.GitSync, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]store.GitSync(nil), f.syncs...), nil
}

func (f *pollerFakeStore) set(syncs ...store.GitSync) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs = append([]store.GitSync(nil), syncs...)
}

type pollerFakeEngine struct {
	mu       sync.Mutex
	plans    map[string]int
	applies  map[string]int
	planReq  map[string]gitopssync.PlanRequest
	applyReq map[string]gitopssync.ApplyRequest
	err      error
}

func newPollerFakeEngine() *pollerFakeEngine {
	return &pollerFakeEngine{
		plans:    make(map[string]int),
		applies:  make(map[string]int),
		planReq:  make(map[string]gitopssync.PlanRequest),
		applyReq: make(map[string]gitopssync.ApplyRequest),
	}
}

func (f *pollerFakeEngine) PlanWithRequest(_ context.Context, req gitopssync.PlanRequest) (*gitopssync.SyncPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.plans[req.SyncID]++
	f.planReq[req.SyncID] = req
	if f.err != nil {
		return nil, f.err
	}
	return &gitopssync.SyncPlan{SyncID: req.SyncID, Items: []gitopssync.PlanItem{}}, nil
}

func (f *pollerFakeEngine) Apply(_ context.Context, req gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies[req.SyncID]++
	f.applyReq[req.SyncID] = req
	if f.err != nil {
		return nil, f.err
	}
	return &gitopssync.ApplyResult{Status: store.GitSyncStatusSucceeded}, nil
}

func (f *pollerFakeEngine) snapshot() (plans, applies map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plans = make(map[string]int, len(f.plans))
	for k, v := range f.plans {
		plans[k] = v
	}
	applies = make(map[string]int, len(f.applies))
	for k, v := range f.applies {
		applies[k] = v
	}
	return plans, applies
}

func (f *pollerFakeEngine) requests(syncID string) (gitopssync.PlanRequest, gitopssync.ApplyRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.planReq[syncID], f.applyReq[syncID]
}

func waitForPoller(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestSyncPollerSchedulesReloadsAndStopsCleanly(t *testing.T) {
	ctx := context.Background()
	st := &pollerFakeStore{}
	engine := newPollerFakeEngine()
	unit := 2 * time.Millisecond
	st.set(
		store.GitSync{ID: "sync-a", Name: "a", Enabled: true, PollIntervalSec: 60, AutoApply: false},
		store.GitSync{ID: "sync-b", Name: "b", Enabled: false, PollIntervalSec: 60, AutoApply: true},
		store.GitSync{ID: "sync-c", Name: "c", Enabled: true, PollIntervalSec: 0, AutoApply: true},
		store.GitSync{ID: "sync-d", Name: "d", Enabled: true, PollIntervalSec: 120, AutoApply: true},
	)
	poller, err := NewSyncPoller(st, engine, WithSyncPollerIntervalUnit(unit))
	if err != nil {
		t.Fatalf("NewSyncPoller() error = %v", err)
	}
	if err := poller.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := poller.Start(ctx); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() error = %v, want ErrAlreadyStarted", err)
	}

	poller.mu.Lock()
	if len(poller.entries) != 2 {
		t.Fatalf("registered entries = %d, want 2", len(poller.entries))
	}
	if got := poller.entries["sync-a"].interval; got != 60*unit {
		t.Fatalf("sync-a interval = %v, want %v", got, 60*unit)
	}
	if got := poller.entries["sync-d"].interval; got != 120*unit {
		t.Fatalf("sync-d interval = %v, want %v", got, 120*unit)
	}
	poller.mu.Unlock()

	waitForPoller(t, 3*time.Second, func() bool {
		plans, applies := engine.snapshot()
		return plans["sync-a"] >= 1 && plans["sync-d"] >= 1 && applies["sync-d"] >= 1
	})
	plans, applies := engine.snapshot()
	if plans["sync-b"] != 0 || plans["sync-c"] != 0 {
		t.Fatalf("disabled/zero-interval syncs polled: %v", plans)
	}
	if applies["sync-a"] != 0 {
		t.Fatalf("Plan-only sync auto-applied: %v", applies)
	}
	planReq, _ := engine.requests("sync-a")
	if planReq.Trigger != store.AuditTriggerPoll || planReq.Actor != "scheduler" {
		t.Fatalf("sync-a plan request = %+v", planReq)
	}
	_, applyReqD := engine.requests("sync-d")
	if !applyReqD.AutoApply || applyReqD.Trigger != store.AuditTriggerPoll || applyReqD.Actor != "scheduler" {
		t.Fatalf("sync-d apply request = %+v", applyReqD)
	}

	// Reload disables sync-a and keeps sync-d running; its timer is
	// cancelled/removed cleanly.
	st.set(
		store.GitSync{ID: "sync-a", Name: "a", Enabled: false, PollIntervalSec: 60},
		store.GitSync{ID: "sync-d", Name: "d", Enabled: true, PollIntervalSec: 120, AutoApply: true},
	)
	if err := poller.Reload(ctx); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	poller.mu.Lock()
	if _, ok := poller.entries["sync-a"]; ok {
		poller.mu.Unlock()
		t.Fatal("disabled sync-a remains registered after Reload")
	}
	if _, ok := poller.entries["sync-d"]; !ok {
		poller.mu.Unlock()
		t.Fatal("unchanged sync-d was dropped by Reload")
	}
	poller.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := poller.Stop(stopCtx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if err := poller.Stop(stopCtx); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
	if err := poller.Reload(ctx); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Reload() after Stop error = %v, want ErrNotStarted", err)
	}
	plansAfterStop, appliesAfterStop := engine.snapshot()
	time.Sleep(4 * 60 * unit)
	plansLater, appliesLater := engine.snapshot()
	for id, count := range plansAfterStop {
		if plansLater[id] != count {
			t.Fatalf("poller kept triggering plans after Stop for %s: %d -> %d", id, count, plansLater[id])
		}
	}
	for id, count := range appliesAfterStop {
		if appliesLater[id] != count {
			t.Fatalf("poller kept triggering applies after Stop for %s: %d -> %d", id, count, appliesLater[id])
		}
	}
}

func TestSyncPollerValidationAndErrorLogging(t *testing.T) {
	if _, err := NewSyncPoller(nil, newPollerFakeEngine()); err == nil {
		t.Fatal("NewSyncPoller without store error = nil")
	}
	if _, err := NewSyncPoller(&pollerFakeStore{}, nil); err == nil {
		t.Fatal("NewSyncPoller without engine error = nil")
	}

	st := &pollerFakeStore{}
	engine := newPollerFakeEngine()
	poller, err := NewSyncPoller(st, engine, WithSyncPollerIntervalUnit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	st.err = errors.New("database exploded")
	if err := poller.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "load git syncs") {
		t.Fatalf("Start() error = %v, want wrapped load error", err)
	}
	if err := poller.Reload(context.Background()); err == nil || !strings.Contains(err.Error(), "reload git syncs") {
		t.Fatalf("Reload() error = %v, want wrapped reload error", err)
	}
}

func TestSyncPollerEnforcesMinimumPollInterval(t *testing.T) {
	st := &pollerFakeStore{}
	engine := newPollerFakeEngine()
	poller, err := NewSyncPoller(st, engine, WithSyncPollerIntervalUnit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{0, -1, 1, 30, 59} {
		cfg := &store.GitSync{ID: "sync-short", Enabled: true, PollIntervalSec: seconds}
		if poller.pollable(cfg) {
			t.Fatalf("pollable(PollIntervalSec=%d) = true, want false", seconds)
		}
		if got := poller.intervalFor(seconds); got != 0 {
			t.Fatalf("intervalFor(%d) = %v, want 0", seconds, got)
		}
	}
	valid := &store.GitSync{ID: "sync-valid", Enabled: true, PollIntervalSec: 60}
	if !poller.pollable(valid) {
		t.Fatal("pollable(PollIntervalSec=60) = false, want true")
	}
	if got := poller.intervalFor(60); got != 60*time.Millisecond {
		t.Fatalf("intervalFor(60) = %v, want %v", got, 60*time.Millisecond)
	}

	st.set(
		store.GitSync{ID: "sync-too-fast", Name: "fast", Enabled: true, PollIntervalSec: 30},
		store.GitSync{ID: "sync-valid", Name: "valid", Enabled: true, PollIntervalSec: 60},
	)
	if err := poller.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := poller.Stop(stopCtx); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
	}()
	poller.mu.Lock()
	_, fastRegistered := poller.entries["sync-too-fast"]
	_, validRegistered := poller.entries["sync-valid"]
	poller.mu.Unlock()
	if fastRegistered {
		t.Fatal("sync with 30s poll interval was registered")
	}
	if !validRegistered {
		t.Fatal("sync with 60s poll interval was not registered")
	}
	time.Sleep(10 * time.Millisecond)
	if plans, _ := engine.snapshot(); plans["sync-too-fast"] != 0 {
		t.Fatalf("too-fast sync polled: %v", plans)
	}
}

type blockingPollerEngine struct {
	planStarted  chan context.Context
	applyStarted chan context.Context
	planRelease  chan struct{}
	applyRelease chan struct{}
}

func newBlockingPollerEngine() *blockingPollerEngine {
	return &blockingPollerEngine{
		planStarted:  make(chan context.Context, 1),
		applyStarted: make(chan context.Context, 1),
		planRelease:  make(chan struct{}),
		applyRelease: make(chan struct{}),
	}
}

func (e *blockingPollerEngine) PlanWithRequest(ctx context.Context, req gitopssync.PlanRequest) (*gitopssync.SyncPlan, error) {
	select {
	case e.planStarted <- ctx:
	default:
	}
	<-e.planRelease
	return &gitopssync.SyncPlan{SyncID: req.SyncID, Items: []gitopssync.PlanItem{}}, nil
}

func (e *blockingPollerEngine) Apply(ctx context.Context, req gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
	select {
	case e.applyStarted <- ctx:
	default:
	}
	<-e.applyRelease
	return &gitopssync.ApplyResult{Plan: &gitopssync.SyncPlan{SyncID: req.SyncID}, Status: store.GitSyncStatusSucceeded}, nil
}

func waitForContext(t *testing.T, ch <-chan context.Context) context.Context {
	t.Helper()
	select {
	case ctx := <-ch:
		return ctx
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for engine call")
		return nil
	}
}

func TestSyncPollerPollContextDetachedFromReload(t *testing.T) {
	st := &pollerFakeStore{}
	st.set(store.GitSync{ID: "sync-a", Name: "a", Enabled: true, PollIntervalSec: 60, AutoApply: true})
	engine := newBlockingPollerEngine()
	poller, err := NewSyncPoller(st, engine, WithSyncPollerIntervalUnit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if err := poller.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	planCtx := waitForContext(t, engine.planStarted)
	if _, ok := planCtx.Deadline(); !ok {
		t.Fatal("poll plan context has no per-poll timeout deadline")
	}

	// Reload disables the sync and cancels the scheduling loop while the poll is
	// in flight. The detached per-poll context must remain live.
	st.set(store.GitSync{ID: "sync-a", Name: "a", Enabled: false, PollIntervalSec: 60, AutoApply: true})
	if err := poller.Reload(context.Background()); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := planCtx.Err(); err != nil {
		t.Fatalf("in-flight plan context was canceled by Reload: %v", err)
	}

	close(engine.planRelease)
	applyCtx := waitForContext(t, engine.applyStarted)
	if err := applyCtx.Err(); err != nil {
		t.Fatalf("apply context was canceled after Reload: %v", err)
	}
	if _, ok := applyCtx.Deadline(); !ok {
		t.Fatal("poll apply context has no per-poll timeout deadline")
	}
	close(engine.applyRelease)

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := poller.Stop(stopCtx); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
}

func TestSyncPollerPollContextDetachedFromStop(t *testing.T) {
	st := &pollerFakeStore{}
	st.set(store.GitSync{ID: "sync-a", Name: "a", Enabled: true, PollIntervalSec: 60, AutoApply: true})
	engine := newBlockingPollerEngine()
	poller, err := NewSyncPoller(st, engine, WithSyncPollerIntervalUnit(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if err := poller.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	planCtx := waitForContext(t, engine.planStarted)

	stopDone := make(chan error, 1)
	go func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		stopDone <- poller.Stop(stopCtx)
	}()
	// Stop cancels the loop and waits for the in-flight poll, but the detached
	// poll context must not be canceled directly.
	select {
	case err := <-stopDone:
		t.Fatalf("Stop() returned while plan still in flight: %v", err)
	case <-time.After(15 * time.Millisecond):
	}
	if err := planCtx.Err(); err != nil {
		t.Fatalf("in-flight plan context was canceled by Stop: %v", err)
	}

	close(engine.planRelease)
	applyCtx := waitForContext(t, engine.applyStarted)
	if err := applyCtx.Err(); err != nil {
		t.Fatalf("apply context was canceled by Stop: %v", err)
	}
	close(engine.applyRelease)
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not return after in-flight poll finished")
	}
}

func TestSyncPollerGitOpsOnlyAutoAppliesWhenSyncAutoApplyFalse(t *testing.T) {
	t.Parallel()
	st := &pollerFakeStore{}
	engine := newPollerFakeEngine()
	st.set(
		store.GitSync{ID: "sync-strict", Name: "strict", Enabled: true, PollIntervalSec: 60, AutoApply: false},
	)
	poller, err := NewSyncPoller(st, engine,
		WithSyncPollerIntervalUnit(2*time.Millisecond),
		WithSyncPollerGitOpsOnly(true),
	)
	if err != nil {
		t.Fatalf("NewSyncPoller() error = %v", err)
	}
	if err := poller.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = poller.Stop(context.Background()) }()

	waitForPoller(t, 3*time.Second, func() bool {
		plans, applies := engine.snapshot()
		return plans["sync-strict"] >= 1 && applies["sync-strict"] >= 1
	})
	_, applyReq := engine.requests("sync-strict")
	if !applyReq.AutoApply || applyReq.Trigger != store.AuditTriggerPoll || applyReq.Actor != "scheduler" {
		t.Fatalf("sync-strict apply request = %+v, want AutoApply=true poll scheduler", applyReq)
	}
}

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestSyncPollerDoesNotDuplicateEngineErrorLogsAndContinues(t *testing.T) {
	t.Parallel()
	st := &pollerFakeStore{}
	engine := newPollerFakeEngine()
	engine.err = errors.New("boom")
	st.set(store.GitSync{ID: "sync-err", Name: "err", Enabled: true, PollIntervalSec: 60, AutoApply: true})

	var buf syncLogBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	poller, err := NewSyncPoller(st, engine,
		WithSyncPollerIntervalUnit(2*time.Millisecond),
		WithSyncPollerLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewSyncPoller() error = %v", err)
	}
	if err := poller.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = poller.Stop(context.Background()) }()

	// Poller continues attempting polls even when PlanWithRequest fails.
	waitForPoller(t, 3*time.Second, func() bool {
		plans, _ := engine.snapshot()
		return plans["sync-err"] >= 2
	})
	if logs := buf.String(); strings.Contains(logs, `"level":"ERROR"`) {
		t.Fatalf("sync poller emitted duplicate ERROR log:\n%s", logs)
	}
}
