package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

const defaultJobRunListLimit = 100

type jobRunIDInput struct {
	ID string `path:"id" doc:"Job run id"`
}
type jobRunOutput struct{ Body jobRunResponse }
type jobRunListOutput struct{ Body jobRunListResponse }
type listJobRunsInput struct {
	Status     string `query:"status" doc:"Filter by job run status"`
	JobID      string `query:"job_id" doc:"Filter by job id"`
	ScheduleID string `query:"schedule_id" doc:"Filter by schedule id"`
	Limit      string `query:"limit" doc:"Maximum number of runs (1-500, default 100)"`
}
type approveJobStepInput struct {
	ID     string `path:"id" doc:"Job run id"`
	StepID string `path:"step_id" doc:"Step id"`
	Body   struct {
		ApprovedBy string `json:"approved_by"`
	}
}
type rejectJobStepInput struct {
	ID     string `path:"id" doc:"Job run id"`
	StepID string `path:"step_id" doc:"Step id"`
	Body   struct {
		RejectedBy string `json:"rejected_by"`
		Reason     string `json:"reason"`
	}
}
type jobStepRunOutput struct{ Body jobStepRunResponse }

func registerJobRunOperations(api huma.API, s *Server) {
	huma.Register(api, huma.Operation{
		OperationID: "listJobRuns", Method: http.MethodGet,
		Path: apiPrefix + "/job-runs", Summary: "List job runs", Tags: []string{"job-runs"},
	}, s.listJobRuns)
	huma.Register(api, huma.Operation{
		OperationID: "getJobRun", Method: http.MethodGet,
		Path: apiPrefix + "/job-runs/{id}", Summary: "Get a job run with its steps", Tags: []string{"job-runs"},
	}, s.getJobRun)
	huma.Register(api, huma.Operation{
		OperationID: "cancelJobRun", Method: http.MethodPost,
		Path: apiPrefix + "/job-runs/{id}/cancel", Summary: "Cancel a job run", Tags: []string{"job-runs"},
		DefaultStatus: http.StatusAccepted,
	}, s.cancelJobRun)
	huma.Register(api, huma.Operation{
		OperationID: "approveJobStep", Method: http.MethodPost,
		Path: apiPrefix + "/job-runs/{id}/steps/{step_id}/approve", Summary: "Approve a waiting job step", Tags: []string{"job-runs"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.approveJobStep)
	huma.Register(api, huma.Operation{
		OperationID: "rejectJobStep", Method: http.MethodPost,
		Path: apiPrefix + "/job-runs/{id}/steps/{step_id}/reject", Summary: "Reject a waiting job step", Tags: []string{"job-runs"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.rejectJobStep)
}

func toJobStepRunResponse(step *store.JobStepRun) jobStepRunResponse {
	return jobStepRunResponse{
		ID: step.ID, JobRunID: step.JobRunID, StepID: step.StepID,
		Action: string(step.Action), Status: string(step.Status), Attempt: step.Attempt,
		RunID: step.RunID, Output: step.Output, ApprovalDeadline: step.ApprovalDeadline,
		ApprovedBy: step.ApprovedBy, ErrorMsg: step.ErrorMsg, StartedAt: step.StartedAt,
		FinishedAt: step.FinishedAt,
	}
}

func toJobRunResponse(run *store.JobRun, steps []store.JobStepRun) jobRunResponse {
	stepOut := make([]jobStepRunResponse, 0, len(steps))
	for i := range steps {
		stepOut = append(stepOut, toJobStepRunResponse(&steps[i]))
	}
	warnings := run.Warnings
	if warnings == nil {
		warnings = []store.JobRunWarning{}
	}
	return jobRunResponse{
		ID: run.ID, JobID: run.JobID, ScheduleID: run.ScheduleID, RunNumber: run.RunNumber,
		Trigger: string(run.Trigger), Status: string(run.Status), ErrorMsg: run.ErrorMsg,
		Warnings: warnings, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, Steps: stepOut,
	}
}

func (s *Server) listJobRuns(ctx context.Context, in *listJobRunsInput) (*jobRunListOutput, error) {
	limit, err := parseJobRunLimit(in.Limit)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	var runs []store.JobRun
	switch {
	case strings.TrimSpace(in.Status) != "":
		runs, err = s.store.ListJobRunsByStatus(ctx, store.JobRunStatus(strings.TrimSpace(in.Status)), limit)
	case strings.TrimSpace(in.JobID) != "":
		runs, err = s.store.ListJobRunsByJob(ctx, strings.TrimSpace(in.JobID), limit)
	case strings.TrimSpace(in.ScheduleID) != "":
		runs, err = s.store.ListJobRunsBySchedule(ctx, strings.TrimSpace(in.ScheduleID), limit)
	default:
		runs, err = s.store.ListJobRuns(ctx, limit)
	}
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]jobRunResponse, 0, len(runs))
	for i := range runs {
		out = append(out, toJobRunResponse(&runs[i], nil))
	}
	return &jobRunListOutput{Body: jobRunListResponse{Runs: out}}, nil
}

func parseJobRunLimit(value string) (int, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return defaultJobRunListLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxRunListLimit {
		return 0, fmt.Errorf("limit must be an integer between 1 and %d", maxRunListLimit)
	}
	return limit, nil
}

func (s *Server) getJobRun(ctx context.Context, in *jobRunIDInput) (*jobRunOutput, error) {
	run, err := s.store.GetJobRun(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	steps, err := s.store.ListJobStepRuns(ctx, run.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &jobRunOutput{Body: toJobRunResponse(run, steps)}, nil
}

func (s *Server) cancelJobRun(ctx context.Context, in *jobRunIDInput) (*jobRunOutput, error) {
	run, err := s.store.GetJobRun(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if run.Status.Terminal() {
		return nil, huma.Error409Conflict("job run is not active")
	}
	if s.jobs != nil {
		if err := s.jobs.CancelJobRun(ctx, run.ID); err != nil {
			return nil, huma.Error500InternalServerError("job run could not be canceled")
		}
	} else {
		canceled := store.JobRunCanceled
		message := "job run canceled"
		run, err = s.store.UpdateJobRun(ctx, run.ID, store.UpdateJobRunParams{
			Status: &canceled, ErrorMsg: &message,
		})
		if err != nil {
			return nil, apiError(err)
		}
	}
	steps, err := s.store.ListJobStepRuns(ctx, run.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &jobRunOutput{Body: toJobRunResponse(run, steps)}, nil
}

func (s *Server) approveJobStep(ctx context.Context, in *approveJobStepInput) (*jobStepRunOutput, error) {
	actor, err := requiredText("approved_by", in.Body.ApprovedBy)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return s.resolveJobApproval(ctx, in.ID, in.StepID, actor, "", false)
}

func (s *Server) rejectJobStep(ctx context.Context, in *rejectJobStepInput) (*jobStepRunOutput, error) {
	actor, err := requiredText("rejected_by", in.Body.RejectedBy)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return s.resolveJobApproval(ctx, in.ID, in.StepID, actor, in.Body.Reason, true)
}

func (s *Server) resolveJobApproval(ctx context.Context, runID, stepID, actor, reason string, reject bool) (*jobStepRunOutput, error) {
	run, err := s.store.GetJobRun(ctx, runID)
	if err != nil {
		return nil, apiError(err)
	}
	if _, err := s.store.GetJobStepRunByStep(ctx, runID, stepID); err != nil {
		return nil, apiError(err)
	}
	if s.jobs == nil {
		return nil, huma.Error501NotImplemented("job approvals are not configured")
	}
	if reject {
		err = s.jobs.RejectJobStep(ctx, runID, stepID, actor, reason)
	} else {
		err = s.jobs.ApproveJobStep(ctx, runID, stepID, actor)
	}
	if err != nil {
		if errors.Is(err, job.ErrApprovalNotPending) || errors.Is(err, job.ErrApprovalAlreadyDecided) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, huma.Error500InternalServerError("approval could not be recorded")
	}
	step, err := s.store.GetJobStepRunByStep(ctx, runID, stepID)
	if err != nil {
		return nil, apiError(err)
	}
	action := "job.approve"
	detail := map[string]any{
		"run_id":   runID,
		"step_id":  stepID,
		"actor":    actor,
		"decision": "approved",
	}
	if reject {
		action = "job.reject"
		detail["decision"] = "rejected"
		detail["reason"] = reason
	}
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        actor,
		Action:       action,
		ResourceType: "job_run",
		ResourceID:   runID,
		ResourceName: formatJobRunAuditName(ctx, s.store, run),
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       detail,
	})
	return &jobStepRunOutput{Body: toJobStepRunResponse(step)}, nil
}

func formatJobRunAuditName(ctx context.Context, st *store.Store, run *store.JobRun) string {
	jobName := "Ad-hoc job"
	if run.JobID != nil {
		if jobID := strings.TrimSpace(*run.JobID); jobID != "" {
			if j, err := st.GetJob(ctx, jobID); err == nil && strings.TrimSpace(j.Name) != "" {
				jobName = strings.TrimSpace(j.Name)
			}
		}
	}
	if run.RunNumber > 0 {
		return fmt.Sprintf("%s #%d", jobName, run.RunNumber)
	}
	return jobName
}
