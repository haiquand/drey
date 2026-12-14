package api

import (
	"context"
	"net/http"
	"sort"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// cachedSnapshots returns the snapshot list for a repository, serving it from
// the in-memory cache when fresh and populating the cache after a restic call.
// The returned slice is sorted newest first.
func (s *Server) cachedSnapshots(ctx context.Context, repository *store.Repository) (core.SnapshotCacheEntry, error) {
	if entry, ok := s.snapshotCache.Get(repository.ID); ok {
		return entry, nil
	}
	password, err := s.store.DecryptRepositoryPassword(repository)
	if err != nil {
		return core.SnapshotCacheEntry{}, apiError(err)
	}
	result, err := s.restic.Snapshots(ctx, core.Repository{
		Location: repository.Location,
		Password: string(password),
	}, core.SnapshotsOptions{})
	if err != nil {
		return core.SnapshotCacheEntry{}, apiResticStatusError(http.StatusBadGateway, err, password)
	}
	snapshots := append([]core.Snapshot(nil), result.Snapshots...)
	if snapshots == nil {
		snapshots = []core.Snapshot{}
	}
	sortSnapshotsNewestFirst(snapshots)
	entry := core.SnapshotCacheEntry{Count: len(snapshots), Snapshots: snapshots}
	if len(snapshots) > 0 {
		latest := snapshots[0]
		entry.Latest = &latest
	}
	s.snapshotCache.Set(repository.ID, entry)
	return entry, nil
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
	}
}
