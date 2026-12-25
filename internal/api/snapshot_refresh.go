package api

import (
	"context"
	"errors"
	"time"

	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/store"
)

const snapshotRefreshTimeout = 30 * time.Second

// RefreshCachedSnapshots re-lists every repository currently present in the
// snapshot cache exactly once, silently updating the cache and passive health
// status. It is safe to call directly in deterministic tests.
func (s *Server) RefreshCachedSnapshots(ctx context.Context) {
	if s == nil || s.snapshotCache == nil {
		return
	}
	for _, repoID := range s.snapshotCache.RepositoryIDs() {
		if ctx.Err() != nil {
			return
		}
		s.refreshCachedRepository(ctx, repoID)
	}
}

func (s *Server) refreshCachedRepository(ctx context.Context, repoID string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// Do not log the panic value: it may contain repository secrets.
			if s.logger != nil {
				s.logger.Error("silent snapshot refresh panicked", "repo_id", repoID)
			}
		}
	}()
	repository, err := s.store.GetRepository(ctx, repoID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// The repository was removed outside the normal API lifecycle; drop
			// the stale cache entry instead of leaving it until TTL expiry.
			s.snapshotCache.Delete(repoID)
			return
		}
		if s.logger != nil {
			s.logger.Warn("silent snapshot refresh: load repository failed", "repo_id", repoID, "error", err)
		}
		return
	}
	_, version, _ := s.snapshotCache.GetWithGeneration(repoID)
	entry, eligible, err := s.loadSnapshotsFromRestic(ctx, repository)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("silent snapshot refresh failed", "repo_id", repoID, "error", redact.Patterns(err.Error()))
		}
		return
	}
	if s.snapshotCache.SetIfUnchanged(repoID, version, entry) && eligible {
		s.cleanupRunLogsForSnapshots(ctx, repoID, entry.Snapshots)
	}
}

func (s *Server) snapshotRefreshLoop(interval time.Duration) {
	defer s.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.baseCtx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(s.baseCtx, snapshotRefreshTimeout)
			s.RefreshCachedSnapshots(refreshCtx)
			cancel()
		}
	}
}
