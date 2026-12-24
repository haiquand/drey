package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepoLockerSerializesSameRepository(t *testing.T) {
	t.Parallel()
	locker := NewRepoLocker()
	ctx := context.Background()

	release1, err := locker.Acquire(ctx, "repo-a")
	if err != nil {
		t.Fatalf("first Acquire() error = %v", err)
	}

	type acquired struct {
		release func()
		err     error
	}
	second := make(chan acquired, 1)
	go func() {
		release, err := locker.Acquire(ctx, "repo-a")
		second <- acquired{release: release, err: err}
	}()

	select {
	case got := <-second:
		if got.release != nil {
			got.release()
		}
		t.Fatal("second Acquire() completed while first lock was held")
	case <-time.After(100 * time.Millisecond):
	}

	release1()
	select {
	case got := <-second:
		if got.err != nil {
			t.Fatalf("second Acquire() error = %v", got.err)
		}
		if got.release == nil {
			t.Fatal("second Acquire() returned nil release")
		}
		got.release()
		got.release() // idempotent
	case <-time.After(2 * time.Second):
		t.Fatal("second Acquire() did not proceed after release")
	}

	release3, err := locker.Acquire(ctx, "repo-a")
	if err != nil {
		t.Fatalf("third Acquire() error = %v", err)
	}
	release3()
}

func TestRepoLockerDifferentRepositoriesDoNotBlock(t *testing.T) {
	t.Parallel()
	locker := NewRepoLocker()
	releaseA, err := locker.Acquire(context.Background(), "repo-a")
	if err != nil {
		t.Fatalf("Acquire(repo-a) error = %v", err)
	}
	defer releaseA()

	releaseB, err := locker.Acquire(context.Background(), "repo-b")
	if err != nil {
		t.Fatalf("Acquire(repo-b) error = %v", err)
	}
	releaseB()
}

func TestRepoLockerContextCancellation(t *testing.T) {
	t.Parallel()
	locker := NewRepoLocker()
	release, err := locker.Acquire(context.Background(), "repo-a")
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}

	waitCtx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		release2, err := locker.Acquire(waitCtx, "repo-a")
		if release2 != nil {
			release2()
		}
		errCh <- err
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Acquire() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled Acquire() did not return")
	}

	release()

	reacquireCtx, reacquireCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer reacquireCancel()
	release3, err := locker.Acquire(reacquireCtx, "repo-a")
	if err != nil {
		t.Fatalf("Acquire() after cancellation error = %v", err)
	}
	release3()
}

func TestRepoLockerConcurrentSameRepository(t *testing.T) {
	t.Parallel()
	locker := NewRepoLocker()
	var active int32
	var maxActive int32
	var wg sync.WaitGroup

	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := locker.Acquire(context.Background(), "repo-a")
			if err != nil {
				t.Errorf("Acquire() error = %v", err)
				return
			}
			defer release()

			current := atomic.AddInt32(&active, 1)
			for {
				previous := atomic.LoadInt32(&maxActive)
				if current <= previous || atomic.CompareAndSwapInt32(&maxActive, previous, current) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			atomic.AddInt32(&active, -1)
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&maxActive); got != 1 {
		t.Fatalf("max concurrent holders = %d, want 1", got)
	}
}
