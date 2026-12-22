package scheduler

import (
	"context"
	"errors"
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
