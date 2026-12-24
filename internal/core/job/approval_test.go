package job_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
)

type fakeApprovalState struct {
	mu       sync.Mutex
	waiting  []job.ApprovalRequest
	outcomes []job.ApprovalOutcome
}

func (s *fakeApprovalState) MarkWaitingApproval(ctx context.Context, request job.ApprovalRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = append(s.waiting, request)
	return nil
}

func (s *fakeApprovalState) MarkApprovalOutcome(ctx context.Context, request job.ApprovalRequest, outcome job.ApprovalOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = append(s.outcomes, outcome)
	return nil
}

func (s *fakeApprovalState) snapshot() ([]job.ApprovalRequest, []job.ApprovalOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]job.ApprovalRequest(nil), s.waiting...), append([]job.ApprovalOutcome(nil), s.outcomes...)
}

func waitPending(t *testing.T, manager *job.ApprovalManager, runID, stepID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if manager.Pending(runID, stepID) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("approval %s/%s never became pending", runID, stepID)
}

func drainApprovalEvents(t *testing.T, sub *core.Subscription) []core.Event {
	t.Helper()
	var events []core.Event
	for {
		select {
		case event := <-sub.Events():
			events = append(events, event)
		default:
			return events
		}
	}
}

func approvalEventTypes(events []core.Event) []core.EventType {
	types := make([]core.EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

func TestApprovalManagerApproveResumesGate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := core.NewEventBus()
	defer bus.Close()
	sub := bus.SubscribeRun(ctx, "run-approve", 32)
	defer sub.Close()
	state := &fakeApprovalState{}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{Events: bus, State: state})

	await := make(chan struct {
		decision job.ApprovalDecision
		err      error
	}, 1)
	go func() {
		decision, err := manager.AwaitApproval(ctx, job.ApprovalRequest{
			RunID: "run-approve", JobName: "nightly", StepID: "approve",
			Deadline: time.Now().Add(time.Hour),
		})
		await <- struct {
			decision job.ApprovalDecision
			err      error
		}{decision, err}
	}()
	waitPending(t, manager, "run-approve", "approve")

	if err := manager.Approve("run-approve", "approve", "alice"); err != nil {
		t.Fatalf("Approve() error = %v", err)
	}
	result := <-await
	if result.err != nil || result.decision != job.ApprovalApproved {
		t.Fatalf("AwaitApproval() = %q, %v", result.decision, result.err)
	}
	if manager.Pending("run-approve", "approve") {
		t.Fatal("approval still pending after Approve")
	}
	if err := manager.Approve("run-approve", "approve", "bob"); !errors.Is(err, job.ErrApprovalNotPending) {
		t.Fatalf("second Approve() error = %v, want ErrApprovalNotPending", err)
	}
	waiting, outcomes := state.snapshot()
	if len(waiting) != 1 || !waiting[0].Deadline.After(time.Now()) {
		t.Fatalf("waiting state = %+v", waiting)
	}
	if len(outcomes) != 1 || outcomes[0].Decision != job.ApprovalApproved || outcomes[0].Actor != "alice" {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	types := approvalEventTypes(drainApprovalEvents(t, sub))
	want := []core.EventType{core.EventApprovalWaiting, core.EventApprovalApproved}
	if fmt.Sprint(types) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", types, want)
	}
}

type blockingOutcomeApprovalState struct {
	entered  chan struct{}
	release  chan struct{}
	once     sync.Once
	mu       sync.Mutex
	outcomes []job.ApprovalOutcome
}

func (s *blockingOutcomeApprovalState) MarkWaitingApproval(context.Context, job.ApprovalRequest) error {
	return nil
}

func (s *blockingOutcomeApprovalState) MarkApprovalOutcome(_ context.Context, _ job.ApprovalRequest, outcome job.ApprovalOutcome) error {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = append(s.outcomes, outcome)
	return nil
}

func (s *blockingOutcomeApprovalState) snapshot() []job.ApprovalOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]job.ApprovalOutcome(nil), s.outcomes...)
}

func TestApprovalManagerPersistsOutcomeBeforeReleasingWaiter(t *testing.T) {
	state := &blockingOutcomeApprovalState{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
	await := make(chan struct {
		decision job.ApprovalDecision
		err      error
	}, 1)
	go func() {
		decision, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-persist-first", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- struct {
			decision job.ApprovalDecision
			err      error
		}{decision, err}
	}()
	waitPending(t, manager, "run-persist-first", "approve")

	approveErr := make(chan error, 1)
	go func() {
		approveErr <- manager.Approve("run-persist-first", "approve", "alice")
	}()
	select {
	case <-state.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("MarkApprovalOutcome was not called")
	}
	select {
	case result := <-await:
		t.Fatalf("waiter released before outcome persistence completed: %+v", result)
	default:
	}
	if !manager.Pending("run-persist-first", "approve") {
		t.Fatal("gate was removed before outcome persistence completed")
	}

	close(state.release)
	if err := <-approveErr; err != nil {
		t.Fatalf("Approve() error = %v", err)
	}
	select {
	case result := <-await:
		if result.err != nil || result.decision != job.ApprovalApproved {
			t.Fatalf("AwaitApproval() = %q, %v, want approved", result.decision, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AwaitApproval did not return after persistence completed")
	}
	if manager.Pending("run-persist-first", "approve") {
		t.Fatal("approval still pending after Approve completed")
	}
	outcomes := state.snapshot()
	if len(outcomes) != 1 || outcomes[0].Decision != job.ApprovalApproved || outcomes[0].Actor != "alice" {
		t.Fatalf("outcomes = %+v, want one durable approval", outcomes)
	}
}

type flakyApprovalState struct {
	mu       sync.Mutex
	failNext bool
	outcomes []job.ApprovalOutcome
}

func (s *flakyApprovalState) MarkWaitingApproval(context.Context, job.ApprovalRequest) error {
	return nil
}

func (s *flakyApprovalState) MarkApprovalOutcome(_ context.Context, _ job.ApprovalRequest, outcome job.ApprovalOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failNext {
		s.failNext = false
		return errors.New("outcome persistence failed")
	}
	s.outcomes = append(s.outcomes, outcome)
	return nil
}

func (s *flakyApprovalState) snapshot() []job.ApprovalOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]job.ApprovalOutcome(nil), s.outcomes...)
}

func TestApprovalManagerKeepsGatePendingWhenOutcomePersistenceFails(t *testing.T) {
	state := &flakyApprovalState{failNext: true}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
	await := make(chan struct {
		decision job.ApprovalDecision
		err      error
	}, 1)
	go func() {
		decision, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-persist-fail", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- struct {
			decision job.ApprovalDecision
			err      error
		}{decision, err}
	}()
	waitPending(t, manager, "run-persist-fail", "approve")

	if err := manager.Approve("run-persist-fail", "approve", "alice"); err == nil ||
		!strings.Contains(err.Error(), "outcome persistence failed") {
		t.Fatalf("first Approve() error = %v, want persistence failure", err)
	}
	if !manager.Pending("run-persist-fail", "approve") {
		t.Fatal("gate was removed after outcome persistence failed")
	}
	select {
	case result := <-await:
		t.Fatalf("waiter released after persistence failure: %+v", result)
	default:
	}

	if err := manager.Approve("run-persist-fail", "approve", "bob"); err != nil {
		t.Fatalf("retry Approve() error = %v", err)
	}
	select {
	case result := <-await:
		if result.err != nil || result.decision != job.ApprovalApproved {
			t.Fatalf("AwaitApproval() = %q, %v, want approved", result.decision, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AwaitApproval did not return after retry approval")
	}
	outcomes := state.snapshot()
	if len(outcomes) != 1 || outcomes[0].Decision != job.ApprovalApproved || outcomes[0].Actor != "bob" {
		t.Fatalf("outcomes = %+v, want only retry decision", outcomes)
	}
}

func TestApprovalManagerRejectPropagatesReason(t *testing.T) {
	state := &fakeApprovalState{}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
	await := make(chan error, 1)
	go func() {
		_, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-reject", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- err
	}()
	waitPending(t, manager, "run-reject", "approve")
	if err := manager.Reject("run-reject", "approve", "bob", "change freeze"); err != nil {
		t.Fatalf("Reject() error = %v", err)
	}
	err := <-await
	if !errors.Is(err, job.ErrApprovalRejected) || err == nil || !strings.Contains(err.Error(), "change freeze") {
		t.Fatalf("AwaitApproval() error = %v, want rejection with reason", err)
	}
	_, outcomes := state.snapshot()
	if len(outcomes) != 1 || outcomes[0].Decision != job.ApprovalRejected ||
		outcomes[0].Actor != "bob" || outcomes[0].Reason != "change freeze" {
		t.Fatalf("outcomes = %+v", outcomes)
	}
}

func TestApprovalManagerTimeoutAndCancellation(t *testing.T) {
	t.Run("deadline timeout", func(t *testing.T) {
		state := &fakeApprovalState{}
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
		await := make(chan error, 1)
		go func() {
			_, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
				RunID: "run-timeout", StepID: "approve", Deadline: time.Now().Add(20 * time.Millisecond),
			})
			await <- err
		}()
		waitPending(t, manager, "run-timeout", "approve")
		if err := <-await; !errors.Is(err, job.ErrApprovalTimedOut) {
			t.Fatalf("AwaitApproval() error = %v, want ErrApprovalTimedOut", err)
		}
		if err := manager.Approve("run-timeout", "approve", "late"); !errors.Is(err, job.ErrApprovalNotPending) {
			t.Fatalf("late Approve() error = %v, want ErrApprovalNotPending", err)
		}
		_, outcomes := state.snapshot()
		if len(outcomes) != 1 || !outcomes[0].TimedOut {
			t.Fatalf("timeout outcomes = %+v", outcomes)
		}
	})

	t.Run("context cancellation", func(t *testing.T) {
		state := &fakeApprovalState{}
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
		ctx, cancel := context.WithCancel(context.Background())
		await := make(chan error, 1)
		go func() {
			_, err := manager.AwaitApproval(ctx, job.ApprovalRequest{
				RunID: "run-cancel", StepID: "approve", Deadline: time.Now().Add(time.Hour),
			})
			await <- err
		}()
		waitPending(t, manager, "run-cancel", "approve")
		cancel()
		err := <-await
		if !errors.Is(err, job.ErrApprovalCanceled) || !errors.Is(err, context.Canceled) {
			t.Fatalf("AwaitApproval() error = %v, want canceled", err)
		}
		if err := manager.Reject("run-cancel", "approve", "late", "too late"); !errors.Is(err, job.ErrApprovalNotPending) {
			t.Fatalf("late Reject() error = %v, want ErrApprovalNotPending", err)
		}
		_, outcomes := state.snapshot()
		if len(outcomes) != 1 || !outcomes[0].Canceled {
			t.Fatalf("cancel outcomes = %+v", outcomes)
		}
	})
}

func TestApprovalManagerConcurrentDecisionRace(t *testing.T) {
	state := &fakeApprovalState{}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
	await := make(chan struct {
		decision job.ApprovalDecision
		err      error
	}, 1)
	go func() {
		decision, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-race", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- struct {
			decision job.ApprovalDecision
			err      error
		}{decision, err}
	}()
	waitPending(t, manager, "run-race", "approve")

	const contenders = 32
	var (
		wg         sync.WaitGroup
		wins       int32
		notReady   int32
		already    int32
		unexpected int32
	)
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				err = manager.Approve("run-race", "approve", fmt.Sprintf("user-%d", i))
			} else {
				err = manager.Reject("run-race", "approve", fmt.Sprintf("user-%d", i), "nope")
			}
			switch {
			case err == nil:
				atomic.AddInt32(&wins, 1)
			case errors.Is(err, job.ErrApprovalNotPending):
				atomic.AddInt32(&notReady, 1)
			case errors.Is(err, job.ErrApprovalAlreadyDecided):
				atomic.AddInt32(&already, 1)
			default:
				atomic.AddInt32(&unexpected, 1)
			}
		}(i)
	}
	wg.Wait()
	result := <-await
	if result.err != nil && !errors.Is(result.err, job.ErrApprovalRejected) {
		t.Fatalf("AwaitApproval() error = %v", result.err)
	}
	if wins != 1 {
		t.Fatalf("wins = %d, want exactly 1 (not pending=%d already=%d unexpected=%d)",
			wins, notReady, already, unexpected)
	}
	if unexpected != 0 {
		t.Fatalf("unexpected errors = %d", unexpected)
	}
	_, outcomes := state.snapshot()
	if len(outcomes) != 1 {
		t.Fatalf("state outcomes = %d, want exactly 1: %+v", len(outcomes), outcomes)
	}
}

func TestApprovalManagerTimeoutApproveRace(t *testing.T) {
	var approveWG sync.WaitGroup
	for i := 0; i < 20; i++ {
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{})
		await := make(chan error, 1)
		go func() {
			_, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
				RunID: fmt.Sprintf("run-tiny-%d", i), StepID: "approve",
				Deadline: time.Now().Add(2 * time.Millisecond),
			})
			await <- err
		}()
		runID := fmt.Sprintf("run-tiny-%d", i)
		approveWG.Add(1)
		go func() {
			defer approveWG.Done()
			_ = manager.Approve(runID, "approve", "racer")
		}()
		select {
		case err := <-await:
			if err != nil && !errors.Is(err, job.ErrApprovalTimedOut) {
				t.Fatalf("iteration %d AwaitApproval() error = %v", i, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d deadlocked", i)
		}
		approveWG.Wait()
		if manager.PendingCount() != 0 {
			t.Fatalf("iteration %d left %d pending approvals", i, manager.PendingCount())
		}
	}
}

func TestEngineApprovalManagerApproveRejectAndTimeout(t *testing.T) {
	t.Run("approve resumes downstream", func(t *testing.T) {
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{})
		hooks := &recordingHooks{}
		var downstream int32
		runner := runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
			atomic.AddInt32(&downstream, 1)
			return completed(nil)
		})
		engine := job.NewEngine(job.EngineConfig{
			Runner: runner, Approvals: manager, Hooks: hooks,
		})
		done := make(chan *job.RunResult, 1)
		go func() {
			result, _ := engine.Run(context.Background(), job.RunRequest{
				RunID: "run-engine-approve", JobName: "nightly",
				Mode: job.ModeGraph,
				Definition: job.Definition{Steps: []job.Step{
					{ID: "approve", Action: job.ActionApproval},
					{ID: "backup", Action: job.ActionBackup, Depends: []string{"approve"}},
				}},
			})
			done <- result
		}()
		waitPending(t, manager, "run-engine-approve", "approve")
		if err := manager.Approve("run-engine-approve", "approve", "alice"); err != nil {
			t.Fatalf("Approve() error = %v", err)
		}
		result := <-done
		if result.Status != job.RunCompleted || downstream != 1 {
			t.Fatalf("result = %+v downstream=%d", result, downstream)
		}
		if got := hooks.snapshot(); fmt.Sprint(got) != fmt.Sprint([]job.HookTrigger{job.HookOnStart, job.HookOnSuccess}) {
			t.Fatalf("hooks = %v", got)
		}
	})

	t.Run("reject fails and triggers failure hook", func(t *testing.T) {
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{})
		hooks := &recordingHooks{}
		engine := job.NewEngine(job.EngineConfig{
			Runner: runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return completed(nil)
			}),
			Approvals: manager,
			Hooks:     hooks,
		})
		done := make(chan *job.RunResult, 1)
		go func() {
			result, _ := engine.Run(context.Background(), job.RunRequest{
				RunID: "run-engine-reject", JobName: "nightly",
				Mode: job.ModeGraph,
				Definition: job.Definition{Steps: []job.Step{
					{ID: "approve", Action: job.ActionApproval},
				}},
			})
			done <- result
		}()
		waitPending(t, manager, "run-engine-reject", "approve")
		if err := manager.Reject("run-engine-reject", "approve", "bob", "change freeze"); err != nil {
			t.Fatalf("Reject() error = %v", err)
		}
		result := <-done
		if result.Status != job.RunFailed || result.Steps[0].Status != job.StepFailed ||
			!strings.Contains(result.Steps[0].Error, "change freeze") {
			t.Fatalf("reject result = %+v", result)
		}
		if got := hooks.snapshot(); fmt.Sprint(got) != fmt.Sprint([]job.HookTrigger{job.HookOnStart, job.HookOnFailure}) {
			t.Fatalf("hooks = %v, want start+failure", got)
		}
	})

	t.Run("approval timeout is failed with failure hook", func(t *testing.T) {
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{})
		hooks := &recordingHooks{}
		engine := job.NewEngine(job.EngineConfig{
			Runner: runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return completed(nil)
			}),
			Approvals: manager,
			Hooks:     hooks,
		})
		result, err := engine.Run(context.Background(), job.RunRequest{
			RunID: "run-engine-timeout", JobName: "nightly",
			Mode: job.ModeGraph,
			Definition: job.Definition{Steps: []job.Step{
				{ID: "approve", Action: job.ActionApproval, ApprovalTimeout: 25 * time.Millisecond},
			}},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if result.Status != job.RunFailed || result.Steps[0].Status != job.StepTimedOut {
			t.Fatalf("timeout result = %+v", result)
		}
		if got := hooks.snapshot(); fmt.Sprint(got) != fmt.Sprint([]job.HookTrigger{job.HookOnStart, job.HookOnFailure}) {
			t.Fatalf("hooks = %v, want start+failure", got)
		}
		if manager.PendingCount() != 0 {
			t.Fatalf("pending approvals = %d, want 0", manager.PendingCount())
		}
	})

	t.Run("run cancellation cancels approval without success hook", func(t *testing.T) {
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{})
		hooks := &recordingHooks{}
		engine := job.NewEngine(job.EngineConfig{
			Runner: runnerFunc(func(ctx context.Context, invocation job.StepInvocation) (job.StepResult, error) {
				return completed(nil)
			}),
			Approvals: manager,
			Hooks:     hooks,
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan *job.RunResult, 1)
		go func() {
			result, _ := engine.Run(ctx, job.RunRequest{
				RunID: "run-engine-cancel", JobName: "nightly",
				Mode: job.ModeGraph,
				Definition: job.Definition{Steps: []job.Step{
					{ID: "approve", Action: job.ActionApproval},
				}},
			})
			done <- result
		}()
		waitPending(t, manager, "run-engine-cancel", "approve")
		cancel()
		result := <-done
		if result.Status != job.RunCanceled || result.Steps[0].Status != job.StepCanceled {
			t.Fatalf("cancel result = %+v", result)
		}
		if got := hooks.snapshot(); fmt.Sprint(got) != fmt.Sprint([]job.HookTrigger{job.HookOnStart}) {
			t.Fatalf("hooks = %v, want only on_start", got)
		}
	})
}

type blockingApprovalState struct {
	entered  chan struct{}
	release  chan struct{}
	waitErr  error
	mu       sync.Mutex
	waiting  []job.ApprovalRequest
	outcomes []job.ApprovalOutcome
}

func (s *blockingApprovalState) MarkWaitingApproval(_ context.Context, request job.ApprovalRequest) error {
	close(s.entered)
	<-s.release
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waitErr != nil {
		return s.waitErr
	}
	s.waiting = append(s.waiting, request)
	return nil
}

func (s *blockingApprovalState) MarkApprovalOutcome(_ context.Context, _ job.ApprovalRequest, outcome job.ApprovalOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = append(s.outcomes, outcome)
	return nil
}

func TestApprovalManagerEntryExistsBeforeWaitingIsPersisted(t *testing.T) {
	bus := core.NewEventBus()
	defer bus.Close()
	sub := bus.SubscribeRun(context.Background(), "run-before-persist", 16)
	defer sub.Close()
	state := &blockingApprovalState{entered: make(chan struct{}), release: make(chan struct{})}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{Events: bus, State: state})

	await := make(chan struct {
		decision job.ApprovalDecision
		err      error
	}, 1)
	go func() {
		decision, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-before-persist", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- struct {
			decision job.ApprovalDecision
			err      error
		}{decision, err}
	}()

	select {
	case <-state.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("MarkWaitingApproval was not called")
	}
	// The entry must already be visible while the store write is still in
	// flight, otherwise a caller polling waiting_approval can race Approve.
	if !manager.Pending("run-before-persist", "approve") {
		t.Fatal("entry was not registered before MarkWaitingApproval")
	}
	if err := manager.Approve("run-before-persist", "approve", "alice"); err != nil {
		t.Fatalf("Approve() while MarkWaitingApproval is in flight error = %v", err)
	}
	close(state.release)

	result := <-await
	if result.err != nil || result.decision != job.ApprovalApproved {
		t.Fatalf("AwaitApproval() = %q, %v, want approved", result.decision, result.err)
	}
	types := approvalEventTypes(drainApprovalEvents(t, sub))
	if len(types) != 1 || types[0] != core.EventApprovalApproved {
		t.Fatalf("events = %v, want only the approved outcome", types)
	}
}

func TestApprovalManagerCleansUpWhenWaitingPersistenceFails(t *testing.T) {
	waitErr := errors.New("store unavailable")
	state := &blockingApprovalState{
		entered: make(chan struct{}), release: make(chan struct{}), waitErr: waitErr,
	}
	manager := job.NewApprovalManager(job.ApprovalManagerConfig{State: state})
	await := make(chan error, 1)
	go func() {
		_, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
			RunID: "run-wait-fail", StepID: "approve", Deadline: time.Now().Add(time.Hour),
		})
		await <- err
	}()
	select {
	case <-state.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("MarkWaitingApproval was not called")
	}
	close(state.release)
	if err := <-await; !errors.Is(err, waitErr) {
		t.Fatalf("AwaitApproval() error = %v, want %v", err, waitErr)
	}
	if manager.Pending("run-wait-fail", "approve") {
		t.Fatal("entry still registered after MarkWaitingApproval failed")
	}
	if err := manager.Approve("run-wait-fail", "approve", "alice"); !errors.Is(err, job.ErrApprovalNotPending) {
		t.Fatalf("Approve() after persistence failure error = %v, want ErrApprovalNotPending", err)
	}
}

type signalingWaitingState struct {
	waited chan struct{}
	once   sync.Once
}

func (s *signalingWaitingState) MarkWaitingApproval(context.Context, job.ApprovalRequest) error {
	s.once.Do(func() { close(s.waited) })
	return nil
}

func (s *signalingWaitingState) MarkApprovalOutcome(context.Context, job.ApprovalRequest, job.ApprovalOutcome) error {
	return nil
}

// TestApprovalManagerWaitingEventNeverFollowsDecisionEvent stresses a decision
// racing with the waiting-event publication path. The waiting event must either
// be skipped or appear strictly before the approved event, never after it.
func TestApprovalManagerWaitingEventNeverFollowsDecisionEvent(t *testing.T) {
	const iterations = 100
	for i := 0; i < iterations; i++ {
		runID := fmt.Sprintf("run-wait-race-%d", i)
		bus := core.NewEventBus()
		sub := bus.SubscribeRun(context.Background(), runID, 16)
		state := &signalingWaitingState{waited: make(chan struct{})}
		manager := job.NewApprovalManager(job.ApprovalManagerConfig{Events: bus, State: state})

		await := make(chan error, 1)
		go func() {
			decision, err := manager.AwaitApproval(context.Background(), job.ApprovalRequest{
				RunID: runID, StepID: "approve", Deadline: time.Now().Add(time.Hour),
			})
			if err == nil && decision != job.ApprovalApproved {
				err = fmt.Errorf("decision = %q, want approved", decision)
			}
			await <- err
		}()

		approveErr := make(chan error, 1)
		go func() {
			<-state.waited
			approveErr <- manager.Approve(runID, "approve", "alice")
		}()

		if err := <-approveErr; err != nil {
			t.Fatalf("iteration %d Approve() error = %v", i, err)
		}
		if err := <-await; err != nil {
			t.Fatalf("iteration %d AwaitApproval() error = %v", i, err)
		}
		if manager.PendingCount() != 0 {
			t.Fatalf("iteration %d left %d pending approvals", i, manager.PendingCount())
		}
		types := approvalEventTypes(drainApprovalEvents(t, sub))
		switch {
		case len(types) == 1 && types[0] == core.EventApprovalApproved:
		case len(types) == 2 && types[0] == core.EventApprovalWaiting && types[1] == core.EventApprovalApproved:
		default:
			sub.Close()
			bus.Close()
			t.Fatalf("iteration %d events = %v, want [approved] or [waiting approved]", i, types)
		}
		sub.Close()
		bus.Close()
	}
}
