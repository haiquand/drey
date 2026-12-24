package api

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type sourceResponse struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Paths        []string  `json:"paths"`
	Excludes     []string  `json:"excludes"`
	MissingPaths []string  `json:"missing_paths,omitempty"`
	ManagedBy    string    `json:"managed_by"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type sourceListResponse struct {
	Sources []sourceResponse `json:"sources"`
}

type createSourceRequest struct {
	Name      string   `json:"name,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Excludes  []string `json:"excludes,omitempty"`
	ManagedBy string   `json:"managed_by,omitempty"`
}

type updateSourceRequest struct {
	Name      *string   `json:"name,omitempty"`
	Paths     *[]string `json:"paths,omitempty"`
	Excludes  *[]string `json:"excludes,omitempty"`
	ManagedBy *string   `json:"managed_by,omitempty"`
}

type sourceIDInput struct {
	ID string `path:"id" doc:"Source id"`
}

type sourceOutput struct{ Body sourceResponse }
type sourceListOutput struct{ Body sourceListResponse }
type createSourceInput struct{ Body createSourceRequest }
type updateSourceInput struct {
	ID   string `path:"id" doc:"Source id"`
	Body updateSourceRequest
}

func toSourceResponse(source *store.Source) sourceResponse {
	paths := source.Paths
	if paths == nil {
		paths = []string{}
	}
	excludes := source.Excludes
	if excludes == nil {
		excludes = []string{}
	}
	return sourceResponse{
		ID:        source.ID,
		Name:      source.Name,
		Paths:     paths,
		Excludes:  excludes,
		ManagedBy: source.ManagedBy,
		CreatedAt: source.CreatedAt,
		UpdatedAt: source.UpdatedAt,
	}
}

func validateSourcePaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errPathsRequired
	}
	// Source definitions may be consumed by remote Agents on another OS, so a
	// source accepts POSIX or Windows absolute paths. Local backups still
	// revalidate the bound paths with local-only rules before execution.
	return validateBackupSourcesMode(paths, true)
}

func (s *Server) registerSourceOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listSources",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/sources",
		Summary:     "List backup sources",
		Tags:        []string{"sources"},
	}, s.listSources)
	huma.Register(api, huma.Operation{
		OperationID: "getSource",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/sources/{id}",
		Summary:     "Get one backup source",
		Tags:        []string{"sources"},
	}, s.getSource)
	huma.Register(api, huma.Operation{
		OperationID:   "createSource",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/sources",
		Summary:       "Create a backup source",
		Tags:          []string{"sources"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createSource)
	huma.Register(api, huma.Operation{
		OperationID:  "updateSource",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/sources/{id}",
		Summary:      "Update a backup source",
		Tags:         []string{"sources"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateSource)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteSource",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/sources/{id}",
		Summary:       "Delete a backup source",
		Tags:          []string{"sources"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteSource)
}

func (s *Server) listSources(ctx context.Context, _ *struct{}) (*sourceListOutput, error) {
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]sourceResponse, 0, len(sources))
	for i := range sources {
		out = append(out, toSourceResponse(&sources[i]))
	}
	return &sourceListOutput{Body: sourceListResponse{Sources: out}}, nil
}

// missingSourcePaths performs a best-effort local existence check for source
// paths. It only reports paths that stat as non-existent; permission or other
// transient stat failures are ignored so a detail read never fails because of
// host filesystem quirks. Remote agents may legitimately use paths that do not
// exist on the server host, so callers must treat this as a soft hint only.
func missingSourcePaths(paths []string) []string {
	var missing []string
	for _, path := range paths {
		if _, statErr := os.Stat(path); statErr != nil && os.IsNotExist(statErr) {
			missing = append(missing, path)
		}
	}
	return missing
}

func (s *Server) getSource(ctx context.Context, in *sourceIDInput) (*sourceOutput, error) {
	source, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	response := toSourceResponse(source)
	response.MissingPaths = missingSourcePaths(source.Paths)
	return &sourceOutput{Body: response}, nil
}

func (s *Server) createSource(ctx context.Context, in *createSourceInput) (*sourceOutput, error) {
	managedBy, err := validateUICreateManagedBy(in.Body.ManagedBy)
	if err != nil {
		return nil, err
	}
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	paths, err := validateSourcePaths(in.Body.Paths)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	excludes, err := validateBackupExcludes(in.Body.Excludes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	created, err := s.store.CreateSource(ctx, store.CreateSourceParams{
		Name: name, Paths: paths, Excludes: excludes, ManagedBy: managedBy,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &sourceOutput{Body: toSourceResponse(created)}, nil
}

func (s *Server) updateSource(ctx context.Context, in *updateSourceInput) (*sourceOutput, error) {
	current, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("source", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	params := store.UpdateSourceParams{}
	if in.Body.Name != nil {
		name, err := requiredText("name", *in.Body.Name)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Name = &name
	}
	if in.Body.Paths != nil {
		paths, err := validateSourcePaths(*in.Body.Paths)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Paths = &paths
	}
	if in.Body.Excludes != nil {
		excludes, err := validateBackupExcludes(*in.Body.Excludes)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Excludes = &excludes
	}
	if in.Body.ManagedBy != nil {
		managedBy, err := validateUIUpdateManagedBy(*in.Body.ManagedBy)
		if err != nil {
			return nil, err
		}
		if managedBy == "" {
			return nil, huma.Error400BadRequest("managed_by must not be empty")
		}
		params.ManagedBy = &managedBy
	}
	updated, err := s.store.UpdateSource(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	return &sourceOutput{Body: toSourceResponse(updated)}, nil
}

func (s *Server) deleteSource(ctx context.Context, in *sourceIDInput) (*deleteOutput, error) {
	current, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("source", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if err := s.store.DeleteSource(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	return &deleteOutput{}, nil
}
