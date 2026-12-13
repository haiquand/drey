package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
)

type scheduleIDInput struct {
	ID string `path:"id" doc:"Schedule id"`
}
type scheduleOutput struct{ Body scheduleResponse }
type scheduleListOutput struct{ Body scheduleListResponse }
type createScheduleInput struct{ Body createScheduleRequest }
type updateScheduleInput struct {
	ID   string `path:"id" doc:"Schedule id"`
	Body updateScheduleRequest
}

func registerScheduleOperations(api huma.API, s *Server) {
	huma.Register(api, huma.Operation{
		OperationID: "listSchedules", Method: http.MethodGet,
		Path: apiPrefix + "/schedules", Summary: "List schedules", Tags: []string{"schedules"},
	}, s.listSchedules)
	huma.Register(api, huma.Operation{
		OperationID: "getSchedule", Method: http.MethodGet,
		Path: apiPrefix + "/schedules/{id}", Summary: "Get one schedule", Tags: []string{"schedules"},
	}, s.getSchedule)
	huma.Register(api, huma.Operation{
		OperationID: "createSchedule", Method: http.MethodPost,
		Path: apiPrefix + "/schedules", Summary: "Create a schedule", Tags: []string{"schedules"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.createSchedule)
	huma.Register(api, huma.Operation{
		OperationID: "updateSchedule", Method: http.MethodPut,
		Path: apiPrefix + "/schedules/{id}", Summary: "Update a schedule", Tags: []string{"schedules"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateSchedule)
	huma.Register(api, huma.Operation{
		OperationID: "deleteSchedule", Method: http.MethodDelete,
		Path: apiPrefix + "/schedules/{id}", Summary: "Delete a schedule", Tags: []string{"schedules"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteSchedule)
}

func (s *Server) listSchedules(ctx context.Context, _ *struct{}) (*scheduleListOutput, error) {
	schedules, err := s.store.ListSchedules(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]scheduleResponse, 0, len(schedules))
	for i := range schedules {
		out = append(out, toScheduleResponse(&schedules[i]))
	}
	return &scheduleListOutput{Body: scheduleListResponse{Schedules: out}}, nil
}

func (s *Server) getSchedule(ctx context.Context, in *scheduleIDInput) (*scheduleOutput, error) {
	schedule, err := s.store.GetSchedule(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &scheduleOutput{Body: toScheduleResponse(schedule)}, nil
}

func (s *Server) createSchedule(ctx context.Context, in *createScheduleInput) (*scheduleOutput, error) {
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	procedureID, err := requiredText("procedure_id", in.Body.ProcedureID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if _, err := s.store.GetProcedure(ctx, procedureID); err != nil {
		return nil, apiError(err)
	}
	cronExpr, timezone, err := validateScheduleTimes(in.Body.CronExpr, in.Body.Timezone)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	overlap := store.ScheduleOverlapPolicy(strings.TrimSpace(in.Body.OverlapPolicy))
	if overlap == "" {
		overlap = store.ScheduleOverlapSkip
	}
	if overlap != store.ScheduleOverlapSkip && overlap != store.ScheduleOverlapQueue {
		return nil, huma.Error400BadRequest("overlap_policy must be skip or queue")
	}
	enabled := true
	if in.Body.Enabled != nil {
		enabled = *in.Body.Enabled
	}
	schedule, err := s.store.CreateSchedule(ctx, store.CreateScheduleParams{
		Name: name, ProcedureID: procedureID, CronExpr: cronExpr, Timezone: timezone,
		OverlapPolicy: overlap, Enabled: enabled,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleUpsert(ctx, schedule)
	return &scheduleOutput{Body: toScheduleResponse(schedule)}, nil
}

func (s *Server) updateSchedule(ctx context.Context, in *updateScheduleInput) (*scheduleOutput, error) {
	current, err := s.store.GetSchedule(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	params := store.UpdateScheduleParams{
		Name: trimmedPointer(in.Body.Name), ProcedureID: trimmedPointer(in.Body.ProcedureID),
		Enabled: in.Body.Enabled,
	}
	if in.Body.ProcedureID != nil {
		procedureID, err := requiredText("procedure_id", *in.Body.ProcedureID)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if _, err := s.store.GetProcedure(ctx, procedureID); err != nil {
			return nil, apiError(err)
		}
		params.ProcedureID = &procedureID
	}
	if in.Body.OverlapPolicy != nil {
		overlap := store.ScheduleOverlapPolicy(strings.TrimSpace(*in.Body.OverlapPolicy))
		if overlap != store.ScheduleOverlapSkip && overlap != store.ScheduleOverlapQueue {
			return nil, huma.Error400BadRequest("overlap_policy must be skip or queue")
		}
		params.OverlapPolicy = &overlap
	}
	if in.Body.CronExpr != nil || in.Body.Timezone != nil {
		cronExpr := current.CronExpr
		if in.Body.CronExpr != nil {
			cronExpr = *in.Body.CronExpr
		}
		timezone := current.Timezone
		if in.Body.Timezone != nil {
			timezone = *in.Body.Timezone
		}
		validatedCron, validatedTimezone, err := validateScheduleTimes(cronExpr, timezone)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.CronExpr = &validatedCron
		params.Timezone = &validatedTimezone
	}
	updated, err := s.store.UpdateSchedule(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleUpsert(ctx, updated)
	return &scheduleOutput{Body: toScheduleResponse(updated)}, nil
}

func (s *Server) deleteSchedule(ctx context.Context, in *scheduleIDInput) (*deleteOutput, error) {
	if err := s.store.DeleteSchedule(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	if s.schedules != nil {
		if err := s.schedules.DeleteSchedule(ctx, in.ID); err != nil && !errors.Is(err, scheduler.ErrNotStarted) {
			s.logger.Error("scheduler: delete schedule failed", "schedule_id", in.ID, "error", err)
		}
	}
	return &deleteOutput{}, nil
}

func (s *Server) notifyScheduleUpsert(ctx context.Context, schedule *store.Schedule) {
	if s.schedules == nil || schedule == nil {
		return
	}
	if err := s.schedules.UpsertSchedule(ctx, *schedule); err != nil && !errors.Is(err, scheduler.ErrNotStarted) {
		s.logger.Error("scheduler: upsert schedule failed", "schedule_id", schedule.ID, "error", err)
	}
}
