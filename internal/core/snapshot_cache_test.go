package core

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func testSnapshot(id string, at time.Time) Snapshot {
	return Snapshot{
		ID:       id,
		ShortID:  id,
		Time:     at,
		Paths:    []string{"/data"},
		Tags:     []string{"nightly"},
		Hostname: "host",
		Summary:  &BackupSummary{FilesNew: 1},
	}
}

func TestSnapshotCacheHitAndTTLExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(2*time.Minute, func() time.Time { return now })

	latest := testSnapshot("snap-2", now)
	cache.Set("repo-1", SnapshotCacheEntry{
		Count:  2,
		Latest: &latest,
		Snapshots: []Snapshot{
			latest,
			testSnapshot("snap-1", now.Add(-time.Hour)),
		},
	})

	entry, ok := cache.Get("repo-1")
	if !ok || entry.Count != 2 || entry.Latest == nil || entry.Latest.ID != "snap-2" || len(entry.Snapshots) != 2 {
		t.Fatalf("cache hit = %+v, %v", entry, ok)
	}
	if cache.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", cache.Len())
	}

	// Still fresh just before expiry.
	now = now.Add(119 * time.Second)
	if _, ok := cache.Get("repo-1"); !ok {
		t.Fatal("entry expired before its TTL")
	}
	// Expired at the TTL boundary.
	now = now.Add(time.Second)
	if entry, ok := cache.Get("repo-1"); ok || entry.Count != 0 {
		t.Fatalf("expired Get() = %+v, %v, want miss", entry, ok)
	}
	if cache.Len() != 0 {
		t.Fatalf("Len() after expiry = %d, want 0", cache.Len())
	}
}

func TestSnapshotCacheIsolatesRepositoriesAndCopiesData(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(time.Minute, func() time.Time { return now })
	snap := testSnapshot("snap-1", now)
	cache.Set("repo-1", SnapshotCacheEntry{Count: 1, Latest: &snap, Snapshots: []Snapshot{snap}})

	// Mutating the caller input or returned copy must not affect cached state.
	snap.Paths[0] = "/mutated"
	snap.Summary.FilesNew = 99
	entry, _ := cache.Get("repo-1")
	entry.Snapshots[0].Paths[0] = "/changed-after-get"
	entry.Latest.Summary.FilesNew = 42

	stored, ok := cache.Get("repo-1")
	if !ok || stored.Snapshots[0].Paths[0] != "/data" || stored.SummaryFilesNew() != 1 {
		t.Fatalf("cached data mutated through copies: %+v", stored)
	}
	if _, ok := cache.Get("repo-2"); ok {
		t.Fatal("unexpected cache hit for another repository")
	}

	cache.Invalidate("repo-1")
	if _, ok := cache.Get("repo-1"); ok {
		t.Fatal("Invalidate() did not remove the entry")
	}
	cache.Set("repo-2", SnapshotCacheEntry{Count: 1})
	cache.Clear()
	if cache.Len() != 0 {
		t.Fatalf("Clear() left %d entries", cache.Len())
	}
}

func (e SnapshotCacheEntry) SummaryFilesNew() int64 {
	if len(e.Snapshots) > 0 && e.Snapshots[0].Summary != nil {
		return e.Snapshots[0].Summary.FilesNew
	}
	return -1
}

func TestSnapshotCacheConcurrentAccess(t *testing.T) {
	t.Parallel()
	cache := NewSnapshotCache(time.Minute, time.Now)
	const (
		writers = 8
		readers = 8
		loops   = 200
	)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			repoID := fmt.Sprintf("repo-%d", i%3)
			for j := 0; j < loops; j++ {
				snap := testSnapshot(fmt.Sprintf("snap-%d-%d", i, j), time.Now())
				cache.Set(repoID, SnapshotCacheEntry{Count: j + 1, Latest: &snap, Snapshots: []Snapshot{snap}})
				if j%5 == 0 {
					cache.Delete(repoID)
				}
				_ = cache.Len()
			}
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			repoID := fmt.Sprintf("repo-%d", i%3)
			for j := 0; j < loops; j++ {
				if entry, ok := cache.Get(repoID); ok {
					if entry.Latest != nil {
						_ = entry.Latest.ID
					}
					if len(entry.Snapshots) > 0 {
						_ = entry.Snapshots[0].ID
					}
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestSnapshotCacheGenerationGuardsStaleWrites(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(time.Minute, func() time.Time { return now })

	_, initialVersion, ok := cache.GetWithGeneration("repo-1")
	if ok || initialVersion != (SnapshotCacheVersion{}) {
		t.Fatalf("initial GetWithGeneration = version %+v, ok %v; want zero/false", initialVersion, ok)
	}
	stale := testSnapshot("stale", now)
	if !cache.SetIfUnchanged("repo-1", initialVersion, SnapshotCacheEntry{Count: 1, Latest: &stale, Snapshots: []Snapshot{stale}}) {
		t.Fatal("SetIfUnchanged(initial version) = false, want true")
	}
	_, version, ok := cache.GetWithGeneration("repo-1")
	if !ok || version.Epoch != 0 || version.Generation != 0 || cache.Generation("repo-1") != 0 {
		t.Fatalf("after write: ok=%v version=%+v generation=%d", ok, version, cache.Generation("repo-1"))
	}

	// Invalidation advances the generation and removes the entry.
	cache.Delete("repo-1")
	_, afterDelete, ok := cache.GetWithGeneration("repo-1")
	if ok || afterDelete.Epoch != 0 || afterDelete.Generation != 1 {
		t.Fatalf("after Delete: ok=%v version=%+v, want false/{0 1}", ok, afterDelete)
	}
	if cache.SetIfUnchanged("repo-1", version, SnapshotCacheEntry{Count: 1}) {
		t.Fatal("stale SetIfUnchanged(old generation) succeeded after invalidation")
	}
	if _, ok := cache.Get("repo-1"); ok {
		t.Fatal("stale SetIfUnchanged populated the cache")
	}

	fresh := testSnapshot("fresh", now)
	if !cache.SetIfUnchanged("repo-1", afterDelete, SnapshotCacheEntry{Count: 1, Latest: &fresh, Snapshots: []Snapshot{fresh}}) {
		t.Fatal("SetIfUnchanged(new generation) = false, want true")
	}
	entry, freshVersion, ok := cache.GetWithGeneration("repo-1")
	if !ok || freshVersion != afterDelete || entry.Latest == nil || entry.Latest.ID != "fresh" {
		t.Fatalf("fresh entry = %+v version=%+v ok=%v", entry, freshVersion, ok)
	}
}

func TestSnapshotCacheClearRejectsColdWriteForNeverInvalidatedRepo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(time.Minute, func() time.Time { return now })

	// Capture a cold-miss version for a repository that has never been
	// individually invalidated, then Clear() before the load publishes.
	_, coldVersion, ok := cache.GetWithGeneration("repo-cold")
	if ok || coldVersion != (SnapshotCacheVersion{}) {
		t.Fatalf("initial cold version = %+v, ok %v; want zero/false", coldVersion, ok)
	}
	cache.Clear()
	_, afterClear, ok := cache.GetWithGeneration("repo-cold")
	if ok || afterClear.Epoch != 1 || afterClear.Generation != 0 {
		t.Fatalf("after Clear version = %+v, ok %v; want {Epoch:1 Generation:0}, false", afterClear, ok)
	}

	entry := SnapshotCacheEntry{Count: 1, Snapshots: []Snapshot{testSnapshot("cold", now)}}
	if cache.SetIfUnchanged("repo-cold", coldVersion, entry) {
		t.Fatal("cold SetIfUnchanged succeeded after Clear()")
	}
	if _, ok := cache.Get("repo-cold"); ok {
		t.Fatal("stale cold load populated cache after Clear()")
	}
	if !cache.SetIfUnchanged("repo-cold", afterClear, entry) {
		t.Fatal("SetIfUnchanged with post-Clear version = false, want true")
	}
	if _, ok := cache.Get("repo-cold"); !ok {
		t.Fatal("post-Clear SetIfUnchanged did not populate cache")
	}
}

func TestWave1AImplSnapshotCacheRepositoryIDs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(time.Minute, func() time.Time { return now })
	if ids := cache.RepositoryIDs(); len(ids) != 0 {
		t.Fatalf("empty RepositoryIDs() = %v", ids)
	}
	cache.Set("repo-b", SnapshotCacheEntry{Count: 1})
	cache.Set("repo-a", SnapshotCacheEntry{Count: 1})
	ids := cache.RepositoryIDs()
	if len(ids) != 2 || ids[0] != "repo-a" || ids[1] != "repo-b" {
		t.Fatalf("RepositoryIDs() = %v, want sorted [repo-a repo-b]", ids)
	}
	now = now.Add(2 * time.Minute)
	if ids = cache.RepositoryIDs(); len(ids) != 0 {
		t.Fatalf("expired RepositoryIDs() = %v, want empty", ids)
	}
}
