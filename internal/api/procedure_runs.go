package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core/procedure"
	"github.com/haiquand/drey/internal/store"
)

const defaultProcedureRunListLimit = 100

type procedureRunIDInput struct {
	ID string `path:"id" doc:"Procedure run id"`
}
type procedureRunOutput struct{ Body procedureRunResponse }
type procedureRunListOutput struct{ Body procedureRunListResponse }
type listProcedureRunsInput struct {
	Status      string `query:"status" doc:"Filter by procedure run status"`
	ProcedureID string `query:"procedure_id" doc:"Filter by procedure id"`
	ScheduleID  string `query:"schedule_id" doc:"Filter by schedule id"`
	Limit       string `query:"limit" doc:"Maximum number of runs (1-500, default 100)"`
}
type approveProcedureStepInput struct {
	ID     string `path:"id" doc:"Procedure run id"`
	StepID string `path:"step_id" doc:"Step id"`
	Body   struct {
		ApprovedBy string `json:"approved_by"`
	}
}
type rejectProcedureStepInput struct {
	ID     string `path:"id" doc:"Procedure run id"`
	StepID string `path:"step_id" doc:"Step id"`
	Body   struct {
		RejectedBy string `json:"rejected_by"`
		Reason     string `json:"reason"`
	}
}
type procedureStepRunOutput struct{ Body procedureStepRunResponse }

func registerProcedureRunOperations(api huma.API, s *Server) {
	huma.Register(api, huma.Operation{
		OperationID: "listProcedureRuns", Method: http.MethodGet,
		Path: apiPrefix + "/procedure-runs", Summary: "List procedure runs", Tags: []string{"procedure-runs"},
	}, s.listProcedureRuns)
	huma.Register(api, huma.Operation{
		OperationID: "getProcedureRun", Method: http.MethodGet,
		Path: apiPrefix + "/procedure-runs/{id}", Summary: "Get a procedure run with its steps", Tags: []string{"procedure-runs"},
	}, s.getProcedureRun)
	huma.Register(api, huma.Operation{
		OperationID: "cancelProcedureRun", Method: http.MethodPost,
		Path: apiPrefix + "/procedure-runs/{id}/cancel", Summary: "Cancel a procedure run", Tags: []string{"procedure-runs"},
		DefaultStatus: http.StatusAccepted,
	}, s.cancelProcedureRun)
	huma.Register(api, huma.Operation{
		OperationID: "approveProcedureStep", Method: http.MethodPost,
		Path: apiPrefix + "/procedure-runs/{id}/steps/{step_id}/approve", Summary: "Approve a waiting procedure step", Tags: []string{"procedure-runs"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.approveProcedureStep)
	huma.Register(api, huma.Operation{
		OperationID: "rejectProcedureStep", Method: http.MethodPost,
		Path: apiPrefix + "/procedure-runs/{id}/steps/{step_id}/reject", Summary: "Reject a waiting procedure step", Tags: []string{"procedure-runs"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.rejectProcedureStep)
}

func toProcedureStepRunResponse(step *store.ProcedureStepRun) procedureStepRunResponse {
	return procedureStepRunResponse{
		ID: step.ID, ProcedureRunID: step.ProcedureRunID, StepID: step.StepID,
		Action: string(step.Action), Status: string(step.Status), Attempt: step.Attempt,
		RunID: step.RunID, Output: step.Output, ApprovalDeadline: step.ApprovalDeadline,
		ApprovedBy: step.ApprovedBy, ErrorMsg: step.ErrorMsg, StartedAt: step.StartedAt,
		FinishedAt: step.FinishedAt,
	}
}

func toProcedureRunResponse(run *store.ProcedureRun, steps []store.ProcedureStepRun) procedureRunResponse {
	stepOut := make([]procedureStepRunResponse, 0, len(steps))
	for i := range steps {
		stepOut = append(stepOut, toProcedureStepRunResponse(&steps[i]))
	}
	warnings := run.Warnings
	if warnings == nil {
		warnings = []store.ProcedureRunWarning{}
	}
	return procedureRunResponse{
		ID: run.ID, ProcedureID: run.ProcedureID, ScheduleID: run.ScheduleID,
		Trigger: string(run.Trigger), Status: string(run.Status), ErrorMsg: run.ErrorMsg,
		Warnings: warnings, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, Steps: stepOut,
	}
}

func (s *Server) listProcedureRuns(ctx context.Context, in *listProcedureRunsInput) (*procedureRunListOutput, error) {
	limit, err := parseProcedureRunLimit(in.Limit)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	var runs []store.ProcedureRun
	switch {
	case strings.TrimSpace(in.Status) != "":
		runs, err = s.store.ListProcedureRunsByStatus(ctx, store.ProcedureRunStatus(strings.TrimSpace(in.Status)), limit)
	case strings.TrimSpace(in.ProcedureID) != "":
		runs, err = s.store.ListProcedureRunsByProcedure(ctx, strings.TrimSpace(in.ProcedureID), limit)
	case strings.TrimSpace(in.ScheduleID) != "":
		runs, err = s.store.ListProcedureRunsBySchedule(ctx, strings.TrimSpace(in.ScheduleID), limit)
	default:
		runs, err = s.store.ListProcedureRuns(ctx, limit)
	}
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]procedureRunResponse, 0, len(runs))
	for i := range runs {
		out = append(out, toProcedureRunResponse(&runs[i], nil))
	}
	return &procedureRunListOutput{Body: procedureRunListResponse{Runs: out}}, nil
}

func parseProcedureRunLimit(value string) (int, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return defaultProcedureRunListLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxRunListLimit {
		return 0, fmt.Errorf("limit must be an integer between 1 and %d", maxRunListLimit)
	}
	return limit, nil
}

func (s *Server) getProcedureRun(ctx context.Context, in *procedureRunIDInput) (*procedureRunOutput, error) {
	run, err := s.store.GetProcedureRun(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	steps, err := s.store.ListProcedureStepRuns(ctx, run.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &procedureRunOutput{Body: toProcedureRunResponse(run, steps)}, nil
}

func (s *Server) cancelProcedureRun(ctx context.Context, in *procedureRunIDInput) (*procedureRunOutput, error) {
	run, err := s.store.GetProcedureRun(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if run.Status.Terminal() {
		return nil, huma.Error409Conflict("procedure run is not active")
	}
	if s.procedures != nil {
		if err := s.procedures.CancelProcedureRun(ctx, run.ID); err != nil {
			return nil, huma.Error500InternalServerError("procedure run could not be canceled")
		}
	} else {
		canceled := store.ProcedureRunCanceled
		message := "procedure run canceled"
		run, err = s.store.UpdateProcedureRun(ctx, run.ID, store.UpdateProcedureRunParams{
			Status: &canceled, ErrorMsg: &message,
		})
		if err != nil {
			return nil, apiError(err)
		}
	}
	steps, err := s.store.ListProcedureStepRuns(ctx, run.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &procedureRunOutput{Body: toProcedureRunResponse(run, steps)}, nil
}

func (s *Server) approveProcedureStep(ctx context.Context, in *approveProcedureStepInput) (*procedureStepRunOutput, error) {
	actor, err := requiredText("approved_by", in.Body.ApprovedBy)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return s.resolveProcedureApproval(ctx, in.ID, in.StepID, actor, "", false)
}

func (s *Server) rejectProcedureStep(ctx context.Context, in *rejectProcedureStepInput) (*procedureStepRunOutput, error) {
	actor, err := requiredText("rejected_by", in.Body.RejectedBy)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return s.resolveProcedureApproval(ctx, in.ID, in.StepID, actor, in.Body.Reason, true)
}

func (s *Server) resolveProcedureApproval(ctx context.Context, runID, stepID, actor, reason string, reject bool) (*procedureStepRunOutput, error) {
	if _, err := s.store.GetProcedureRun(ctx, runID); err != nil {
		return nil, apiError(err)
	}
	if _, err := s.store.GetProcedureStepRunByStep(ctx, runID, stepID); err != nil {
		return nil, apiError(err)
	}
	if s.procedures == nil {
		return nil, huma.Error501NotImplemented("procedure approvals are not configured")
	}
	var err error
	if reject {
		err = s.procedures.RejectProcedureStep(ctx, runID, stepID, actor, reason)
	} else {
		err = s.procedures.ApproveProcedureStep(ctx, runID, stepID, actor)
	}
	if err != nil {
		if errors.Is(err, procedure.ErrApprovalNotPending) || errors.Is(err, procedure.ErrApprovalAlreadyDecided) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, huma.Error500InternalServerError("approval could not be recorded")
	}
	step, err := s.store.GetProcedureStepRunByStep(ctx, runID, stepID)
	if err != nil {
		return nil, apiError(err)
	}
	return &procedureStepRunOutput{Body: toProcedureStepRunResponse(step)}, nil
}
