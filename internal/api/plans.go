package api

import (
	"time"

	"github.com/haiquand/drey/internal/store"
)

type planResponse struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	RepoID    string            `json:"repo_id,omitempty"`
	Sources   []string          `json:"sources"`
	Excludes  []string          `json:"excludes"`
	Tags      []string          `json:"tags"`
	Retention map[string]any    `json:"retention"`
	Schedule  *scheduleResponse `json:"schedule,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type planListResponse struct {
	Plans []planResponse `json:"plans"`
}

type createPlanRequest struct {
	Name      string           `json:"name"`
	RepoID    string           `json:"repo_id,omitempty"`
	Sources   []string         `json:"sources,omitempty"`
	Excludes  []string         `json:"excludes,omitempty"`
	Tags      []string         `json:"tags,omitempty"`
	Retention map[string]any   `json:"retention,omitempty"`
	Schedule  *scheduleRequest `json:"schedule,omitempty"`
}

type updatePlanRequest struct {
	Name      *string          `json:"name,omitempty"`
	RepoID    *string          `json:"repo_id,omitempty"`
	Sources   *[]string        `json:"sources,omitempty"`
	Excludes  *[]string        `json:"excludes,omitempty"`
	Tags      *[]string        `json:"tags,omitempty"`
	Retention *map[string]any  `json:"retention,omitempty"`
	Schedule  *scheduleRequest `json:"schedule,omitempty"`
}

func toPlanResponse(plan *store.Plan) planResponse {
	return planResponse{
		ID:        plan.ID,
		Name:      plan.Name,
		RepoID:    plan.RepoID,
		Sources:   plan.Sources,
		Excludes:  plan.Excludes,
		Tags:      plan.Tags,
		Retention: plan.Retention,
		Schedule:  toScheduleResponse(&plan.Schedule),
		CreatedAt: plan.CreatedAt,
		UpdatedAt: plan.UpdatedAt,
	}
}
