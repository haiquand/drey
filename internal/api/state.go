package api

import (
	"context"
	"runtime"
)

const stateRecentRunsLimit = 20

type stateCountsResponse struct {
	Repos       int `json:"repos"`
	Backups     int `json:"backups"`
	Runs        int `json:"runs"`
	Running     int `json:"running"`
	Interrupted int `json:"interrupted"`
	Failed      int `json:"failed"`
	Jobs        int `json:"jobs"`
	JobRuns     int `json:"job_runs"`
}

type stateResponse struct {
	Version        versionResponse      `json:"version"`
	DefaultRepoDir string               `json:"default_repo_dir,omitempty"`
	Repositories   []repositoryResponse `json:"repositories"`
	Backups        []backupResponse     `json:"backups"`
	RecentRuns     []runResponse        `json:"recent_runs"`
	ActiveJobRuns  []jobRunResponse     `json:"active_job_runs"`
	Counts         stateCountsResponse  `json:"counts"`
}

type stateOutput struct{ Body stateResponse }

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

	repoOut := make([]repositoryResponse, 0, len(repositories))
	for i := range repositories {
		repoOut = append(repoOut, toRepositoryResponse(&repositories[i]))
	}
	backupOut := make([]backupResponse, 0, len(backups))
	for i := range backups {
		backupOut = append(backupOut, toBackupResponse(&backups[i]))
	}
	runOut := make([]runResponse, 0, len(recentRuns))
	for i := range recentRuns {
		runOut = append(runOut, toRunResponse(&recentRuns[i], s.isCancelable(recentRuns[i].ID)))
	}
	jobRunOut := make([]jobRunResponse, 0, len(activeJobRuns))
	for i := range activeJobRuns {
		jobRunOut = append(jobRunOut, toJobRunResponse(&activeJobRuns[i], nil))
	}

	return &stateOutput{Body: stateResponse{
		Version: versionResponse{
			Component: "drey-server",
			Version:   s.version,
			GoVersion: runtime.Version(),
		},
		DefaultRepoDir: s.repoDir,
		Repositories:   repoOut,
		Backups:        backupOut,
		RecentRuns:     runOut,
		ActiveJobRuns:  jobRunOut,
		Counts: stateCountsResponse{
			Repos:       len(repoOut),
			Backups:     len(backupOut),
			Runs:        runCounts.Total,
			Running:     runCounts.Running,
			Interrupted: runCounts.Interrupted,
			Failed:      runCounts.Failed,
			Jobs:        len(jobs),
			JobRuns:     len(jobRunOut),
		},
	}}, nil
}
