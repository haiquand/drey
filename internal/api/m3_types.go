package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/robfig/cron/v3"

	"github.com/haiquand/drey/internal/core/procedure"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
)

// ProcedureRuntime starts, cancels and resolves procedure executions. The
// cmd/server wiring provides the concrete engine, approval broker and state
// adapters; API tests can substitute a fake.
type ProcedureRuntime interface {
	StartProcedureRun(ctx context.Context, run *store.ProcedureRun, proc *store.Procedure) error
	CancelProcedureRun(ctx context.Context, runID string) error
	ApproveProcedureStep(ctx context.Context, runID, stepID, actor string) error
	RejectProcedureStep(ctx context.Context, runID, stepID, actor, reason string) error
}

// ScheduleNotifier receives hot schedule changes after persistence. The
// scheduler rescans the embedded plan/procedure schedules on Reload.
type ScheduleNotifier interface {
	Reload(ctx context.Context) error
}

// HookTester performs a synchronous hook test without exposing secrets.
type HookTester interface {
	TestHook(ctx context.Context, hookID string) (hooks.Result, error)
}

var (
	_ ScheduleNotifier = (*scheduler.Scheduler)(nil)
	_ HookTester       = (*hooks.Dispatcher)(nil)
)

type procedureResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Mode       string            `json:"mode"`
	Definition map[string]any    `json:"definition"`
	Hooks      map[string]any    `json:"hooks"`
	Schedule   *scheduleResponse `json:"schedule,omitempty"`
	ManagedBy  string            `json:"managed_by"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type procedureListResponse struct {
	Procedures []procedureResponse `json:"procedures"`
}

type createProcedureRequest struct {
	Name       string           `json:"name"`
	Mode       string           `json:"mode"`
	Definition map[string]any   `json:"definition"`
	Hooks      map[string]any   `json:"hooks,omitempty"`
	Schedule   *scheduleRequest `json:"schedule,omitempty"`
	ManagedBy  string           `json:"managed_by,omitempty"`
}

type updateProcedureRequest struct {
	Name       *string          `json:"name,omitempty"`
	Mode       *string          `json:"mode,omitempty"`
	Definition *map[string]any  `json:"definition,omitempty"`
	Hooks      *map[string]any  `json:"hooks,omitempty"`
	Schedule   *scheduleRequest `json:"schedule,omitempty"`
	ManagedBy  *string          `json:"managed_by,omitempty"`
}

func toProcedureResponse(proc *store.Procedure) procedureResponse {
	return procedureResponse{
		ID:         proc.ID,
		Name:       proc.Name,
		Mode:       string(proc.Mode),
		Definition: proc.Definition,
		Hooks:      proc.Hooks,
		Schedule:   toScheduleResponse(&proc.Schedule),
		ManagedBy:  proc.ManagedBy,
		CreatedAt:  proc.CreatedAt,
		UpdatedAt:  proc.UpdatedAt,
	}
}

type procedureRunTriggerResponse struct {
	ProcedureRunID string `json:"procedure_run_id"`
}

type procedureRunResponse struct {
	ID          string                      `json:"id"`
	ProcedureID *string                     `json:"procedure_id,omitempty"`
	ScheduleID  *string                     `json:"schedule_id,omitempty"`
	Trigger     string                      `json:"trigger"`
	Status      string                      `json:"status"`
	ErrorMsg    string                      `json:"error_msg,omitempty"`
	Warnings    []store.ProcedureRunWarning `json:"warnings"`
	StartedAt   time.Time                   `json:"started_at"`
	FinishedAt  *time.Time                  `json:"finished_at,omitempty"`
	Steps       []procedureStepRunResponse  `json:"steps"`
}

type procedureRunListResponse struct {
	Runs []procedureRunResponse `json:"runs"`
}

type procedureStepRunResponse struct {
	ID               string         `json:"id"`
	ProcedureRunID   string         `json:"procedure_run_id"`
	StepID           string         `json:"step_id"`
	Action           string         `json:"action"`
	Status           string         `json:"status"`
	Attempt          int            `json:"attempt"`
	RunID            *string        `json:"run_id,omitempty"`
	Output           map[string]any `json:"output"`
	ApprovalDeadline *time.Time     `json:"approval_deadline,omitempty"`
	ApprovedBy       string         `json:"approved_by,omitempty"`
	ErrorMsg         string         `json:"error_msg,omitempty"`
	StartedAt        *time.Time     `json:"started_at,omitempty"`
	FinishedAt       *time.Time     `json:"finished_at,omitempty"`
}

type scheduleResponse struct {
	Enabled       bool       `json:"enabled"`
	CronExpr      string     `json:"cron_expr"`
	Timezone      string     `json:"timezone"`
	OverlapPolicy string     `json:"overlap_policy"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
}

type scheduleRequest struct {
	Enabled       *bool      `json:"enabled,omitempty"`
	CronExpr      string     `json:"cron_expr,omitempty"`
	Timezone      string     `json:"timezone,omitempty"`
	OverlapPolicy string     `json:"overlap_policy,omitempty"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
}

func toScheduleResponse(schedule *store.Schedule) *scheduleResponse {
	if schedule == nil {
		return nil
	}
	if !schedule.Enabled && strings.TrimSpace(schedule.CronExpr) == "" &&
		schedule.LastRunAt == nil && schedule.NextRunAt == nil {
		return nil
	}
	return &scheduleResponse{
		Enabled:       schedule.Enabled,
		CronExpr:      schedule.CronExpr,
		Timezone:      schedule.Timezone,
		OverlapPolicy: string(schedule.OverlapPolicy),
		LastRunAt:     schedule.LastRunAt,
		NextRunAt:     schedule.NextRunAt,
	}
}

func scheduleFromRequest(kind string, request *scheduleRequest) (*store.Schedule, error) {
	if request == nil {
		return nil, nil
	}
	enabled := strings.TrimSpace(request.CronExpr) != ""
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	if !enabled && strings.TrimSpace(request.CronExpr) == "" {
		return &store.Schedule{Enabled: false, LastRunAt: request.LastRunAt, NextRunAt: request.NextRunAt}, nil
	}
	cronExpr, timezone, err := validateScheduleTimes(request.CronExpr, request.Timezone)
	if err != nil {
		return nil, fmt.Errorf("%s schedule: %w", kind, err)
	}
	overlap := store.ScheduleOverlapPolicy(strings.TrimSpace(request.OverlapPolicy))
	if overlap == "" {
		overlap = store.ScheduleOverlapSkip
	}
	if overlap != store.ScheduleOverlapSkip && overlap != store.ScheduleOverlapQueue {
		return nil, fmt.Errorf("%s schedule overlap_policy must be skip or queue", kind)
	}
	schedule := &store.Schedule{
		Enabled:       enabled,
		CronExpr:      cronExpr,
		Timezone:      timezone,
		OverlapPolicy: overlap,
		LastRunAt:     request.LastRunAt,
		NextRunAt:     request.NextRunAt,
	}
	return schedule, nil
}

func scheduleRequestEmpty(request *scheduleRequest) bool {
	return request != nil && request.Enabled == nil &&
		strings.TrimSpace(request.CronExpr) == "" &&
		strings.TrimSpace(request.Timezone) == "" &&
		strings.TrimSpace(request.OverlapPolicy) == "" &&
		request.LastRunAt == nil && request.NextRunAt == nil
}

// mergeScheduleRequest overlays a partial schedule update on the stored
// schedule. Omitted fields keep their current values; an explicitly empty
// object clears the embedded schedule.
func mergeScheduleRequest(existing store.Schedule, request *scheduleRequest) *scheduleRequest {
	if request == nil || scheduleRequestEmpty(request) {
		return request
	}
	merged := &scheduleRequest{
		CronExpr:      existing.CronExpr,
		Timezone:      existing.Timezone,
		OverlapPolicy: string(existing.OverlapPolicy),
		LastRunAt:     existing.LastRunAt,
		NextRunAt:     existing.NextRunAt,
	}
	enabled := existing.Enabled
	if !enabled && strings.TrimSpace(existing.CronExpr) == "" &&
		strings.TrimSpace(request.CronExpr) != "" && request.Enabled == nil {
		enabled = true
	}
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	merged.Enabled = &enabled
	if strings.TrimSpace(request.CronExpr) != "" {
		merged.CronExpr = request.CronExpr
	}
	if strings.TrimSpace(request.Timezone) != "" {
		merged.Timezone = request.Timezone
	}
	if strings.TrimSpace(request.OverlapPolicy) != "" {
		merged.OverlapPolicy = request.OverlapPolicy
	}
	if request.LastRunAt != nil {
		merged.LastRunAt = request.LastRunAt
	}
	if request.NextRunAt != nil {
		merged.NextRunAt = request.NextRunAt
	}
	return merged
}

type hookResponse struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Config    map[string]any `json:"config"`
	HasSecret bool           `json:"has_secret"`
	Enabled   bool           `json:"enabled"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type hookListResponse struct {
	Hooks []hookResponse `json:"hooks"`
}

type createHookRequest struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Config  map[string]any `json:"config"`
	Secret  *string        `json:"secret,omitempty"`
	Enabled *bool          `json:"enabled,omitempty"`
}

type updateHookRequest struct {
	Name    *string         `json:"name,omitempty"`
	Type    *string         `json:"type,omitempty"`
	Config  *map[string]any `json:"config,omitempty"`
	Secret  *string         `json:"secret,omitempty"`
	Enabled *bool           `json:"enabled,omitempty"`
}

type hookTestResponse struct {
	StatusCode int   `json:"status_code"`
	DurationMS int64 `json:"duration_ms"`
}

func toHookResponse(hook *store.Hook) hookResponse {
	return hookResponse{
		ID: hook.ID, Name: hook.Name, Type: string(hook.Type), Config: hook.Config,
		HasSecret: hook.HasSecret, Enabled: hook.Enabled, CreatedAt: hook.CreatedAt, UpdatedAt: hook.UpdatedAt,
	}
}

func (s *Server) notifyScheduleReload(ctx context.Context) {
	if s.schedules == nil {
		return
	}
	if err := s.schedules.Reload(ctx); err != nil && !errors.Is(err, scheduler.ErrNotStarted) {
		s.logger.Error("scheduler: reload schedules failed", "error", err)
	}
}

var scheduleParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func validateScheduleTimes(cronExpr, timezone string) (string, string, error) {
	cronExpr = strings.TrimSpace(cronExpr)
	if cronExpr == "" {
		return "", "", fmt.Errorf("cron_expr must not be empty")
	}
	if strings.HasPrefix(strings.ToUpper(cronExpr), "CRON_TZ=") {
		return "", "", fmt.Errorf("cron_expr must not contain CRON_TZ; use the timezone field")
	}
	if _, err := scheduleParser.Parse(cronExpr); err != nil {
		return "", "", fmt.Errorf("cron_expr must be a valid 5-field cron expression: %v", err)
	}
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return "", "", fmt.Errorf("timezone %q is not a valid IANA timezone", timezone)
	}
	return cronExpr, loc.String(), nil
}

func validateProcedureDefinition(mode store.ProcedureMode, definition map[string]any) error {
	if !modeValid(mode) {
		return fmt.Errorf("mode must be graph or stages")
	}
	if _, err := procedure.Compile(procedure.Mode(mode), definition); err != nil {
		return fmt.Errorf("invalid procedure definition: %w", err)
	}
	return nil
}

func modeValid(mode store.ProcedureMode) bool {
	return mode == store.ProcedureModeGraph || mode == store.ProcedureModeStages
}

func mapStringIDs(value any) []string {
	var ids []string
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				ids = append(ids, strings.TrimSpace(text))
			}
		}
	case []string:
		for _, text := range typed {
			if strings.TrimSpace(text) != "" {
				ids = append(ids, strings.TrimSpace(text))
			}
		}
	case string:
		if strings.TrimSpace(typed) != "" {
			ids = append(ids, strings.TrimSpace(typed))
		}
	}
	return ids
}

func hookIDsFor(procedureHooks map[string]any, trigger string) []string {
	if procedureHooks == nil {
		return nil
	}
	return mapStringIDs(procedureHooks[trigger])
}

func hookValidationError(err error) error {
	if errors.Is(err, hooks.ErrInvalidConfig) || errors.Is(err, hooks.ErrUnsupportedMethod) ||
		errors.Is(err, hooks.ErrUnsupportedScheme) || errors.Is(err, hooks.ErrMissingHost) ||
		errors.Is(err, hooks.ErrURLCredentials) || errors.Is(err, hooks.ErrInvalidHeader) {
		return humaError400(err.Error())
	}
	return nil
}

func humaError400(message string) error { return huma.Error400BadRequest(message) }
