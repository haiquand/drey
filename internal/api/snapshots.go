package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// snapshotResponse is a restic snapshot plus API-only presentation metadata.
type snapshotResponse struct {
	core.Snapshot
	IsLatest bool `json:"is_latest"`
}

type snapshotListResponse struct {
	Snapshots []snapshotResponse `json:"snapshots"`
	Count     int                `json:"count"`
}

// crossRepoSnapshotItem is one snapshot in the cross-repository listing.
type crossRepoSnapshotItem struct {
	ID               string    `json:"id"`
	ShortID          string    `json:"short_id"`
	RepoID           string    `json:"repo_id"`
	RepoName         string    `json:"repo_name"`
	BackupID         string    `json:"backup_id"`
	BackupName       string    `json:"backup_name"`
	SourceName       string    `json:"source_name"`
	RetentionSummary string    `json:"retention_summary"`
	RunID            string    `json:"run_id"`
	Origin           string    `json:"origin"`
	Tags             []string  `json:"tags"`
	Time             time.Time `json:"time"`
	Files            int64     `json:"files"`
	SizeBytes        int64     `json:"size_bytes"`
	Added            int64     `json:"added"`
	Modified         int64     `json:"modified"`
	Deleted          int64     `json:"deleted"`
}

type offlineRepoResponse struct {
	RepoID   string `json:"repo_id"`
	RepoName string `json:"repo_name"`
	Error    string `json:"error"`
}

type allSnapshotsResponse struct {
	Items        []crossRepoSnapshotItem `json:"items"`
	Total        int                     `json:"total"`
	Page         int                     `json:"page"`
	Limit        int                     `json:"limit"`
	OfflineRepos []offlineRepoResponse   `json:"offline_repos"`
}

type allSnapshotsOutput struct{ Body allSnapshotsResponse }

type allSnapshotsInput struct {
	RepoID   string `query:"repo_id" doc:"Filter by repository id"`
	BackupID string `query:"backup_id" doc:"Filter by linked backup id"`
	Page     string `query:"page" doc:"Page number (default 1, minimum 1)"`
	Limit    string `query:"limit" doc:"Page size (default 20, 1-100)"`
}

const (
	defaultSnapshotListPage  = 1
	defaultSnapshotListLimit = 20
	maxSnapshotListLimit     = 100
)

type snapshotRunKey struct {
	repoID     string
	snapshotID string
}

func parseSnapshotPage(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultSnapshotListPage, nil
	}
	page, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("page must be an integer")
	}
	if page < 1 {
		return 0, fmt.Errorf("page must be at least 1")
	}
	return page, nil
}

func parseSnapshotLimit(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultSnapshotListLimit, nil
	}
	limit, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}
	if limit < 1 || limit > maxSnapshotListLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxSnapshotListLimit)
	}
	return limit, nil
}

func (s *Server) registerAllSnapshotsOperation(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAllSnapshots",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/snapshots",
		Summary:     "List snapshots across repositories (with linked backup/run metadata)",
		Tags:        []string{"snapshots"},
	}, s.listAllSnapshots)
}

func (s *Server) listAllSnapshots(ctx context.Context, in *allSnapshotsInput) (*allSnapshotsOutput, error) {
	page, err := parseSnapshotPage(in.Page)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	limit, err := parseSnapshotLimit(in.Limit)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if int64(page-1) > math.MaxInt64/int64(limit) {
		return nil, huma.Error400BadRequest("page is out of range")
	}
	repoID := strings.TrimSpace(in.RepoID)
	backupFilter := strings.TrimSpace(in.BackupID)

	if backupFilter != "" {
		if _, err := s.store.GetBackup(ctx, backupFilter); err != nil {
			return nil, apiError(err)
		}
	}
	var targetRepos []store.Repository
	if repoID != "" {
		repository, err := s.store.GetRepository(ctx, repoID)
		if err != nil {
			return nil, apiError(err)
		}
		targetRepos = []store.Repository{*repository}
	} else {
		repositories, err := s.store.ListRepositories(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		targetRepos = repositories
	}

	runs, err := s.store.ListSnapshotRuns(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	backups, err := s.store.ListBackups(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	backupsByID := make(map[string]*store.Backup, len(backups))
	for i := range backups {
		backupsByID[backups[i].ID] = &backups[i]
	}
	sourcesByID := make(map[string]*store.Source, len(sources))
	for i := range sources {
		sourcesByID[sources[i].ID] = &sources[i]
	}
	// ListSnapshotRuns is ordered newest-first (started_at DESC, id DESC), so
	// the first run seen for a (repo, snapshot) pair wins.
	runsBySnapshot := make(map[snapshotRunKey]*store.Run, len(runs))
	for i := range runs {
		run := &runs[i]
		key := snapshotRunKey{repoID: run.RepoID, snapshotID: strings.TrimSpace(run.SnapshotID)}
		if _, exists := runsBySnapshot[key]; !exists {
			runsBySnapshot[key] = run
		}
	}

	items := make([]crossRepoSnapshotItem, 0)
	offline := make([]offlineRepoResponse, 0)
	for i := range targetRepos {
		repository := &targetRepos[i]
		entry, loadErr := s.cachedSnapshotsSafe(ctx, repository)
		if loadErr != nil {
			offline = append(offline, offlineRepoResponse{
				RepoID:   repository.ID,
				RepoName: repository.Name,
				Error:    loadErr.Error(),
			})
			continue
		}
		for j := range entry.Snapshots {
			snapshot := &entry.Snapshots[j]
			item := crossRepoSnapshotItem{
				ID:       snapshot.ID,
				ShortID:  snapshot.ShortID,
				RepoID:   repository.ID,
				RepoName: repository.Name,
				Origin:   "external",
				Tags:     append([]string{}, snapshot.Tags...),
				Time:     snapshot.Time,
			}
			if item.Tags == nil {
				item.Tags = []string{}
			}
			if snapshot.Summary != nil {
				item.Files = snapshot.Summary.TotalFilesProcessed
				item.SizeBytes = snapshot.Summary.TotalBytesProcessed
				item.Added = snapshot.Summary.FilesNew
				item.Modified = snapshot.Summary.FilesChanged
				item.Deleted = 0
			}
			if run, ok := runsBySnapshot[snapshotRunKey{repoID: repository.ID, snapshotID: snapshot.ID}]; ok {
				item.Origin = "drey"
				item.RunID = run.ID
				item.SourceName = strings.TrimSpace(run.SourceName)
				if run.BackupID != nil {
					backupID := strings.TrimSpace(*run.BackupID)
					if backupID != "" {
						item.BackupID = backupID
						if backup, ok := backupsByID[backupID]; ok {
							item.BackupName = backup.Name
							item.RetentionSummary = retentionSummary(backup.Retention)
							if item.SourceName == "" {
								if source, ok := sourcesByID[backup.SourceID]; ok {
									item.SourceName = source.Name
								}
							}
						}
					}
				}
			}
			if backupFilter != "" && item.BackupID != backupFilter {
				continue
			}
			items = append(items, item)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].Time.Equal(items[j].Time) {
			return items[i].Time.After(items[j].Time)
		}
		if items[i].RepoID != items[j].RepoID {
			return items[i].RepoID < items[j].RepoID
		}
		return items[i].ID < items[j].ID
	})

	total := len(items)
	paged := make([]crossRepoSnapshotItem, 0)
	start64 := int64(page-1) * int64(limit)
	if start64 < int64(total) {
		start := int(start64)
		end := total
		if limit < total-start {
			end = start + limit
		}
		paged = append(paged, items[start:end]...)
	}
	return &allSnapshotsOutput{Body: allSnapshotsResponse{
		Items:        paged,
		Total:        total,
		Page:         page,
		Limit:        limit,
		OfflineRepos: offline,
	}}, nil
}

// cachedSnapshotsSafe calls cachedSnapshots while containing panics to a
// single offline repository and never exposing the panic value (it may embed a
// repository secret).
func (s *Server) cachedSnapshotsSafe(ctx context.Context, repository *store.Repository) (entry core.SnapshotCacheEntry, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			entry = core.SnapshotCacheEntry{}
			err = errors.New("snapshot listing failed")
		}
	}()
	return s.cachedSnapshots(ctx, repository)
}

func retentionCount(retention map[string]any, key string) int {
	if len(retention) == 0 {
		return 0
	}
	value, ok := retention[key]
	if !ok {
		return 0
	}
	n := intFromAny(value)
	if n <= 0 {
		return 0
	}
	return n
}

// retentionSummary renders the compact retention label consumed by the
// Snapshots list: only keep_last -> "Keep last N"; otherwise short tags joined
// with " · "; none/summary-less -> "".
func retentionSummary(retention map[string]any) string {
	if len(retention) == 0 {
		return ""
	}
	last := retentionCount(retention, "keep_last")
	daily := retentionCount(retention, "keep_daily")
	weekly := retentionCount(retention, "keep_weekly")
	monthly := retentionCount(retention, "keep_monthly")
	yearly := retentionCount(retention, "keep_yearly")
	if last == 0 && daily == 0 && weekly == 0 && monthly == 0 && yearly == 0 {
		return ""
	}
	if last > 0 && daily == 0 && weekly == 0 && monthly == 0 && yearly == 0 {
		return fmt.Sprintf("Keep last %d", last)
	}
	parts := make([]string, 0, 5)
	if last > 0 {
		parts = append(parts, fmt.Sprintf("last %d", last))
	}
	if daily > 0 {
		parts = append(parts, fmt.Sprintf("%dd", daily))
	}
	if weekly > 0 {
		parts = append(parts, fmt.Sprintf("%dw", weekly))
	}
	if monthly > 0 {
		parts = append(parts, fmt.Sprintf("%dm", monthly))
	}
	if yearly > 0 {
		parts = append(parts, fmt.Sprintf("%dy", yearly))
	}
	return strings.Join(parts, " · ")
}
