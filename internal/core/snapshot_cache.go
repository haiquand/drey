package core

import (
	"sort"
	"sync"
	"time"
)

// DefaultSnapshotCacheTTL is how long a per-repository snapshot summary stays
// fresh. A short TTL keeps Overview responsive without hiding new snapshots for
// long.
const DefaultSnapshotCacheTTL = 2 * time.Minute

// SnapshotCacheEntry is the cached snapshot state for one repository. Count and
// Latest are the lightweight summary used by overview/state; Snapshots keeps
// the sorted newest-first list so the snapshot listing endpoint can share the
// same cache and avoid another restic subprocess.
type SnapshotCacheEntry struct {
	Count     int
	Latest    *Snapshot
	Snapshots []Snapshot
}

// SnapshotCacheVersion identifies a cache state for a repository. Epoch advances
// on Clear(); Generation advances on per-repository Delete/Invalidate. A loader
// captures this version before calling restic and may only publish its result
// with SetIfUnchanged when both values still match.
type SnapshotCacheVersion struct {
	Epoch      uint64
	Generation uint64
}

type snapshotCacheItem struct {
	entry     SnapshotCacheEntry
	expiresAt time.Time
}

// SnapshotCache is a thread-safe per-repository in-memory cache with a fixed
// TTL. It is intentionally transport-free so both the API server and server
// wiring (job steps) can share one instance.
type SnapshotCache struct {
	mu          sync.RWMutex
	ttl         time.Duration
	now         func() time.Time
	epoch       uint64
	entries     map[string]snapshotCacheItem
	generations map[string]uint64
}

// NewSnapshotCache creates a cache with the given TTL and clock. A non-positive
// TTL falls back to DefaultSnapshotCacheTTL; a nil clock uses time.Now.
func NewSnapshotCache(ttl time.Duration, now func() time.Time) *SnapshotCache {
	if ttl <= 0 {
		ttl = DefaultSnapshotCacheTTL
	}
	if now == nil {
		now = time.Now
	}
	return &SnapshotCache{
		ttl:         ttl,
		now:         now,
		entries:     make(map[string]snapshotCacheItem),
		generations: make(map[string]uint64),
	}
}

// Get returns the cached entry for repoID when it exists and has not expired.
// Returned values are defensive copies, so callers cannot mutate cached state.
func (c *SnapshotCache) Get(repoID string) (SnapshotCacheEntry, bool) {
	entry, _, ok := c.GetWithGeneration(repoID)
	return entry, ok
}

// GetWithGeneration returns the cached entry (when present and unexpired) and
// the repository's current cache version (global epoch + per-repo generation).
// The generation advances on every Delete/Invalidate and is tracked even while
// no entry is cached; the epoch advances on Clear(). An in-flight loader can
// therefore use SetIfUnchanged to avoid overwriting either kind of reset.
func (c *SnapshotCache) GetWithGeneration(repoID string) (SnapshotCacheEntry, SnapshotCacheVersion, bool) {
	if c == nil {
		return SnapshotCacheEntry{}, SnapshotCacheVersion{}, false
	}
	c.mu.RLock()
	item, ok := c.entries[repoID]
	version := SnapshotCacheVersion{Epoch: c.epoch, Generation: c.generations[repoID]}
	expired := ok && !c.now().Before(item.expiresAt)
	c.mu.RUnlock()
	if ok && !expired {
		return cloneSnapshotCacheEntry(item.entry), version, true
	}
	if ok && expired {
		c.mu.Lock()
		if current, exists := c.entries[repoID]; exists && !c.now().Before(current.expiresAt) {
			delete(c.entries, repoID)
		}
		version = SnapshotCacheVersion{Epoch: c.epoch, Generation: c.generations[repoID]}
		c.mu.Unlock()
	}
	return SnapshotCacheEntry{}, version, false
}

// Generation returns the current invalidation generation for repoID.
func (c *SnapshotCache) Generation(repoID string) uint64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generations[repoID]
}

// Set stores entry for repoID with a fresh TTL at the current generation.
func (c *SnapshotCache) Set(repoID string, entry SnapshotCacheEntry) {
	if c == nil || repoID == "" {
		return
	}
	copied := cloneSnapshotCacheEntry(entry)
	now := c.now()
	c.mu.Lock()
	c.entries[repoID] = snapshotCacheItem{copied, now.Add(c.ttl)}
	c.mu.Unlock()
}

// SetIfUnchanged stores entry only when both the global epoch and repoID's
// per-repository generation still match expected. It reports whether the entry
// was written.
func (c *SnapshotCache) SetIfUnchanged(repoID string, expected SnapshotCacheVersion, entry SnapshotCacheEntry) bool {
	if c == nil || repoID == "" {
		return false
	}
	copied := cloneSnapshotCacheEntry(entry)
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != expected.Epoch || c.generations[repoID] != expected.Generation {
		return false
	}
	c.entries[repoID] = snapshotCacheItem{copied, now.Add(c.ttl)}
	return true
}

// Delete evicts one repository entry and advances its generation so any
// in-flight load that started before the invalidation cannot repopulate it.
func (c *SnapshotCache) Delete(repoID string) {
	if c == nil || repoID == "" {
		return
	}
	c.mu.Lock()
	c.generations[repoID]++
	delete(c.entries, repoID)
	c.mu.Unlock()
}

// Invalidate is an explicit alias for Delete for callers describing cache
// invalidation.
func (c *SnapshotCache) Invalidate(repoID string) { c.Delete(repoID) }

// Clear removes every entry and advances the global epoch (as well as every
// observed per-repository generation), so in-flight cold loads for repositories
// that were never individually invalidated also cannot repopulate the cache.
func (c *SnapshotCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.epoch++
	c.entries = make(map[string]snapshotCacheItem)
	for repoID := range c.generations {
		c.generations[repoID]++
	}
	c.mu.Unlock()
}

// RepositoryIDs returns the sorted IDs of repositories with a currently
// non-expired cached entry. It is used by the low-frequency background refresh.
func (c *SnapshotCache) RepositoryIDs() []string {
	if c == nil {
		return []string{}
	}
	now := c.now()
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := make([]string, 0, len(c.entries))
	for repoID, item := range c.entries {
		if now.Before(item.expiresAt) {
			ids = append(ids, repoID)
		}
	}
	sort.Strings(ids)
	return ids
}

// Len returns the number of non-expired entries.
func (c *SnapshotCache) Len() int {
	if c == nil {
		return 0
	}
	now := c.now()
	c.mu.RLock()
	defer c.mu.RUnlock()
	count := 0
	for _, item := range c.entries {
		if now.Before(item.expiresAt) {
			count++
		}
	}
	return count
}

func cloneSnapshotCacheEntry(entry SnapshotCacheEntry) SnapshotCacheEntry {
	out := SnapshotCacheEntry{
		Count:     entry.Count,
		Latest:    cloneSnapshot(entry.Latest),
		Snapshots: cloneSnapshots(entry.Snapshots),
	}
	if out.Count == 0 && len(out.Snapshots) > 0 {
		out.Count = len(out.Snapshots)
	}
	if out.Latest == nil && len(out.Snapshots) > 0 {
		latest := cloneSnapshot(&out.Snapshots[0])
		out.Latest = latest
	}
	return out
}

func cloneSnapshot(snapshot *Snapshot) *Snapshot {
	if snapshot == nil {
		return nil
	}
	copied := *snapshot
	copied.Paths = append([]string(nil), snapshot.Paths...)
	copied.Excludes = append([]string(nil), snapshot.Excludes...)
	copied.Tags = append([]string(nil), snapshot.Tags...)
	if snapshot.Summary != nil {
		summary := *snapshot.Summary
		copied.Summary = &summary
	}
	return &copied
}

func cloneSnapshots(snapshots []Snapshot) []Snapshot {
	if snapshots == nil {
		return nil
	}
	out := make([]Snapshot, len(snapshots))
	for i := range snapshots {
		copied := cloneSnapshot(&snapshots[i])
		out[i] = *copied
	}
	return out
}
