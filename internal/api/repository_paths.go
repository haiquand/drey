package api

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

type validateRepositoryPathRequest struct {
	Path     string `json:"path,omitempty" doc:"Local path to inspect"`
	Location string `json:"location,omitempty" doc:"Alias for path"`
	Type     string `json:"type,omitempty" doc:"Repository type (only local is supported)"`
	Origin   string `json:"origin,omitempty" doc:"Preflight for init or attach"`
}

type validateRepositoryPathResponse struct {
	Path               string `json:"path"`
	Type               string `json:"type"`
	Origin             string `json:"origin,omitempty"`
	State              string `json:"state"`
	Exists             bool   `json:"exists"`
	IsDirectory        bool   `json:"is_directory"`
	IsEmpty            bool   `json:"is_empty"`
	IsResticRepository bool   `json:"is_restic_repository"`
	Valid              bool   `json:"valid"`
	ValidForInit       bool   `json:"valid_for_init"`
	ValidForAttach     bool   `json:"valid_for_attach"`
	SuggestedName      string `json:"suggested_name,omitempty"`
	Warning            string `json:"warning,omitempty"`
	Message            string `json:"message"`
}

type validateRepositoryPathOutput struct {
	Body validateRepositoryPathResponse
}

func (s *Server) validateRepositoryPath(_ context.Context, in *struct {
	Body validateRepositoryPathRequest
}) (*validateRepositoryPathOutput, error) {
	raw := strings.TrimSpace(in.Body.Path)
	if raw == "" {
		raw = strings.TrimSpace(in.Body.Location)
	}
	repoType := store.RepoType(strings.TrimSpace(in.Body.Type))
	if repoType == "" {
		repoType = store.RepoTypeLocal
	}
	if repoType != store.RepoTypeLocal {
		return nil, huma.Error400BadRequest("validate-path only supports local repositories")
	}
	location, err := validateRepositoryLocation(repoType, raw)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	origin := strings.TrimSpace(in.Body.Origin)
	if origin != "" && origin != string(store.RepoOriginInit) && origin != string(store.RepoOriginAttach) {
		return nil, huma.Error400BadRequest(`origin must be "init" or "attach"`)
	}

	info, err := core.InspectLocalRepositoryPath(location)
	if err != nil {
		return nil, huma.Error400BadRequest("cannot inspect repository path")
	}
	return &validateRepositoryPathOutput{Body: toValidateRepositoryPathResponse(info, string(repoType), origin)}, nil
}

func toValidateRepositoryPathResponse(info core.LocalRepositoryPathInfo, repoType, origin string) validateRepositoryPathResponse {
	response := validateRepositoryPathResponse{
		Path:               info.Path,
		Type:               repoType,
		Origin:             origin,
		State:              string(info.State),
		Exists:             info.Exists,
		IsDirectory:        info.IsDirectory,
		IsEmpty:            info.IsEmpty,
		IsResticRepository: info.IsResticRepository,
		SuggestedName:      info.SuggestedName,
	}
	switch info.State {
	case core.RepositoryPathMissing:
		response.ValidForInit = true
		response.Message = "path does not exist and is safe for init"
	case core.RepositoryPathEmptyDir:
		response.ValidForInit = true
		response.Message = "directory is empty and safe for init"
	case core.RepositoryPathResticRepository:
		response.ValidForAttach = true
		response.Message = "path is an existing restic repository; use origin=attach to adopt it"
	case core.RepositoryPathNonEmptyDir:
		response.Warning = "directory already contains other files; continuing may affect existing data"
		response.Message = "directory is not empty; choose an empty directory or attach an existing restic repository"
	case core.RepositoryPathNotDirectory:
		response.Message = "path exists but is not a directory"
	}
	response.Valid = response.ValidForInit || response.ValidForAttach
	switch origin {
	case string(store.RepoOriginInit):
		response.Valid = response.ValidForInit
	case string(store.RepoOriginAttach):
		response.Valid = response.ValidForAttach
	}
	return response
}

// validateInitDirectory enforces the local init safety rule: initialise only a
// missing path or an empty directory. Existing restic repositories must be
// attached, and non-empty directories are refused to avoid clobbering data.
func validateInitDirectory(location string) error {
	info, err := core.InspectLocalRepositoryPath(location)
	if err != nil {
		return huma.Error400BadRequest("cannot inspect repository location")
	}
	switch info.State {
	case core.RepositoryPathMissing, core.RepositoryPathEmptyDir:
		return nil
	case core.RepositoryPathResticRepository:
		return huma.Error409Conflict("location is already a restic repository; use origin \"attach\" to adopt it")
	case core.RepositoryPathNonEmptyDir:
		return huma.Error409Conflict("directory already contains other files; continuing may affect existing data")
	case core.RepositoryPathNotDirectory:
		return huma.Error400BadRequest("location exists but is not a directory")
	default:
		return huma.Error400BadRequest("location is not safe for init")
	}
}
