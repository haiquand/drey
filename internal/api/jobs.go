package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type jobIDInput struct {
	ID string `path:"id" doc:"Job id"`
}

type jobOutput struct{ Body jobResponse }
type jobListOutput struct{ Body jobListResponse }
type runJobInput struct {
	ID string `path:"id" doc:"Job id"`
}
type jobRunTriggerOutput struct{ Body jobRunTriggerResponse }

func (s *Server) registerM3Operations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listJobs", Method: http.MethodGet,
		Path: apiPrefix + "/jobs", Summary: "List jobs", Tags: []string{"jobs"},
	}, s.listJobs)
	huma.Register(api, huma.Operation{
		OperationID: "getJob", Method: http.MethodGet,
		Path: apiPrefix + "/jobs/{id}", Summary: "Get one job", Tags: []string{"jobs"},
	}, s.getJob)
	huma.Register(api, huma.Operation{
		OperationID: "runJob", Method: http.MethodPost,
		Path: apiPrefix + "/jobs/{id}/run", Summary: "Manually trigger a job run", Tags: []string{"jobs"},
		DefaultStatus: http.StatusAccepted,
	}, s.runJob)

	registerJobYAMLOperations(api, s)
	registerJobRunOperations(api, s)
	registerHookOperations(api, s)
}

func (s *Server) listJobs(ctx context.Context, _ *struct{}) (*jobListOutput, error) {
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]jobResponse, 0, len(jobs))
	for i := range jobs {
		out = append(out, toJobResponse(&jobs[i]))
	}
	return &jobListOutput{Body: jobListResponse{Jobs: out}}, nil
}

func (s *Server) getJob(ctx context.Context, in *jobIDInput) (*jobOutput, error) {
	proc, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &jobOutput{Body: toJobResponse(proc)}, nil
}

func (s *Server) runJob(ctx context.Context, in *runJobInput) (*jobRunTriggerOutput, error) {
	proc, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	run, err := s.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID:   &proc.ID,
		Trigger: store.JobTriggerManual,
	})
	if err != nil {
		return nil, apiError(err)
	}
	if s.jobs != nil {
		if err := s.jobs.StartJobRun(ctx, run, proc); err != nil {
			status := store.JobRunFailed
			message := "job run could not be started"
			_, _ = s.store.FinishJobRun(context.Background(), run.ID, store.FinishJobRunParams{
				Status: status, ErrorMsg: message,
			})
			return nil, huma.Error500InternalServerError(message)
		}
	}
	return &jobRunTriggerOutput{Body: jobRunTriggerResponse{JobRunID: run.ID}}, nil
}
