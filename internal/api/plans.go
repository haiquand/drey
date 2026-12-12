package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/store"
)

type planResponse struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	RepoID    string         `json:"repo_id"`
	Sources   []string       `json:"sources"`
	Excludes  []string       `json:"excludes"`
	Tags      []string       `json:"tags"`
	Retention map[string]any `json:"retention"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type planListResponse struct {
	Plans []planResponse `json:"plans"`
}

type createPlanRequest struct {
	Name      string         `json:"name"`
	RepoID    string         `json:"repo_id"`
	Sources   []string       `json:"sources"`
	Excludes  []string       `json:"excludes"`
	Tags      []string       `json:"tags"`
	Retention map[string]any `json:"retention"`
}

type updatePlanRequest struct {
	Name      *string         `json:"name"`
	RepoID    *string         `json:"repo_id"`
	Sources   *[]string       `json:"sources"`
	Excludes  *[]string       `json:"excludes"`
	Tags      *[]string       `json:"tags"`
	Retention *map[string]any `json:"retention"`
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
		CreatedAt: plan.CreatedAt,
		UpdatedAt: plan.UpdatedAt,
	}
}

func (s *Server) handleListPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := s.store.ListPlans(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]planResponse, 0, len(plans))
	for i := range plans {
		out = append(out, toPlanResponse(&plans[i]))
	}
	writeJSON(w, http.StatusOK, planListResponse{Plans: out})
}

func (s *Server) handleGetPlan(w http.ResponseWriter, r *http.Request) {
	plan, err := s.store.GetPlan(r.Context(), chi.URLParam(r, "planID"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toPlanResponse(plan))
}

func (s *Server) handleCreatePlan(w http.ResponseWriter, r *http.Request) {
	var req createPlanRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	name, err := requiredText("name", req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	repoID, err := requiredText("repo_id", req.RepoID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if _, err := s.store.GetRepository(r.Context(), repoID); err != nil {
		writeStoreError(w, err)
		return
	}
	sources, err := validatePlanSources(req.Sources)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	excludes, err := validatePlanExcludes(req.Excludes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	plan, err := s.store.CreatePlan(r.Context(), store.CreatePlanParams{
		Name:      name,
		RepoID:    repoID,
		Sources:   sources,
		Excludes:  excludes,
		Tags:      req.Tags,
		Retention: req.Retention,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toPlanResponse(plan))
}

func (s *Server) handleUpdatePlan(w http.ResponseWriter, r *http.Request) {
	var req updatePlanRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	planID := chi.URLParam(r, "planID")
	params := store.UpdatePlanParams{
		Name:      trimmedPointer(req.Name),
		RepoID:    trimmedPointer(req.RepoID),
		Tags:      req.Tags,
		Retention: req.Retention,
	}
	if req.Sources != nil {
		sources, err := validatePlanSources(*req.Sources)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		params.Sources = &sources
	}
	if req.Excludes != nil {
		excludes, err := validatePlanExcludes(*req.Excludes)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		params.Excludes = &excludes
	}
	plan, err := s.store.UpdatePlan(r.Context(), planID, params)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toPlanResponse(plan))
}

func (s *Server) handleDeletePlan(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeletePlan(r.Context(), chi.URLParam(r, "planID")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
