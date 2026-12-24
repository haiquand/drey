package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

const (
	defaultActivityPageSize = 20
	maxActivityPageSize     = 100
)

type activityRunItemResponse struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	Status         string     `json:"status"`
	Operation      string     `json:"operation"`
	TargetType     string     `json:"target_type"`
	TargetID       string     `json:"target_id"`
	TargetName     string     `json:"target_name"`
	BackupID       *string    `json:"backup_id"`
	JobID          *string    `json:"job_id"`
	RunNumber      *int       `json:"run_number"`
	HasLog         bool       `json:"has_log"`
	Cancelable     bool       `json:"cancelable"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	Error          string     `json:"error"`
	StepsCount     int        `json:"steps_count"`
	StepOperations []string   `json:"step_operations"`
}

type activityRunListResponse struct {
	Items    []activityRunItemResponse `json:"items"`
	Total    int                       `json:"total"`
	Page     int                       `json:"page"`
	PageSize int                       `json:"page_size"`
}

type activityRunListOutput struct{ Body activityRunListResponse }

type listActivityRunsInput struct {
	Kind     string `query:"kind" doc:"Filter by kind: all, backups, jobs or maintenance (default all)"`
	Status   string `query:"status" doc:"Filter by status: all, running, failed or warnings (default all)"`
	Query    string `query:"q" doc:"Case-insensitive search over target name/id and operation"`
	Page     string `query:"page" doc:"1-based page number (default 1)"`
	PageSize string `query:"page_size" doc:"Page size (1-100, default 20)"`
}

func (s *Server) registerActivityOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listActivityRuns",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/activity/runs",
		Summary:     "List unified top-level Activity runs (runs + job runs)",
		Description: "Merges top-level runs (excluding runs referenced by job_step_runs) with job runs. " +
			"Job step child runs never appear as separate top-level rows. Supports kind/status/q filtering and page/page_size pagination.",
		Tags: []string{"activity", "runs"},
	}, s.listActivityRuns)
}

func parseActivityPositiveInt(name, raw string, fallback int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	if value < 1 {
		return 0, fmt.Errorf("%s must be at least 1", name)
	}
	return value, nil
}

func (s *Server) listActivityRuns(ctx context.Context, in *listActivityRunsInput) (*activityRunListOutput, error) {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		kind = store.ActivityKindAll
	}
	switch kind {
	case store.ActivityKindAll, store.ActivityKindBackups, store.ActivityKindJobs, store.ActivityKindMaintenance:
	default:
		return nil, huma.Error400BadRequest("kind must be all, backups, jobs or maintenance")
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = store.ActivityStatusAll
	}
	switch status {
	case store.ActivityStatusAll, store.ActivityStatusRunning, store.ActivityStatusFailed, store.ActivityStatusWarnings:
	default:
		return nil, huma.Error400BadRequest("status must be all, running, failed or warnings")
	}
	page, err := parseActivityPositiveInt("page", in.Page, 1)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	pageSize, err := parseActivityPositiveInt("page_size", in.PageSize, defaultActivityPageSize)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if pageSize > maxActivityPageSize {
		return nil, huma.Error400BadRequest(fmt.Sprintf("page_size must be between 1 and %d", maxActivityPageSize))
	}
	rows, total, err := s.store.ListActivityRuns(ctx, store.ActivityRunFilter{
		Kind:     kind,
		Status:   status,
		Query:    in.Query,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, apiError(err)
	}
	items := make([]activityRunItemResponse, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		cancelable := false
		switch row.Kind {
		case "job":
			cancelable = row.Status == string(store.JobRunRunning) ||
				row.Status == string(store.JobRunWaitingApproval)
		default:
			cancelable = row.Status == string(store.RunStatusRunning) && s.isCancelable(row.ID)
		}
		steps := row.StepOperations
		if steps == nil {
			steps = []string{}
		}
		items = append(items, activityRunItemResponse{
			ID:             row.ID,
			Kind:           row.Kind,
			Status:         row.Status,
			Operation:      row.Operation,
			TargetType:     row.TargetType,
			TargetID:       row.TargetID,
			TargetName:     row.TargetName,
			BackupID:       row.BackupID,
			JobID:          row.JobID,
			RunNumber:      row.RunNumber,
			HasLog:         row.HasLog,
			Cancelable:     cancelable,
			StartedAt:      row.StartedAt,
			FinishedAt:     row.FinishedAt,
			Error:          row.ErrorMsg,
			StepsCount:     row.StepsCount,
			StepOperations: steps,
		})
	}
	return &activityRunListOutput{Body: activityRunListResponse{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}}, nil
}
