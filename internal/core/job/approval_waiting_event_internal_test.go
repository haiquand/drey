package job

import (
	"context"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
)

func drainBusEvents(t *testing.T, sub *core.Subscription) []core.Event {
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

func TestApprovalWaitingEventPublicationIsAtomicWithClaim(t *testing.T) {
	bus := core.NewEventBus()
	defer bus.Close()
	sub := bus.SubscribeRun(context.Background(), "run-atomic", 16)
	defer sub.Close()

	manager := NewApprovalManager(ApprovalManagerConfig{Events: bus})
	request := ApprovalRequest{
		RunID:    "run-atomic",
		StepID:   "approve",
		Deadline: time.Now().Add(time.Hour),
	}
	key := approvalKeyFor(request.RunID, request.StepID)
	entry := newApprovalEntry(request)
	manager.entries[key] = entry

	publishStarted := make(chan struct{})
	releasePublish := make(chan struct{})
	publishDone := make(chan bool, 1)
	go func() {
		publishDone <- entry.publishWaitingIfUndecided(func() {
			manager.publishWaiting(request)
			close(publishStarted)
			<-releasePublish
		})
	}()

	select {
	case <-publishStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("waiting publication did not start")
	}

	// A concurrent claim must block while the predicate check and waiting
	// event publication are in progress; otherwise it could complete first and
	// leave the waiting event ordered after the decision event.
	claimDone := make(chan bool, 1)
	outcome := ApprovalOutcome{Decision: ApprovalApproved, Actor: "alice"}
	go func() {
		claimDone <- entry.claim(outcome)
	}()
	select {
	case claimed := <-claimDone:
		t.Fatalf("claim returned (%v) while waiting event publication was still in progress", claimed)
	case <-time.After(50 * time.Millisecond):
	}

	close(releasePublish)
	if published := <-publishDone; !published {
		t.Fatal("waiting event was not published")
	}
	if claimed := <-claimDone; !claimed {
		t.Fatal("claim failed after waiting event publication completed")
	}

	manager.completeEntry(key, entry, request, outcome)
	types := make([]core.EventType, 0, 2)
	for _, event := range drainBusEvents(t, sub) {
		types = append(types, event.Type)
	}
	if len(types) != 2 || types[0] != core.EventApprovalWaiting || types[1] != core.EventApprovalApproved {
		t.Fatalf("events = %v, want [%s %s]", types, core.EventApprovalWaiting, core.EventApprovalApproved)
	}
}

func TestApprovalWaitingEventSkippedWhenGateAlreadyClaimed(t *testing.T) {
	request := ApprovalRequest{
		RunID:    "run-claimed",
		StepID:   "approve",
		Deadline: time.Now().Add(time.Hour),
	}
	entry := newApprovalEntry(request)
	if !entry.claim(ApprovalOutcome{Decision: ApprovalApproved, Actor: "alice"}) {
		t.Fatal("initial claim failed")
	}
	called := false
	if published := entry.publishWaitingIfUndecided(func() { called = true }); published || called {
		t.Fatalf("publishWaitingIfUndecided() published=%v called=%v, want skipped", published, called)
	}
}
