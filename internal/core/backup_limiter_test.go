package core

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackupLimiterEnforcesCapQueuesAndReleases(t *testing.T) {
	t.Parallel()
	limiter := NewBackupLimiter(2)
	release1, err := limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release2, err := limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if limiter.Active() != 2 {
		t.Fatalf("active = %d, want 2", limiter.Active())
	}
	waitCtx, cancelWait := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		release3, err := limiter.Acquire(waitCtx)
		if err == nil {
			release3()
		}
		waitDone <- err
	}()
	select {
	case err := <-waitDone:
		t.Fatalf("Acquire succeeded while saturated: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	cancelWait()
	if err := <-waitDone; err == nil {
		t.Fatal("canceled waiter returned nil error")
	}
	if limiter.Active() != 2 {
		t.Fatalf("active after canceled waiter = %d, want 2 (no leak)", limiter.Active())
	}
	release1()
	acquired := make(chan func(), 1)
	go func() {
		release, err := limiter.Acquire(context.Background())
		if err != nil {
			acquired <- nil
			return
		}
		acquired <- release
	}()
	select {
	case release := <-acquired:
		if release == nil {
			t.Fatal("Acquire after release failed")
		}
		release()
	case <-time.After(time.Second):
		t.Fatal("Acquire did not wake after release")
	}
	release2()
	if limiter.Active() != 0 {
		t.Fatalf("active after cleanup = %d, want 0", limiter.Active())
	}
}

func TestBackupLimiterDynamicLimitUpdates(t *testing.T) {
	t.Parallel()
	limiter := NewBackupLimiter(1)
	first, err := limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	limiter.SetLimit(2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	second, err := limiter.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire after limit increase error = %v", err)
	}
	if limiter.Active() != 2 {
		t.Fatalf("active = %d, want 2", limiter.Active())
	}
	limiter.SetLimit(1)
	var maxSeen int32
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			release, err := limiter.Acquire(ctx)
			if err != nil {
				return
			}
			if active := atomic.LoadInt32(&maxSeen); active < 1 {
				atomic.StoreInt32(&maxSeen, 1)
			}
			release()
		}()
	}
	wg.Wait()
	first()
	second()
	if limiter.Active() != 0 {
		t.Fatalf("active after release = %d, want 0", limiter.Active())
	}
}

func TestSanitizeSecretsLongestFirstHandlesOverlap(t *testing.T) {
	t.Parallel()
	short := "hunter2"
	long := "hunter2-and-more-secret"
	// Shorter first would turn the long secret into "***-and-more-secret".
	got := sanitizeSecrets("password long="+long+" short="+short, short, long, short)
	want := "password long=*** short=***"
	if got != want {
		t.Fatalf("sanitizeSecrets() = %q, want %q", got, want)
	}
}
