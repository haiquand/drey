package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type procedureIDInput struct {
	ID string `path:"id" doc:"Procedure id"`
}

type procedureOutput struct{ Body procedureResponse }
type procedureListOutput struct{ Body procedureListResponse }
type createProcedureInput struct{ Body createProcedureRequest }
type updateProcedureInput struct {
	ID   string `path:"id" doc:"Procedure id"`
	Body updateProcedureRequest
}
type runProcedureInput struct {
	ID string `path:"id" doc:"Procedure id"`
}
type procedureRunTriggerOutput struct{ Body procedureRunTriggerResponse }

func (s *Server) registerM3Operations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listProcedures", Method: http.MethodGet,
		Path: apiPrefix + "/procedures", Summary: "List procedures", Tags: []string{"procedures"},
	}, s.listProcedures)
	huma.Register(api, huma.Operation{
		OperationID: "getProcedure", Method: http.MethodGet,
		Path: apiPrefix + "/procedures/{id}", Summary: "Get one procedure", Tags: []string{"procedures"},
	}, s.getProcedure)
	huma.Register(api, huma.Operation{
		OperationID: "createProcedure", Method: http.MethodPost,
		Path: apiPrefix + "/procedures", Summary: "Create a procedure", Tags: []string{"procedures"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.createProcedure)
	huma.Register(api, huma.Operation{
		OperationID: "updateProcedure", Method: http.MethodPut,
		Path: apiPrefix + "/procedures/{id}", Summary: "Update a procedure", Tags: []string{"procedures"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateProcedure)
	huma.Register(api, huma.Operation{
		OperationID: "deleteProcedure", Method: http.MethodDelete,
		Path: apiPrefix + "/procedures/{id}", Summary: "Delete a procedure", Tags: []string{"procedures"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteProcedure)
	huma.Register(api, huma.Operation{
		OperationID: "runProcedure", Method: http.MethodPost,
		Path: apiPrefix + "/procedures/{id}/run", Summary: "Manually trigger a procedure run", Tags: []string{"procedures"},
		DefaultStatus: http.StatusAccepted,
	}, s.runProcedure)

	registerProcedureRunOperations(api, s)
	registerHookOperations(api, s)
}

func (s *Server) listProcedures(ctx context.Context, _ *struct{}) (*procedureListOutput, error) {
	procedures, err := s.store.ListProcedures(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]procedureResponse, 0, len(procedures))
	for i := range procedures {
		out = append(out, toProcedureResponse(&procedures[i]))
	}
	return &procedureListOutput{Body: procedureListResponse{Procedures: out}}, nil
}

func (s *Server) getProcedure(ctx context.Context, in *procedureIDInput) (*procedureOutput, error) {
	proc, err := s.store.GetProcedure(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &procedureOutput{Body: toProcedureResponse(proc)}, nil
}

func (s *Server) createProcedure(ctx context.Context, in *createProcedureInput) (*procedureOutput, error) {
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	mode := store.ProcedureMode(strings.TrimSpace(in.Body.Mode))
	if err := validateProcedureDefinition(mode, in.Body.Definition); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	schedule, err := scheduleFromRequest("procedure", in.Body.Schedule)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	created, err := s.store.CreateProcedure(ctx, store.CreateProcedureParams{
		Name: name, Mode: mode, Definition: in.Body.Definition, Hooks: in.Body.Hooks,
		Schedule: schedule, ManagedBy: in.Body.ManagedBy,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &procedureOutput{Body: toProcedureResponse(created)}, nil
}

func (s *Server) updateProcedure(ctx context.Context, in *updateProcedureInput) (*procedureOutput, error) {
	current, err := s.store.GetProcedure(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	mode := current.Mode
	if in.Body.Mode != nil {
		mode = store.ProcedureMode(strings.TrimSpace(*in.Body.Mode))
	}
	definition := current.Definition
	if in.Body.Definition != nil {
		definition = *in.Body.Definition
	}
	if in.Body.Mode != nil || in.Body.Definition != nil {
		if err := validateProcedureDefinition(mode, definition); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	params := store.UpdateProcedureParams{
		Name: trimmedPointer(in.Body.Name), Hooks: in.Body.Hooks, ManagedBy: trimmedPointer(in.Body.ManagedBy),
	}
	if in.Body.Mode != nil {
		params.Mode = &mode
	}
	if in.Body.Definition != nil {
		params.Definition = &definition
	}
	if in.Body.Schedule != nil {
		schedule, err := scheduleFromRequest("procedure", mergeScheduleRequest(current.Schedule, in.Body.Schedule))
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Schedule = schedule
	}
	updated, err := s.store.UpdateProcedure(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &procedureOutput{Body: toProcedureResponse(updated)}, nil
}

func (s *Server) deleteProcedure(ctx context.Context, in *procedureIDInput) (*deleteOutput, error) {
	if err := s.store.DeleteProcedure(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &deleteOutput{}, nil
}

func (s *Server) runProcedure(ctx context.Context, in *runProcedureInput) (*procedureRunTriggerOutput, error) {
	proc, err := s.store.GetProcedure(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	run, err := s.store.CreateProcedureRun(ctx, store.CreateProcedureRunParams{
		ProcedureID: &proc.ID,
		Trigger:     store.ProcedureTriggerManual,
	})
	if err != nil {
		return nil, apiError(err)
	}
	if s.procedures != nil {
		if err := s.procedures.StartProcedureRun(ctx, run, proc); err != nil {
			status := store.ProcedureRunFailed
			message := "procedure run could not be started"
			_, _ = s.store.FinishProcedureRun(context.Background(), run.ID, store.FinishProcedureRunParams{
				Status: status, ErrorMsg: message,
			})
			return nil, huma.Error500InternalServerError(message)
		}
	}
	return &procedureRunTriggerOutput{Body: procedureRunTriggerResponse{ProcedureRunID: run.ID}}, nil
}
