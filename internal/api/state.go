package api

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/store"
)

const (
	stateRecentRunsLimit   = 20
	stateRecentIssuesLimit = 20
)

type stateCountsResponse struct {
	Repos       int `json:"repos"`
	Backups     int `json:"backups"`
	Runs        int `json:"runs"`
	Running     int `json:"running"`
	Interrupted int `json:"interrupted"`
	Failed      int `json:"failed"`
	Jobs        int `json:"jobs"`
	JobRuns     int `json:"job_runs"`
	Snapshots   int `json:"snapshots"`
}

// repositorySnapshotSummary is the per-repository snapshot cache projection
// exposed by GET /api/v1/state.
type repositorySnapshotSummary struct {
	RepoID    string            `json:"repo_id"`
	Count     int               `json:"count"`
	Latest    *snapshotResponse `json:"latest,omitempty"`
	Available bool              `json:"available"`
}

// stateIssueResponse is one recent failed backup run or failed/warning-bearing
// job run, ready for Overview "Warnings & errors" rendering with a run link.
type stateIssueResponse struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	Operation string    `json:"operation,omitempty"`
	Message   string    `json:"message"`
	Warnings  []string  `json:"warnings,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type stateResponse struct {
	Version              versionResponse             `json:"version"`
	DefaultRepoDir       string                      `json:"default_repo_dir,omitempty"`
	AllowInitNonemptyDir bool                        `json:"allow_init_nonempty_dir"`
	DefaultTimezone      string                      `json:"default_timezone"`
	OnlineAgents         int                         `json:"online_agents"`
	PendingSyncCount     int                         `json:"pending_sync_count"`
	BackupsPaused        bool                        `json:"backups_paused"`
	Repositories         []repositoryResponse        `json:"repositories"`
	Backups              []backupResponse            `json:"backups"`
	RecentRuns           []runResponse               `json:"recent_runs"`
	ActiveJobRuns        []jobRunResponse            `json:"active_job_runs"`
	SnapshotCounts       map[string]int              `json:"snapshot_counts"`
	SnapshotSummaries    []repositorySnapshotSummary `json:"snapshot_summaries"`
	SnapshotsAvailable   bool                        `json:"snapshots_available"`
	RecentIssues         []stateIssueResponse        `json:"recent_issues"`
	Counts               stateCountsResponse         `json:"counts"`
}

type stateOutput struct{ Body stateResponse }

func resolveDefaultTimezone() string {
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		if location, err := time.LoadLocation(tz); err == nil {
			return location.String()
		}
	}
	return time.Local.String()
}

func (s *Server) getState(ctx context.Context, _ *struct{}) (*stateOutput, error) {
	repositories, err := s.store.ListRepositories(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	backups, err := s.store.ListBackups(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	recentRuns, err := s.store.ListRuns(ctx, stateRecentRunsLimit)
	if err != nil {
		return nil, apiError(err)
	}
	runCounts, err := s.store.CountRuns(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	activeJobRuns, err := s.store.ListActiveJobRuns(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	recentJobRuns, err := s.store.ListJobRuns(ctx, stateRecentRunsLimit)
	if err != nil {
		return nil, apiError(err)
	}
	pendingSyncCount, err := s.store.CountPendingGitSyncs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	backupsPaused, err := s.store.GetBackupsPaused(ctx)
	if err != nil {
		return nil, apiError(err)
	}

	repoOut := make([]repositoryResponse, 0, len(repositories))
	for i := range repositories {
		repoOut = append(repoOut, toRepositoryResponse(&repositories[i]))
	}
	backupOut := make([]backupResponse, 0, len(backups))
	backupNames := make(map[string]string, len(backups))
	for i := range backups {
		backupOut = append(backupOut, toBackupResponse(&backups[i]))
		backupNames[backups[i].ID] = backups[i].Name
	}
	runOut := make([]runResponse, 0, len(recentRuns))
	for i := range recentRuns {
		runOut = append(runOut, toRunResponse(&recentRuns[i], s.isCancelable(recentRuns[i].ID)))
	}
	jobNames := make(map[string]string, len(jobs))
	for i := range jobs {
		jobNames[jobs[i].ID] = jobs[i].Name
	}
	jobRunOut := make([]jobRunResponse, 0, len(activeJobRuns))
	for i := range activeJobRuns {
		jobRunOut = append(jobRunOut, toJobRunResponse(&activeJobRuns[i], nil))
	}

	snapshotCounts := make(map[string]int, len(repositories))
	snapshotSummaries := make([]repositorySnapshotSummary, 0, len(repositories))
	snapshotsAvailable := true
	totalSnapshots := 0
	for i := range repositories {
		repository := &repositories[i]
		entry, err := s.cachedSnapshots(ctx, repository)
		if err != nil {
			snapshotsAvailable = false
			snapshotCounts[repository.ID] = 0
			snapshotSummaries = append(snapshotSummaries, repositorySnapshotSummary{
				RepoID: repository.ID, Available: false,
			})
			s.logger.Warn("state: snapshot summary unavailable",
				"repo_id", repository.ID, "error", err.Error())
			continue
		}
		snapshotCounts[repository.ID] = entry.Count
		totalSnapshots += entry.Count
		summary := repositorySnapshotSummary{
			RepoID: repository.ID, Count: entry.Count, Available: true,
		}
		if entry.Latest != nil {
			latest := snapshotResponse{Snapshot: *entry.Latest, IsLatest: true}
			summary.Latest = &latest
		}
		snapshotSummaries = append(snapshotSummaries, summary)
	}

	onlineAgents := 0
	if s.agents != nil {
		onlineAgents = s.agents.OnlineCount()
	}

	return &stateOutput{Body: stateResponse{
		Version: versionResponse{
			Component: "drey-server",
			Version:   s.version,
			GoVersion: runtime.Version(),
		},
		DefaultRepoDir:       s.repoDir,
		AllowInitNonemptyDir: s.allowInitNonemptyDir,
		DefaultTimezone:      resolveDefaultTimezone(),
		OnlineAgents:         onlineAgents,
		PendingSyncCount:     pendingSyncCount,
		BackupsPaused:        backupsPaused,
		Repositories:         repoOut,
		Backups:              backupOut,
		RecentRuns:           runOut,
		ActiveJobRuns:        jobRunOut,
		SnapshotCounts:       snapshotCounts,
		SnapshotSummaries:    snapshotSummaries,
		SnapshotsAvailable:   snapshotsAvailable,
		RecentIssues:         buildRecentIssues(recentRuns, recentJobRuns, backupNames, jobNames),
		Counts: stateCountsResponse{
			Repos:       len(repoOut),
			Backups:     len(backupOut),
			Runs:        runCounts.Total,
			Running:     runCounts.Running,
			Interrupted: runCounts.Interrupted,
			Failed:      runCounts.Failed,
			Jobs:        len(jobs),
			JobRuns:     len(jobRunOut),
			Snapshots:   totalSnapshots,
		},
	}}, nil
}

func buildRecentIssues(runs []store.Run, jobRuns []store.JobRun, backupNames, jobNames map[string]string) []stateIssueResponse {
	issues := make([]stateIssueResponse, 0)
	for i := range runs {
		run := &runs[i]
		if run.Status != store.RunStatusFailed {
			continue
		}
		name := "Ad-hoc run"
		if run.BackupID != nil {
			name = *run.BackupID
			if resolved, ok := backupNames[*run.BackupID]; ok {
				name = resolved
			}
		}
		message := strings.TrimSpace(run.ErrorMsg)
		if message == "" {
			message = "Backup run failed"
		}
		timestamp := run.StartedAt
		if run.FinishedAt != nil {
			timestamp = *run.FinishedAt
		}
		issues = append(issues, stateIssueResponse{
			ID:        run.ID,
			Kind:      "backup",
			Name:      name,
			Status:    string(run.Status),
			Operation: run.Operation,
			Message:   message,
			Timestamp: timestamp,
		})
	}
	for i := range jobRuns {
		run := &jobRuns[i]
		warnings := make([]string, 0, len(run.Warnings))
		for _, warning := range run.Warnings {
			if message := strings.TrimSpace(warning.Message); message != "" {
				warnings = append(warnings, message)
			}
		}
		if run.Status != store.JobRunFailed && run.Status != store.JobRunCompletedWithWarnings && len(warnings) == 0 {
			continue
		}
		name := "Ad-hoc job"
		if run.JobID != nil {
			name = *run.JobID
			if resolved, ok := jobNames[*run.JobID]; ok {
				name = resolved
			}
		}
		message := strings.TrimSpace(run.ErrorMsg)
		switch {
		case message != "":
		case len(warnings) > 0:
			message = strings.Join(warnings, "; ")
		case run.Status == store.JobRunCompletedWithWarnings:
			message = "Job run completed with warnings"
		default:
			message = "Job run failed"
		}
		timestamp := run.StartedAt
		if run.FinishedAt != nil {
			timestamp = *run.FinishedAt
		}
		issues = append(issues, stateIssueResponse{
			ID:        run.ID,
			Kind:      "job",
			Name:      name,
			Status:    string(run.Status),
			Message:   message,
			Warnings:  warnings,
			Timestamp: timestamp,
		})
	}
	sort.SliceStable(issues, func(i, j int) bool {
		if !issues[i].Timestamp.Equal(issues[j].Timestamp) {
			return issues[i].Timestamp.After(issues[j].Timestamp)
		}
		return issues[i].ID > issues[j].ID
	})
	if len(issues) > stateRecentIssuesLimit {
		issues = issues[:stateRecentIssuesLimit]
	}
	return issues
}
