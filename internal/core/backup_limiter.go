package core

import (
	"context"
	"sync"
)

// BackupLimiter enforces a dynamic global cap on concurrent backup executions.
// Acquire waits until a slot is available or ctx is canceled; SetLimit takes
// effect immediately without restarting holders.
type BackupLimiter struct {
	mu     sync.Mutex
	limit  int
	active int
	notify chan struct{}
}

// NewBackupLimiter creates a limiter with the given initial limit. A limit
// below 1 is clamped to 1.
func NewBackupLimiter(limit int) *BackupLimiter {
	if limit < 1 {
		limit = 1
	}
	return &BackupLimiter{
		limit:  limit,
		notify: make(chan struct{}),
	}
}

// Limit returns the current configured limit.
func (l *BackupLimiter) Limit() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limit
}

// Active returns the number of currently held slots.
func (l *BackupLimiter) Active() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active
}

// SetLimit updates the concurrency cap at runtime. Existing holders are not
// interrupted; new acquisitions wait until active count falls below the new
// limit.
func (l *BackupLimiter) SetLimit(limit int) {
	if l == nil {
		return
	}
	if limit < 1 {
		limit = 1
	}
	l.mu.Lock()
	l.limit = limit
	l.broadcastLocked()
	l.mu.Unlock()
}

// Acquire reserves a slot, blocking until one is free or ctx is canceled. The
// returned release function is safe to call multiple times.
func (l *BackupLimiter) Acquire(ctx context.Context) (func(), error) {
	if l == nil {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if l.active < l.limit {
			l.active++
			l.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					l.mu.Lock()
					l.active--
					l.broadcastLocked()
					l.mu.Unlock()
				})
			}, nil
		}
		wait := l.notify
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func (l *BackupLimiter) broadcastLocked() {
	close(l.notify)
	l.notify = make(chan struct{})
}
