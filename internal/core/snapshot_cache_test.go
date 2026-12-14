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
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := NewSnapshotCache(time.Minute, func() time.Time { return now })

	if _, gen, ok := cache.GetWithGeneration("repo-1"); ok || gen != 0 {
		t.Fatalf("initial GetWithGeneration = gen %d, ok %v; want 0, false", gen, ok)
	}
	stale := testSnapshot("stale", now)
	if !cache.SetIfUnchanged("repo-1", 0, SnapshotCacheEntry{Count: 1, Latest: &stale, Snapshots: []Snapshot{stale}}) {
		t.Fatal("SetIfUnchanged(gen 0) = false, want true")
	}
	_, gen, ok := cache.GetWithGeneration("repo-1")
	if !ok || gen != 0 || cache.Generation("repo-1") != 0 {
		t.Fatalf("after write: ok=%v gen=%d generation=%d", ok, gen, cache.Generation("repo-1"))
	}

	// Invalidation advances the generation and removes the entry.
	cache.Delete("repo-1")
	if _, gen, ok := cache.GetWithGeneration("repo-1"); ok || gen != 1 {
		t.Fatalf("after Delete: ok=%v gen=%d, want false/1", ok, gen)
	}
	if cache.SetIfUnchanged("repo-1", 0, SnapshotCacheEntry{Count: 1}) {
		t.Fatal("stale SetIfUnchanged(gen 0) succeeded after invalidation")
	}
	if _, ok := cache.Get("repo-1"); ok {
		t.Fatal("stale SetIfUnchanged populated the cache")
	}

	fresh := testSnapshot("fresh", now)
	if !cache.SetIfUnchanged("repo-1", 1, SnapshotCacheEntry{Count: 1, Latest: &fresh, Snapshots: []Snapshot{fresh}}) {
		t.Fatal("SetIfUnchanged(gen 1) = false, want true")
	}
	entry, gen, ok := cache.GetWithGeneration("repo-1")
	if !ok || gen != 1 || entry.Latest == nil || entry.Latest.ID != "fresh" {
		t.Fatalf("fresh entry = %+v gen=%d ok=%v", entry, gen, ok)
	}
}
