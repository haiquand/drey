package api

import (
	"errors"
	"net/http"
	"strings"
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

func TestStateSnapshotFailureMarksUnavailableWithoutLeakingPassword(t *testing.T) {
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
		"location": "/srv/restic/lifecycle-moved",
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
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-cache", "/srv/restic/run-cache", "pw")
	backup := env.createBackupViaStore("run-cache-backup", repository, "/data")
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
