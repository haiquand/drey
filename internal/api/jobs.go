package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

type jobIDInput struct {
	ID string `path:"id" doc:"Job id"`
}

type jobOutput struct{ Body jobResponse }
type jobListOutput struct{ Body jobListResponse }
type createJobInput struct{ Body createJobRequest }
type updateJobInput struct {
	ID   string `path:"id" doc:"Job id"`
	Body updateJobRequest
}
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
		OperationID: "createJob", Method: http.MethodPost,
		Path: apiPrefix + "/jobs", Summary: "Create a job", Tags: []string{"jobs"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.createJob)
	huma.Register(api, huma.Operation{
		OperationID: "updateJob", Method: http.MethodPut,
		Path: apiPrefix + "/jobs/{id}", Summary: "Update a job", Tags: []string{"jobs"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateJob)
	huma.Register(api, huma.Operation{
		OperationID: "deleteJob", Method: http.MethodDelete,
		Path: apiPrefix + "/jobs/{id}", Summary: "Delete a job", Tags: []string{"jobs"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteJob)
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

func (s *Server) createJob(ctx context.Context, in *createJobInput) (*jobOutput, error) {
	managedBy, err := validateUICreateManagedBy(in.Body.ManagedBy)
	if err != nil {
		return nil, err
	}
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	mode := store.JobMode(strings.TrimSpace(in.Body.Mode))
	if err := validateJobDefinition(mode, in.Body.Definition); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err := job.ValidateHooksMap(in.Body.Hooks); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	schedule, err := scheduleFromRequest("job", in.Body.Schedule)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	created, err := s.store.CreateJob(ctx, store.CreateJobParams{
		Name: name, Mode: mode, Definition: in.Body.Definition, Hooks: in.Body.Hooks,
		Schedule: schedule, ManagedBy: managedBy,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &jobOutput{Body: toJobResponse(created)}, nil
}

func (s *Server) updateJob(ctx context.Context, in *updateJobInput) (*jobOutput, error) {
	current, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("job", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	mode := current.Mode
	if in.Body.Mode != nil {
		mode = store.JobMode(strings.TrimSpace(*in.Body.Mode))
	}
	definition := current.Definition
	if in.Body.Definition != nil {
		definition = *in.Body.Definition
	}
	if in.Body.Mode != nil || in.Body.Definition != nil {
		if err := validateJobDefinition(mode, definition); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	if in.Body.Hooks != nil {
		if err := job.ValidateHooksMap(*in.Body.Hooks); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	params := store.UpdateJobParams{
		Name: trimmedPointer(in.Body.Name), Hooks: in.Body.Hooks,
	}
	if in.Body.ManagedBy != nil {
		managedBy, err := validateUIUpdateManagedBy(*in.Body.ManagedBy)
		if err != nil {
			return nil, err
		}
		params.ManagedBy = &managedBy
	}
	if in.Body.Mode != nil {
		params.Mode = &mode
	}
	if in.Body.Definition != nil {
		params.Definition = &definition
	}
	if in.Body.Schedule != nil {
		schedule, err := scheduleFromRequest("job", mergeScheduleRequest(current.Schedule, in.Body.Schedule))
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Schedule = schedule
	}
	updated, err := s.store.UpdateJob(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &jobOutput{Body: toJobResponse(updated)}, nil
}

func (s *Server) deleteJob(ctx context.Context, in *jobIDInput) (*deleteOutput, error) {
	current, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("job", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if err := s.store.DeleteJob(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &deleteOutput{}, nil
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
