package core

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func receiveEvent(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed unexpectedly")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func TestEventBusPublishSubscribe(t *testing.T) {
	t.Parallel()
	bus := NewEventBus()
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sub := bus.Subscribe(ctx)
	defer sub.Close()

	bus.Publish(Event{Type: EventRunStarted, RunID: "run-1"})
	bus.Publish(Event{Type: EventRunCompleted, RunID: "run-1", Status: StatusCompleted})

	first := receiveEvent(t, sub.Events())
	if first.Type != EventRunStarted || first.RunID != "run-1" {
		t.Fatalf("first event = %+v", first)
	}
	if first.Time.IsZero() || first.Sequence != 1 {
		t.Fatalf("first event metadata = %+v", first)
	}
	second := receiveEvent(t, sub.Events())
	if second.Type != EventRunCompleted || second.Status != StatusCompleted {
		t.Fatalf("second event = %+v", second)
	}
	if second.Sequence != 2 {
		t.Fatalf("second sequence = %d, want 2", second.Sequence)
	}
}

func TestEventBusSubscribeRunFilters(t *testing.T) {
	t.Parallel()
	bus := NewEventBus()
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	all := bus.Subscribe(ctx)
	defer all.Close()
	run1 := bus.SubscribeRun(ctx, "run-1", 8)
	defer run1.Close()

	bus.Publish(Event{Type: EventRunStarted, RunID: "run-1"})
	bus.Publish(Event{Type: EventRunStarted, RunID: "run-2"})

	if ev := receiveEvent(t, all.Events()); ev.RunID != "run-1" {
		t.Fatalf("all first run = %q", ev.RunID)
	}
	if ev := receiveEvent(t, all.Events()); ev.RunID != "run-2" {
		t.Fatalf("all second run = %q", ev.RunID)
	}
	if ev := receiveEvent(t, run1.Events()); ev.RunID != "run-1" {
		t.Fatalf("filtered run = %q, want run-1", ev.RunID)
	}
	select {
	case ev := <-run1.Events():
		t.Fatalf("filtered subscription received unrelated event: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestEventBusContextCancellationClosesSubscription(t *testing.T) {
	t.Parallel()
	bus := NewEventBus()
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	sub := bus.Subscribe(ctx)

	bus.Publish(Event{Type: EventRunStarted, RunID: "run-1"})
	receiveEvent(t, sub.Events())
	cancel()

	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-sub.Events():
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("subscription was not closed after context cancellation")
		}
	}
}

func TestEventBusSlowSubscriberDropsOldest(t *testing.T) {
	t.Parallel()
	bus := NewEventBus()
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sub := bus.SubscribeBuffer(ctx, 1)
	defer sub.Close()

	for i := 1; i <= 5; i++ {
		bus.Publish(Event{Type: EventRunStarted, RunID: fmt.Sprintf("run-%d", i)})
	}

	ev := receiveEvent(t, sub.Events())
	if ev.RunID != "run-5" || ev.Sequence != 5 {
		t.Fatalf("latest event = %+v, want run-5 sequence 5", ev)
	}
	select {
	case extra := <-sub.Events():
		t.Fatalf("unexpected extra event: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestEventBusCloseIsIdempotentAndClosesSubscriptions(t *testing.T) {
	t.Parallel()
	bus := NewEventBus()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := bus.Subscribe(ctx)

	bus.Publish(Event{Type: EventRunStarted, RunID: "run-1"})
	receiveEvent(t, sub.Events())

	bus.Close()
	bus.Close()

	select {
	case _, ok := <-sub.Events():
		if ok {
			t.Fatal("subscription channel remained open after bus close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription channel was not closed")
	}

	bus.Publish(Event{Type: EventRunStarted, RunID: "run-2"})
	late := bus.Subscribe(ctx)
	if _, ok := <-late.Events(); ok {
		t.Fatal("late subscription channel should already be closed")
	}
	late.Close()
}
