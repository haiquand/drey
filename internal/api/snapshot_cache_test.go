package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func cachedSnapshotsResult() *core.SnapshotsResult {
	return &core.SnapshotsResult{
		CommandResult: core.CommandResult{Operation: core.OperationSnapshots, Status: core.StatusCompleted},
		Snapshots: []core.Snapshot{
			{
				ID:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				ShortID: "bbbbbbbb",
				Time:    time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			},
			{
				ID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				ShortID: "aaaaaaaa",
				Time:    time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			},
		},
	}
}

func TestStateSnapshotCacheHitTTLAndAvailability(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, func() time.Time { return now })
	env := newTestEnv(t, func(cfg *Config) { cfg.SnapshotCache = cache })
	repository := env.createRepositoryViaStore("cache-repo", "/srv/restic/cache", "pw")
	env.restic.snapshotsOut = cachedSnapshotsResult()

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if !body.SnapshotsAvailable || body.Counts.Snapshots != 2 || body.SnapshotCounts[repository.ID] != 2 {
		t.Fatalf("snapshot summary = available:%v counts:%+v per-repo:%+v",
			body.SnapshotsAvailable, body.Counts, body.SnapshotCounts)
	}
	if len(body.SnapshotSummaries) != 1 {
		t.Fatalf("snapshot_summaries = %+v, want 1", body.SnapshotSummaries)
	}
	summary := body.SnapshotSummaries[0]
	if !summary.Available || summary.Count != 2 || summary.Latest == nil ||
		summary.Latest.ID != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ||
		!summary.Latest.IsLatest {
		t.Fatalf("snapshot summary = %+v", summary)
	}
	_, _, snapshots, _ := env.restic.counts()
	if snapshots != 1 {
		t.Fatalf("snapshot calls after state = %d, want 1", snapshots)
	}

	// Second state request and the snapshot listing endpoint both hit the cache.
	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusOK {
		t.Fatalf("second state status = %d", rec.Code)
	}
	list := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("snapshots status = %d: %s", list.Code, list.Body.String())
	}
	var listBody snapshotListResponse
	decodeBody(t, list, &listBody)
	if listBody.Count != 2 || listBody.Snapshots[0].ID != summary.Latest.ID || !listBody.Snapshots[0].IsLatest {
		t.Fatalf("cached snapshot list = %+v", listBody)
	}
	_, _, snapshots, _ = env.restic.counts()
	if snapshots != 1 {
		t.Fatalf("snapshot calls after cache hits = %d, want 1", snapshots)
	}

	// Advancing beyond the 2-minute TTL forces a refresh.
	now = now.Add(core.DefaultSnapshotCacheTTL + time.Second)
	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusOK {
		t.Fatalf("expired state status = %d", rec.Code)
	}
	_, _, snapshots, _ = env.restic.counts()
	if snapshots != 2 {
		t.Fatalf("snapshot calls after TTL expiry = %d, want 2", snapshots)
	}
}

func TestDefaultSnapshotRefreshIntervalShorterThanCacheTTL(t *testing.T) {
	t.Parallel()
	if DefaultSnapshotRefreshInterval <= 0 {
		t.Fatalf("DefaultSnapshotRefreshInterval = %v, want positive", DefaultSnapshotRefreshInterval)
	}
	if DefaultSnapshotRefreshInterval >= core.DefaultSnapshotCacheTTL {
		t.Fatalf("DefaultSnapshotRefreshInterval = %v must be shorter than core.DefaultSnapshotCacheTTL = %v",
			DefaultSnapshotRefreshInterval, core.DefaultSnapshotCacheTTL)
	}
}

func TestRefreshCachedSnapshotsRefreshesBeforeExpiry(t *testing.T) {
	t.Parallel()
	initial := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := initial
	cache := core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, func() time.Time { return now })
	env := newTestEnv(t, func(cfg *Config) { cfg.SnapshotCache = cache })
	repository := env.createRepositoryViaStore("refresh-before-expiry", "/srv/restic/refresh-before-expiry", "pw")
	env.restic.snapshotsOut = &core.SnapshotsResult{Snapshots: []core.Snapshot{{
		ID: "old-snapshot", ShortID: "old", Time: initial,
	}}}

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("prime snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, calls, _ := env.restic.counts()
	if calls != 1 {
		t.Fatalf("primed snapshot calls = %d, want 1", calls)
	}

	// Advance by one default refresh cadence: the entry must still be live and
	// therefore visible to RefreshCachedSnapshots.
	now = now.Add(DefaultSnapshotRefreshInterval)
	if !now.Before(initial.Add(core.DefaultSnapshotCacheTTL)) {
		t.Fatalf("refresh cadence %v reached cache expiry %v", DefaultSnapshotRefreshInterval, core.DefaultSnapshotCacheTTL)
	}
	ids := cache.RepositoryIDs()
	if len(ids) != 1 || ids[0] != repository.ID {
		t.Fatalf("RepositoryIDs() before expiry = %v, want [%s]", ids, repository.ID)
	}

	env.restic.snapshotsOut = &core.SnapshotsResult{Snapshots: []core.Snapshot{{
		ID: "new-snapshot", ShortID: "new", Time: initial.Add(time.Hour),
	}}}
	env.server.RefreshCachedSnapshots(context.Background())
	_, _, calls, _ = env.restic.counts()
	if calls != 2 {
		t.Fatalf("snapshot calls after refresh = %d, want 2", calls)
	}
	entry, ok := cache.Get(repository.ID)
	if !ok || entry.Count != 1 || entry.Latest == nil || entry.Latest.ID != "new-snapshot" {
		t.Fatalf("cache after pre-expiry refresh = %+v, %v", entry, ok)
	}

	// Refresh reset the TTL, so the entry remains available beyond the original
	// expiry window.
	now = initial.Add(core.DefaultSnapshotCacheTTL + time.Second)
	if _, ok := cache.Get(repository.ID); !ok {
		t.Fatal("refreshed cache entry expired at the original TTL deadline")
	}
}

func TestRefreshCachedSnapshotsEvictsDeletedRepository(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repository := env.createRepositoryViaStore("refresh-deleted", "/srv/restic/refresh-deleted", "pw")
	env.restic.snapshotsOut = cachedSnapshotsResult()
	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("prime snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	_, _, callsBefore, _ := env.restic.counts()

	// Delete directly through the store, bypassing API cache invalidation.
	if err := env.store.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, ok := env.server.SnapshotCache().Get(repository.ID); !ok {
		t.Fatal("fixture expected stale cache entry after direct store delete")
	}
	env.server.RefreshCachedSnapshots(ctx)
	if _, ok := env.server.SnapshotCache().Get(repository.ID); ok {
		t.Fatal("refresh left a deleted repository in the cache")
	}
	_, _, callsAfter, _ := env.restic.counts()
	if callsAfter != callsBefore {
		t.Fatalf("snapshot calls for deleted repository = %d, want %d", callsAfter, callsBefore)
	}
}

func TestStateSnapshotFailureMarksUnavailableWithoutLeakingPassword(t *testing.T) {
	t.Parallel()
	const password = "state-snapshot-secret-pw"
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("cache-failure", "/srv/restic/cache-failure", password)
	env.restic.snapshotsErr = errors.New("restic snapshots failed: wrong password " + password)

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), password) {
		t.Fatalf("state leaked repository password: %s", rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.SnapshotsAvailable {
		t.Fatal("snapshots_available = true after restic failure")
	}
	if len(body.SnapshotSummaries) != 1 || body.SnapshotSummaries[0].Available ||
		body.SnapshotSummaries[0].RepoID != repository.ID {
		t.Fatalf("snapshot summaries = %+v", body.SnapshotSummaries)
	}
}

func TestSnapshotCacheInvalidationOnRepositoryLifecycle(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.restic.snapshotsOut = cachedSnapshotsResult()

	createPayload := map[string]any{
		"name": "lifecycle", "type": "local", "location": "/srv/restic/lifecycle",
		"origin": "attach", "password": "p",
	}
	created := env.request(http.MethodPost, "/api/v1/repos", createPayload)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", created.Code, created.Body.String())
	}
	var repository repositoryResponse
	decodeBody(t, created, &repository)
	if _, ok := env.server.SnapshotCache().Get(repository.ID); ok {
		t.Fatal("snapshot cache unexpectedly has an entry right after repository create")
	}

	prime := func() {
		t.Helper()
		rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("prime snapshots status = %d", rec.Code)
		}
	}
	calls := func() int {
		_, _, snapshots, _ := env.restic.counts()
		return snapshots
	}

	prime()
	before := calls()
	if before != 1 {
		t.Fatalf("primed snapshot calls = %d, want 1", before)
	}

	// Repository update invalidates the cache.
	patched := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{
		"name": "lifecycle-renamed",
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d: %s", patched.Code, patched.Body.String())
	}
	prime()
	if got := calls(); got != before+1 {
		t.Fatalf("snapshot calls after repository update = %d, want %d", got, before+1)
	}

	// Repository delete removes the entry.
	deleted := env.request(http.MethodDelete, "/api/v1/repos/"+repository.ID, nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", deleted.Code, deleted.Body.String())
	}
	if _, ok := env.server.SnapshotCache().Get(repository.ID); ok {
		t.Fatal("snapshot cache entry survived repository delete")
	}
}

func TestSnapshotCacheInvalidatedOnBackupRestoreUnlockCompletion(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-cache", "/srv/restic/run-cache", "pw")
	backup := env.createBackupViaStore("run-cache-backup", repository, t.TempDir())
	env.restic.snapshotsOut = cachedSnapshotsResult()

	calls := func() int {
		_, _, snapshots, _ := env.restic.counts()
		return snapshots
	}
	warm := func() int {
		t.Helper()
		rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("warm snapshots status = %d", rec.Code)
		}
		return calls()
	}

	// Backup completion invalidates.
	before := warm()
	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("backup status = %d: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("snapshots after backup status = %d", rec.Code)
	}
	if got := calls(); got != before+1 {
		t.Fatalf("snapshot calls after backup = %d, want %d", got, before+1)
	}

	// Restore completion invalidates.
	before = warm()
	snapshotID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	rec = env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", map[string]any{
		"snapshot_id": snapshotID,
		"target":      t.TempDir(),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore status = %d: %s", rec.Code, rec.Body.String())
	}
	var restoreRun runResponse
	decodeBody(t, rec, &restoreRun)
	env.waitForRunStatus(restoreRun.ID, store.RunStatusCompleted, 5*time.Second)
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("snapshots after restore status = %d", rec.Code)
	}
	if got := calls(); got != before+1 {
		t.Fatalf("snapshot calls after restore = %d, want %d", got, before+1)
	}

	// Unlock invalidates.
	before = warm()
	if rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("unlock status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("snapshots after unlock status = %d", rec.Code)
	}
	if got := calls(); got != before+1 {
		t.Fatalf("snapshot calls after unlock = %d, want %d", got, before+1)
	}
}

func TestSnapshotCacheStaleLoadAfterInvalidationDoesNotPopulate(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("stale-load", "/srv/restic/stale-load", "pw")

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
			return &core.SnapshotsResult{Snapshots: []core.Snapshot{{
				ID: "stale-snapshot", ShortID: "stale",
				Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			}}}, nil
		}
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{
			ID: "fresh-snapshot", ShortID: "fresh",
			Time: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		}}}, nil
	}

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
		env.server.Router().ServeHTTP(rec, req)
		firstDone <- rec
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot load did not start")
	}

	// Invalidate while the old load is still in flight, then release it.
	env.server.invalidateSnapshots(repository.ID)
	close(release)
	select {
	case rec := <-firstDone:
		if rec.Code != http.StatusOK {
			t.Fatalf("in-flight snapshot request status = %d: %s", rec.Code, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight snapshot request did not finish")
	}
	if _, ok := env.server.SnapshotCache().Get(repository.ID); ok {
		t.Fatal("stale in-flight load repopulated the cache after invalidation")
	}

	// The next request must reload fresh data from restic.
	next := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if next.Code != http.StatusOK {
		t.Fatalf("fresh snapshot request status = %d: %s", next.Code, next.Body.String())
	}
	var listBody snapshotListResponse
	decodeBody(t, next, &listBody)
	if listBody.Count != 1 || listBody.Snapshots[0].ID != "fresh-snapshot" {
		t.Fatalf("fresh snapshot list = %+v", listBody)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("snapshot calls = %d, want 2", got)
	}
	entry, ok := env.server.SnapshotCache().Get(repository.ID)
	if !ok || entry.Count != 1 || entry.Latest == nil || entry.Latest.ID != "fresh-snapshot" {
		t.Fatalf("cache after fresh load = %+v, %v", entry, ok)
	}
}

func TestSnapshotCacheCoalescesConcurrentColdMisses(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("coalesce-load", "/srv/restic/coalesce-load", "pw")

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		calls.Add(1)
		startedOnce.Do(func() { close(started) })
		<-release
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{
			ID: "shared-snapshot", ShortID: "shared",
			Time: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		}}}, nil
	}

	const workers = 8
	start := make(chan struct{})
	entered := make(chan struct{}, workers)
	results := make([]*httptest.ResponseRecorder, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			entered <- struct{}{}
			<-start
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
			env.server.Router().ServeHTTP(rec, req)
			results[i] = rec
		}(i)
	}
	for i := 0; i < workers; i++ {
		<-entered
	}
	close(start)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot load did not start")
	}
	// Let the other callers join the single in-flight load.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("snapshot calls = %d, want exactly 1 coalesced load", got)
	}
	for i, rec := range results {
		if rec == nil || rec.Code != http.StatusOK {
			t.Fatalf("worker %d result = %v", i, rec)
		}
		if !strings.Contains(rec.Body.String(), "shared-snapshot") {
			t.Fatalf("worker %d body missing shared snapshot: %s", i, rec.Body.String())
		}
	}
}

func TestSnapshotCacheSingleflightLeaderPanicDoesNotWedgeLaterRequests(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("panic-load", "/srv/restic/panic-load", "pw")

	const panicSecret = "panic-secret-that-must-not-leak"
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
			panic("snapshot panic with " + panicSecret)
		}
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{
			ID: "recovered-snapshot", ShortID: "recovered",
			Time: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		}}}, nil
	}

	type result struct {
		rec  *httptest.ResponseRecorder
		done chan struct{}
	}
	issue := func() *result {
		res := &result{done: make(chan struct{})}
		go func() {
			defer close(res.done)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
			env.server.Router().ServeHTTP(rec, req)
			res.rec = rec
		}()
		return res
	}

	leader := issue()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("leader snapshot load did not start")
	}
	waiter := issue()
	// Give the waiter time to join the in-flight (repoID, generation) flight.
	time.Sleep(100 * time.Millisecond)
	close(release)

	for name, res := range map[string]*result{"leader": leader, "waiter": waiter} {
		select {
		case <-res.done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s request hung after leader panic", name)
		}
		if res.rec == nil || res.rec.Code < 400 {
			t.Fatalf("%s status = %v, want an error response", name, res.rec)
		}
		if strings.Contains(res.rec.Body.String(), panicSecret) {
			t.Fatalf("%s response leaked panic value: %s", name, res.rec.Body.String())
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("snapshot calls during panic = %d, want 1", got)
	}

	// After the panic is cleared, a later request must not hang on a leaked
	// flight; a short deadline makes a wedge fail fast instead of timing out the
	// whole test binary.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil).WithContext(ctx)
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("post-panic request status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "recovered-snapshot") {
		t.Fatalf("post-panic body missing fresh snapshot: %s", rec.Body.String())
	}
}
