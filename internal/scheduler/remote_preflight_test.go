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

	"github.com/haiquand/drey/internal/store"
)

type preflightTrigger struct {
	mu       sync.Mutex
	calls    int
	failNext error
}

func (p *preflightTrigger) TriggerBackup(_ context.Context, _ store.Backup) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.failNext != nil {
		err := p.failNext
		p.failNext = nil
		return err
	}
	return nil
}

func (p *preflightTrigger) TriggerJob(context.Context, store.Job) error { return nil }

func TestSchedulerRemoteBackupPreflightFailureLogsAndRetriesNextTick(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fake := newFakeStore()
	fake.setBackups(store.Backup{
		ID: "remote-bk-1", Name: "remote-daily", AgentID: "agent-1",
		Schedule: store.Schedule{
			Enabled:       true,
			CronExpr:      "0 2 * * *",
			Timezone:      "UTC",
			OverlapPolicy: store.ScheduleOverlapSkip,
		},
	})
	trigger := &preflightTrigger{failNext: errors.New(`agent "edge-1" is offline`)}
	sched, err := New(fake, trigger, WithLogger(logger))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sched.Stop(context.Background()) }()

	sched.mu.Lock()
	e := sched.entries["backup:remote-bk-1"]
	sched.mu.Unlock()
	if e == nil {
		t.Fatal("schedule entry missing")
	}

	// First tick fails preflight: error is logged, last_run_at is NOT updated.
	sched.fire(e)
	if !strings.Contains(buf.String(), "scheduler: trigger failed") || !strings.Contains(buf.String(), "offline") {
		t.Fatalf("expected preflight failure log, got:\n%s", buf.String())
	}
	fake.mu.Lock()
	initialUpdates := len(fake.updates)
	fake.mu.Unlock()
	if initialUpdates != 1 {
		// Start persists next_run_at once; the failed launch must not add a last_run_at update.
		t.Fatalf("schedule updates after failed preflight = %d, want 1 (Start only)", initialUpdates)
	}

	// Second tick retries cleanly once preflight passes (overlap_policy=skip does not wedge).
	sched.fire(e)
	trigger.mu.Lock()
	calls := trigger.calls
	trigger.mu.Unlock()
	if calls != 2 {
		t.Fatalf("trigger calls = %d, want 2", calls)
	}
	fake.mu.Lock()
	finalUpdates := len(fake.updates)
	var lastRun *time.Time
	if finalUpdates > 0 {
		lastRun = fake.updates[finalUpdates-1].lastRunAt
	}
	fake.mu.Unlock()
	if finalUpdates != 2 || lastRun == nil {
		t.Fatalf("expected successful second tick to persist last_run_at; updates=%d lastRun=%v", finalUpdates, lastRun)
	}
}
