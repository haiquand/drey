package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// repositoryResponse is the only representation of a repository that leaves the
// process. Password is always masked and the sealed ciphertext is never exposed.
type repositoryResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Location  string    `json:"location"`
	ManagedBy string    `json:"managed_by"`
	Origin    string    `json:"origin"`
	Password  string    `json:"password"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type repositoryListResponse struct {
	Repositories []repositoryResponse `json:"repositories"`
}

func toRepositoryResponse(repository *store.Repository) repositoryResponse {
	return repositoryResponse{
		ID:        repository.ID,
		Name:      repository.Name,
		Type:      string(repository.Type),
		Location:  repository.Location,
		ManagedBy: repository.ManagedBy,
		Origin:    string(repository.Origin),
		Password:  maskedPassword,
		CreatedAt: repository.CreatedAt,
		UpdatedAt: repository.UpdatedAt,
	}
}

type createRepositoryRequest struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Location  string `json:"location"`
	ManagedBy string `json:"managed_by"`
	Origin    string `json:"origin"`
	Password  string `json:"password"`
}

type updateRepositoryRequest struct {
	Name      *string `json:"name"`
	Location  *string `json:"location"`
	ManagedBy *string `json:"managed_by"`
	Password  *string `json:"password"`
}

func (s *Server) handleListRepositories(w http.ResponseWriter, r *http.Request) {
	repositories, err := s.store.ListRepositories(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]repositoryResponse, 0, len(repositories))
	for i := range repositories {
		out = append(out, toRepositoryResponse(&repositories[i]))
	}
	writeJSON(w, http.StatusOK, repositoryListResponse{Repositories: out})
}

func (s *Server) handleGetRepository(w http.ResponseWriter, r *http.Request) {
	repository, err := s.store.GetRepository(r.Context(), chi.URLParam(r, "repoID"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRepositoryResponse(repository))
}

// handleCreateRepository creates a repository record. With origin "init" restic
// initialises a brand new repository, with origin "attach" an existing local
// repository is verified and adopted. The record is only persisted after restic
// succeeded, so a failed init/attach leaves no half-configured row behind.
func (s *Server) handleCreateRepository(w http.ResponseWriter, r *http.Request) {
	var req createRepositoryRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	name, err := validateRepositoryName(req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(req.Password) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "password must not be empty")
		return
	}
	repoType := store.RepoType(strings.TrimSpace(req.Type))
	if repoType != store.RepoTypeLocal && repoType != store.RepoTypeREST {
		writeError(w, http.StatusBadRequest, "invalid_request", `type must be "local" or "rest"`)
		return
	}
	origin := store.RepoOrigin(strings.TrimSpace(req.Origin))
	if origin != store.RepoOriginInit && origin != store.RepoOriginAttach {
		writeError(w, http.StatusBadRequest, "invalid_request", `origin must be "init" or "attach"`)
		return
	}
	// The location rules depend on the type, so this runs after both are known.
	location, err := validateRepositoryLocation(repoType, req.Location)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	// Fail fast on a duplicate name instead of initialising a repository that can
	// never be recorded.
	if _, err := s.store.GetRepositoryByName(r.Context(), name); err == nil {
		writeError(w, http.StatusConflict, "conflict", "repository name is already in use")
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		writeStoreError(w, err)
		return
	}

	resticRepo := core.Repository{Location: location, Password: req.Password}
	switch origin {
	case store.RepoOriginInit:
		if _, err := s.restic.Init(r.Context(), resticRepo, core.InitOptions{}); err != nil {
			writeResticError(w, err, []byte(req.Password))
			return
		}
	case store.RepoOriginAttach:
		if _, err := s.restic.VerifyExisting(r.Context(), resticRepo); err != nil {
			writeResticError(w, err, []byte(req.Password))
			return
		}
	}

	created, err := s.store.CreateRepository(r.Context(), store.CreateRepositoryParams{
		Name:      name,
		Type:      repoType,
		Location:  location,
		ManagedBy: strings.TrimSpace(req.ManagedBy),
		Origin:    origin,
		Password:  []byte(req.Password),
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	// Drop any handler cached for a previously deleted repository of this name.
	s.invalidateRepo(created.Name)
	writeJSON(w, http.StatusCreated, toRepositoryResponse(created))
}

// handleUpdateRepository applies a partial update and evicts the cached protocol
// handlers for both the old and the new name.
func (s *Server) handleUpdateRepository(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "repoID")
	current, err := s.store.GetRepository(r.Context(), repoID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var req updateRepositoryRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	params := store.UpdateRepositoryParams{
		ManagedBy: trimmedPointer(req.ManagedBy),
	}
	if req.Name != nil {
		name, err := validateRepositoryName(*req.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		params.Name = &name
	}
	if req.Location != nil {
		location, err := validateRepositoryLocation(current.Type, *req.Location)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		params.Location = &location
	}
	if req.Password != nil {
		if strings.TrimSpace(*req.Password) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "password must not be empty")
			return
		}
		params.Password = []byte(*req.Password)
	}

	updated, err := s.store.UpdateRepository(r.Context(), repoID, params)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.invalidateRepo(current.Name)
	if updated.Name != current.Name {
		s.invalidateRepo(updated.Name)
	}
	writeJSON(w, http.StatusOK, toRepositoryResponse(updated))
}

// handleDeleteRepository deletes a repository (tokens, plans and runs cascade)
// and evicts its cached protocol handlers.
func (s *Server) handleDeleteRepository(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "repoID")
	repository, err := s.store.GetRepository(r.Context(), repoID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.DeleteRepository(r.Context(), repoID); err != nil {
		writeStoreError(w, err)
		return
	}
	s.invalidateRepo(repository.Name)
	w.WriteHeader(http.StatusNoContent)
}

func requiredText(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New(field + " must not be empty")
	}
	return trimmed, nil
}

func trimmedPointer(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	return &trimmed
}
