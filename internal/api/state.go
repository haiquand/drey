package api

import (
	"context"
	"runtime"
)

const stateRecentRunsLimit = 20

type stateCountsResponse struct {
	Repos         int `json:"repos"`
	Plans         int `json:"plans"`
	Runs          int `json:"runs"`
	Running       int `json:"running"`
	Interrupted   int `json:"interrupted"`
	Failed        int `json:"failed"`
	Procedures    int `json:"procedures"`
	ProcedureRuns int `json:"procedure_runs"`
	Schedules     int `json:"schedules"`
}

type stateResponse struct {
	Version             versionResponse        `json:"version"`
	Repositories        []repositoryResponse   `json:"repositories"`
	Plans               []planResponse         `json:"plans"`
	RecentRuns          []runResponse          `json:"recent_runs"`
	ActiveProcedureRuns []procedureRunResponse `json:"active_procedure_runs"`
	Schedules           []scheduleResponse     `json:"schedules"`
	Counts              stateCountsResponse    `json:"counts"`
}

type stateOutput struct{ Body stateResponse }

func (s *Server) getState(ctx context.Context, _ *struct{}) (*stateOutput, error) {
	repositories, err := s.store.ListRepositories(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	plans, err := s.store.ListPlans(ctx)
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
	procedures, err := s.store.ListProcedures(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	activeProcedureRuns, err := s.store.ListActiveProcedureRuns(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	schedules, err := s.store.ListSchedules(ctx)
	if err != nil {
		return nil, apiError(err)
	}

	repoOut := make([]repositoryResponse, 0, len(repositories))
	for i := range repositories {
		repoOut = append(repoOut, toRepositoryResponse(&repositories[i]))
	}
	planOut := make([]planResponse, 0, len(plans))
	for i := range plans {
		planOut = append(planOut, toPlanResponse(&plans[i]))
	}
	runOut := make([]runResponse, 0, len(recentRuns))
	for i := range recentRuns {
		runOut = append(runOut, toRunResponse(&recentRuns[i], s.isCancelable(recentRuns[i].ID)))
	}
	procedureRunOut := make([]procedureRunResponse, 0, len(activeProcedureRuns))
	for i := range activeProcedureRuns {
		procedureRunOut = append(procedureRunOut, toProcedureRunResponse(&activeProcedureRuns[i], nil))
	}
	scheduleOut := make([]scheduleResponse, 0, len(schedules))
	for i := range schedules {
		scheduleOut = append(scheduleOut, toScheduleResponse(&schedules[i]))
	}

	return &stateOutput{Body: stateResponse{
		Version: versionResponse{
			Component: "drey-server",
			Version:   s.version,
			GoVersion: runtime.Version(),
		},
		Repositories:        repoOut,
		Plans:               planOut,
		RecentRuns:          runOut,
		ActiveProcedureRuns: procedureRunOut,
		Schedules:           scheduleOut,
		Counts: stateCountsResponse{
			Repos:         len(repoOut),
			Plans:         len(planOut),
			Runs:          runCounts.Total,
			Running:       runCounts.Running,
			Interrupted:   runCounts.Interrupted,
			Failed:        runCounts.Failed,
			Procedures:    len(procedures),
			ProcedureRuns: len(procedureRunOut),
			Schedules:     len(scheduleOut),
		},
	}}, nil
}
