package core

import (
	"context"
	"sort"
	"sync"
)

// RepoLocker serializes operations per repository key inside a process. It is
// intentionally independent of restic so callers can also guard non-restic
// repository work.
type RepoLocker struct {
	mu    sync.Mutex
	locks map[string]*repoLock
}

type repoLock struct {
	token chan struct{}
	refs  int
}

// NewRepoLocker creates an empty locker.
func NewRepoLocker() *RepoLocker {
	return &RepoLocker{locks: make(map[string]*repoLock)}
}

// Acquire takes the lock for key, waiting until it is available or ctx is done.
// On success the returned release function must be called exactly once; it is
// safe to call more than once.
func (l *RepoLocker) Acquire(ctx context.Context, key string) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}

	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[string]*repoLock)
	}
	rl := l.locks[key]
	if rl == nil {
		rl = &repoLock{token: make(chan struct{}, 1)}
		rl.token <- struct{}{}
		l.locks[key] = rl
	}
	rl.refs++
	l.mu.Unlock()

	select {
	case <-ctx.Done():
		l.dropRef(key, rl)
		return nil, ctx.Err()
	case <-rl.token:
		// The context may have been cancelled at the same time the token
		// became available. Give the token back rather than acquiring late.
		if err := ctx.Err(); err != nil {
			rl.token <- struct{}{}
			l.dropRef(key, rl)
			return nil, err
		}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			rl.token <- struct{}{}
			l.dropRef(key, rl)
		})
	}, nil
}

func (l *RepoLocker) dropRef(key string, rl *repoLock) {
	l.mu.Lock()
	rl.refs--
	if rl.refs == 0 {
		delete(l.locks, key)
	}
	l.mu.Unlock()
}

// AcquireMany acquires locks for all supplied keys in deduplicated
// lexicographic order to prevent deadlocks when two operations touch the same
// pair of repositories in opposite directions. If any acquisition fails (for
// example due to context cancellation), every lock already acquired is
// released before returning the error.
func (l *RepoLocker) AcquireMany(ctx context.Context, keys ...string) (func(), error) {
	if len(keys) == 0 {
		return func() {}, nil
	}
	sorted := make([]string, len(keys))
	copy(sorted, keys)
	sort.Strings(sorted)

	unique := make([]string, 0, len(sorted))
	for _, k := range sorted {
		if len(unique) == 0 || unique[len(unique)-1] != k {
			unique = append(unique, k)
		}
	}

	releases := make([]func(), 0, len(unique))
	for _, k := range unique {
		rel, err := l.Acquire(ctx, k)
		if err != nil {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
			return nil, err
		}
		releases = append(releases, rel)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
		})
	}, nil
}
