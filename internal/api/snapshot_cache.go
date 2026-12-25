package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// errSnapshotListingFailed is deliberately generic: a panic in a restic call
// may contain repository passwords or other secrets, so waiters must never see
// the raw panic value.
var errSnapshotListingFailed = errors.New("snapshot listing failed")

type snapshotFlightKey struct {
	repoID  string
	version core.SnapshotCacheVersion
}

type snapshotFlight struct {
	done  chan struct{}
	entry core.SnapshotCacheEntry
	err   error
}

type snapshotFlightGroup struct {
	mu      sync.Mutex
	flights map[snapshotFlightKey]*snapshotFlight
}

func newSnapshotFlightGroup() *snapshotFlightGroup {
	return &snapshotFlightGroup{flights: make(map[snapshotFlightKey]*snapshotFlight)}
}

// cachedSnapshots returns the snapshot list for a repository, serving it from
// the in-memory cache when fresh and populating the cache after a restic call.
// The returned slice is sorted newest first. Cold misses for the same
// repository generation are coalesced so concurrent requests trigger only one
// restic subprocess, and stale loads cannot overwrite an invalidation.
func (s *Server) cachedSnapshots(ctx context.Context, repository *store.Repository) (core.SnapshotCacheEntry, error) {
	entry, version, ok := s.snapshotCache.GetWithGeneration(repository.ID)
	if ok {
		return entry, nil
	}
	return s.loadSnapshotsCoalesced(ctx, repository, version)
}

func (s *Server) loadSnapshotsCoalesced(ctx context.Context, repository *store.Repository, version core.SnapshotCacheVersion) (core.SnapshotCacheEntry, error) {
	group := s.snapshotLoads
	if group == nil {
		entry, eligible, err := s.loadSnapshotsFromRestic(ctx, repository)
		if err == nil && s.snapshotCache.SetIfUnchanged(repository.ID, version, entry) && eligible {
			s.cleanupRunLogsForSnapshots(ctx, repository.ID, entry.Snapshots)
		}
		return entry, err
	}
	key := snapshotFlightKey{repoID: repository.ID, version: version}
	group.mu.Lock()
	if flight, ok := group.flights[key]; ok {
		group.mu.Unlock()
		select {
		case <-flight.done:
			return flight.entry, flight.err
		case <-ctx.Done():
			return core.SnapshotCacheEntry{}, huma.Error503ServiceUnavailable("snapshot request canceled")
		}
	}
	flight := &snapshotFlight{done: make(chan struct{})}
	group.flights[key] = flight
	group.mu.Unlock()

	cleanupFlight := func() {
		group.mu.Lock()
		if group.flights[key] == flight {
			delete(group.flights, key)
		}
		group.mu.Unlock()
		close(flight.done)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			flight.entry = core.SnapshotCacheEntry{}
			flight.err = errSnapshotListingFailed
			cleanupFlight()
			// Re-panic so recoverPanics at the HTTP router boundary still turns
			// the leader request into a 500 response.
			panic(recovered)
		}
		cleanupFlight()
	}()

	entry, eligible, err := s.loadSnapshotsFromRestic(ctx, repository)
	if err == nil {
		// Only publish the result if no invalidation/Clear happened while the
		// restic call was in flight.
		if s.snapshotCache.SetIfUnchanged(repository.ID, version, entry) && eligible {
			// Cleanup only after a direct restic snapshots --json call succeeded
			// with a clean exit and parsed JSON.
			s.cleanupRunLogsForSnapshots(ctx, repository.ID, entry.Snapshots)
		}
	}
	flight.entry, flight.err = entry, err
	return entry, err
}

func statusUpdateSuppressed(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (s *Server) loadSnapshotsFromRestic(ctx context.Context, repository *store.Repository) (core.SnapshotCacheEntry, bool, error) {
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		if !statusUpdateSuppressed(ctx, err) {
			s.recordRepositoryUnreachable(ctx, repository.ID, err.Error())
		}
		return core.SnapshotCacheEntry{}, false, apiError(err)
	}
	target, restSecret, err := BuildResticRepository(s.store, repository, password)
	if err != nil {
		if !statusUpdateSuppressed(ctx, err) {
			s.recordRepositoryUnreachable(ctx, repository.ID, err.Error(), password)
		}
		return core.SnapshotCacheEntry{}, false, apiError(err)
	}
	result, err := s.restic.Snapshots(ctx, target, core.SnapshotsOptions{})
	if err != nil {
		if !statusUpdateSuppressed(ctx, err) {
			s.recordRepositoryUnreachable(ctx, repository.ID, err.Error(), password, restSecret)
		}
		return core.SnapshotCacheEntry{}, false, apiResticStatusError(http.StatusBadGateway, err, password, restSecret)
	}
	if result == nil {
		if !statusUpdateSuppressed(ctx, nil) {
			s.recordRepositoryUnreachable(ctx, repository.ID, "restic snapshots returned no result", password, restSecret)
		}
		return core.SnapshotCacheEntry{}, false, huma.Error502BadGateway("restic snapshots returned no result")
	}
	snapshots := append([]core.Snapshot(nil), result.Snapshots...)
	if snapshots == nil {
		snapshots = []core.Snapshot{}
	}
	sortSnapshotsNewestFirst(snapshots)
	var usedBytes int64
	for i := range snapshots {
		if snapshots[i].Summary != nil && snapshots[i].Summary.TotalBytesProcessed > 0 {
			usedBytes += snapshots[i].Summary.TotalBytesProcessed
		}
	}
	s.recordRepositoryReachable(ctx, repository.ID, len(snapshots), usedBytes, time.Now().UTC())
	entry := core.SnapshotCacheEntry{Count: len(snapshots), Snapshots: snapshots}
	if len(snapshots) > 0 {
		latest := snapshots[0]
		entry.Latest = &latest
	}
	return entry, snapshotsCleanupEligible(result), nil
}

func sortSnapshotsNewestFirst(snapshots []core.Snapshot) {
	sort.SliceStable(snapshots, func(i, j int) bool {
		if snapshots[i].Time.Equal(snapshots[j].Time) {
			return snapshots[i].ID > snapshots[j].ID
		}
		return snapshots[i].Time.After(snapshots[j].Time)
	})
}

func (s *Server) invalidateSnapshots(repoID string) {
	if s.snapshotCache != nil {
		s.snapshotCache.Delete(repoID)
		if s.logger != nil {
			s.logger.Debug("snapshot cache invalidated", "repo_id", repoID)
		}
	}
}
