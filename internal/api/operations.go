package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// This file declares the typed Huma v2 operations that make up the /api/v1
// contract. The generated OpenAPI 3.1 document is what openapi-typescript
// consumes, so every request/response type is explicit here. The SSE stream
// (/api/v1/runs/{id}/events), /healthz and the /rest/ backend stay plain chi
// handlers because they are not JSON request/response endpoints.

// --- inputs/outputs ---------------------------------------------------------

type versionOutput struct{ Body versionResponse }

type repositoryIDInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
}

type repositoryOutput struct{ Body repositoryResponse }

type repositoryListOutput struct{ Body repositoryListResponse }

type createRepositoryInput struct {
	Body createRepositoryRequest
}

type updateRepositoryInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	Body   updateRepositoryRequest
}

type deleteRepositoryInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
}

type deleteOutput struct{}

type tokenListOutput struct{ Body tokenListResponse }

type tokenOutput struct{ Body tokenResponse }

type createTokenInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
	Body   createTokenRequest
}

type revokeTokenInput struct {
	RepoID  string `path:"repoID" doc:"Repository id"`
	TokenID string `path:"tokenID" doc:"Token id"`
}

type snapshotsInput struct {
	RepoID string `path:"repoID" doc:"Repository id"`
}

type snapshotsOutput struct{ Body snapshotListResponse }

type backupIDInput struct {
	BackupID string `path:"backupID" doc:"Backup id"`
}

type backupOutput struct{ Body backupResponse }

type backupListOutput struct{ Body backupListResponse }

type createBackupInput struct {
	Body createBackupRequest
}

type updateBackupInput struct {
	BackupID string `path:"backupID" doc:"Backup id"`
	Body     updateBackupRequest
}

type runIDInput struct {
	RunID string `path:"runID" doc:"Run id"`
}

type runOutput struct{ Body runResponse }

type runListOutput struct{ Body runListResponse }

type listRunsInput struct {
	BackupID string `query:"backup_id" doc:"Filter by backup id"`
	RepoID   string `query:"repo_id" doc:"Filter by repository id"`
	Status   string `query:"status" doc:"Filter by run status"`
	// Limit is parsed manually so invalid values keep the historical 400 status
	// instead of Huma's generic 422 for query validation.
	Limit string `query:"limit" doc:"Maximum number of runs (1-500, default 100)"`
}

// --- registration -----------------------------------------------------------

func (s *Server) registerOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getVersion",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/version",
		Summary:     "Control plane version",
		Tags:        []string{"meta"},
	}, s.getVersion)
	huma.Register(api, huma.Operation{
		OperationID: "getState",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/state",
		Summary:     "Control plane overview state",
		Tags:        []string{"meta"},
	}, s.getState)

	huma.Register(api, huma.Operation{
		OperationID: "listRepositories",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos",
		Summary:     "List repositories",
		Tags:        []string{"repositories"},
	}, s.listRepositories)
	huma.Register(api, huma.Operation{
		OperationID: "getRepository",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos/{repoID}",
		Summary:     "Get one repository",
		Tags:        []string{"repositories"},
	}, s.getRepository)
	huma.Register(api, huma.Operation{
		OperationID:   "createRepository",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos",
		Summary:       "Create (init) or adopt (attach) a repository",
		Tags:          []string{"repositories"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createRepository)
	huma.Register(api, huma.Operation{
		OperationID:  "updateRepository",
		Method:       http.MethodPatch,
		Path:         apiPrefix + "/repos/{repoID}",
		Summary:      "Update a repository",
		Tags:         []string{"repositories"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateRepository)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteRepository",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/repos/{repoID}",
		Summary:       "Delete a repository",
		Tags:          []string{"repositories"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteRepository)

	huma.Register(api, huma.Operation{
		OperationID:   "validateRepositoryPath",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/validate-path",
		Summary:       "Validate a local repository path for init or attach",
		Tags:          []string{"repositories"},
		MaxBodyBytes:  MaxRequestBodyBytes,
		DefaultStatus: http.StatusOK,
	}, s.validateRepositoryPath)

	huma.Register(api, huma.Operation{
		OperationID: "listRepoTokens",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos/{repoID}/tokens",
		Summary:     "List Agent tokens (masked)",
		Tags:        []string{"tokens"},
	}, s.listRepoTokens)
	huma.Register(api, huma.Operation{
		OperationID:   "createRepoToken",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/{repoID}/tokens",
		Summary:       "Create an append-only Agent token (drey_rp_, plaintext returned once)",
		Description:   "Repository tokens are always append-only. The optional append_only request field is accepted for backward compatibility and ignored.",
		Tags:          []string{"tokens"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createRepoToken)
	huma.Register(api, huma.Operation{
		OperationID:   "revokeRepoToken",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/repos/{repoID}/tokens/{tokenID}",
		Summary:       "Revoke an Agent token",
		Tags:          []string{"tokens"},
		DefaultStatus: http.StatusNoContent,
	}, s.revokeRepoToken)

	huma.Register(api, huma.Operation{
		OperationID: "listSnapshots",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos/{repoID}/snapshots",
		Summary:     "List restic snapshots",
		Tags:        []string{"snapshots"},
	}, s.listSnapshots)

	huma.Register(api, huma.Operation{
		OperationID: "listBackups",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/backups",
		Summary:     "List backups",
		Tags:        []string{"backups"},
	}, s.listBackups)
	huma.Register(api, huma.Operation{
		OperationID: "getBackup",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/backups/{backupID}",
		Summary:     "Get one backup",
		Description: "Returns the backup record with optional parent_job_run for its latest run " +
			"(job_id, job_name, job_run_id, run_number) when triggered by a Job step. The Backup detail " +
			"page loads full run history through GET /api/v1/runs?backup_id={backupID}; every run there " +
			"carries the same optional parent_job_run link.",
		Tags: []string{"backups"},
	}, s.getBackup)
	huma.Register(api, huma.Operation{
		OperationID:   "createBackup",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/backups",
		Summary:       "Create a backup",
		Tags:          []string{"backups"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createBackup)
	huma.Register(api, huma.Operation{
		OperationID:  "updateBackup",
		Method:       http.MethodPatch,
		Path:         apiPrefix + "/backups/{backupID}",
		Summary:      "Update a backup",
		Tags:         []string{"backups"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateBackup)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteBackup",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/backups/{backupID}",
		Summary:       "Delete a backup (its run history is kept)",
		Tags:          []string{"backups"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteBackup)
	huma.Register(api, huma.Operation{
		OperationID:   "startBackup",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/backups/{backupID}/backup",
		Summary:       "Start an asynchronous backup run",
		Tags:          []string{"runs"},
		DefaultStatus: http.StatusAccepted,
	}, s.startBackup)

	huma.Register(api, huma.Operation{
		OperationID: "listRuns",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/runs",
		Summary:     "List runs",
		Description: "Lists run history (including GET /runs?backup_id=... used by Backup detail). " +
			"Each run includes the optional parent_job_run link when it was triggered by a Job step.",
		Tags: []string{"runs"},
	}, s.listRuns)
	huma.Register(api, huma.Operation{
		OperationID: "getRun",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/runs/{runID}",
		Summary:     "Get one run",
		Description: "Returns one run with the optional parent_job_run (job_id, job_name, job_run_id, run_number) " +
			"when the run was triggered by a Job step; non-Job runs omit the field.",
		Tags: []string{"runs"},
	}, s.getRun)
	huma.Register(api, huma.Operation{
		OperationID:   "cancelRun",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/runs/{runID}/cancel",
		Summary:       "Cancel a running run",
		Tags:          []string{"runs"},
		DefaultStatus: http.StatusAccepted,
	}, s.cancelRun)
}

// --- error mapping ----------------------------------------------------------

// apiError maps persistence errors onto Huma status errors. Store messages name
// columns, never row values, so they are safe to return for 4xx statuses.
func apiError(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return huma.Error404NotFound("resource not found")
	case errors.Is(err, store.ErrConflict):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, store.ErrInvalid):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, store.ErrBusy):
		return huma.Error503ServiceUnavailable("database is busy, retry later")
	case errors.Is(err, store.ErrNoSecretKey):
		return huma.Error500InternalServerError("secret key is not configured")
	default:
		return huma.Error500InternalServerError("internal server error")
	}
}

// apiResticStatusError reports a restic failure with an explicit status, after
// removing the repository password from the message.
func apiResticStatusError(status int, err error, secrets ...[]byte) error {
	message := strings.TrimSpace(sanitizeSecret(err.Error(), secrets...))
	if message == "" {
		message = "restic operation failed"
	}
	return huma.NewError(status, message)
}

// apiResticError reports a restic failure caused by the request, with the
// repository password removed from the message.
func apiResticError(err error, secrets ...[]byte) error {
	message := strings.TrimSpace(sanitizeSecret(err.Error(), secrets...))
	if message == "" {
		message = "restic operation failed"
	}
	return huma.Error422UnprocessableEntity(message)
}

// --- handlers ---------------------------------------------------------------

func (s *Server) getVersion(_ context.Context, _ *struct{}) (*versionOutput, error) {
	return &versionOutput{Body: versionResponse{
		Component: "drey-server",
		Version:   s.version,
		GoVersion: runtime.Version(),
	}}, nil
}

func (s *Server) listRepositories(ctx context.Context, _ *struct{}) (*repositoryListOutput, error) {
	repositories, err := s.store.ListRepositories(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]repositoryResponse, 0, len(repositories))
	for i := range repositories {
		out = append(out, toRepositoryResponse(&repositories[i]))
	}
	return &repositoryListOutput{Body: repositoryListResponse{Repositories: out}}, nil
}

func (s *Server) getRepository(ctx context.Context, in *repositoryIDInput) (*repositoryOutput, error) {
	repository, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	return &repositoryOutput{Body: toRepositoryResponse(repository)}, nil
}

// createRepository creates a repository record. With origin "init" restic
// initialises a brand new repository, with origin "attach" an existing local
// repository is verified and adopted. The record is only persisted after restic
// succeeded, so a failed init/attach leaves no half-configured row behind.
func (s *Server) createRepository(ctx context.Context, in *createRepositoryInput) (*repositoryOutput, error) {
	req := in.Body
	managedBy, err := validateUICreateManagedBy(req.ManagedBy)
	if err != nil {
		return nil, err
	}
	name, err := validateRepositoryName(req.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if strings.TrimSpace(req.Password) == "" {
		return nil, huma.Error400BadRequest("password must not be empty")
	}
	repoType := store.RepoType(strings.TrimSpace(req.Type))
	if repoType != store.RepoTypeLocal && repoType != store.RepoTypeREST {
		return nil, huma.Error400BadRequest(`type must be "local" or "rest"`)
	}
	origin := store.RepoOrigin(strings.TrimSpace(req.Origin))
	if origin != store.RepoOriginInit && origin != store.RepoOriginAttach {
		return nil, huma.Error400BadRequest(`origin must be "init" or "attach"`)
	}
	location, err := validateRepositoryLocation(repoType, req.Location)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	restUsername, restPassword, err := resolveCreateRestAuth(repoType, req.RestAuthEnabled, req.RestUsername, req.RestPassword)
	if err != nil {
		return nil, err
	}

	// Fail fast on a duplicate name instead of initialising a repository that can
	// never be recorded.
	if _, err := s.store.GetRepositoryByName(ctx, name); err == nil {
		return nil, huma.Error409Conflict("repository name is already in use")
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(err)
	}

	resticRepo := resticRepositoryWithAuth(location, req.Password, repoType, restUsername, string(restPassword))
	switch origin {
	case store.RepoOriginInit:
		if repoType == store.RepoTypeLocal {
			if err := validateInitDirectory(location); err != nil {
				return nil, err
			}
		}
		var initOpts core.InitOptions
		secrets := [][]byte{[]byte(req.Password), restPassword}
		if req.CopyChunkerParamsFrom != nil {
			if strings.TrimSpace(*req.CopyChunkerParamsFrom) == "" {
				return nil, huma.Error400BadRequest("copy_chunker_params_from must not be empty")
			}
			resolvedOpts, extraSecrets, err := s.resolveInitOptions(ctx, name, *req.CopyChunkerParamsFrom)
			if err != nil {
				return nil, err
			}
			initOpts = resolvedOpts
			secrets = append(secrets, extraSecrets...)
		}
		if _, err := s.restic.Init(ctx, resticRepo, initOpts); err != nil {
			return nil, apiResticError(err, secrets...)
		}
	case store.RepoOriginAttach:
		if req.CopyChunkerParamsFrom != nil && strings.TrimSpace(*req.CopyChunkerParamsFrom) != "" {
			return nil, huma.Error400BadRequest("copy_chunker_params_from is only supported when origin is \"init\"")
		}
		if _, err := s.restic.VerifyExisting(ctx, resticRepo); err != nil {
			return nil, apiResticError(err, []byte(req.Password), restPassword)
		}
	}

	created, err := s.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:         name,
		Type:         repoType,
		Location:     location,
		ManagedBy:    managedBy,
		Origin:       origin,
		Password:     []byte(req.Password),
		RestUsername: restUsername,
		RestPassword: restPassword,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.invalidateRepo(created.Name)
	s.invalidateSnapshots(created.ID)
	s.recordAdminAudit(ctx, "repo.create", "repository", created.ID, created.Name, map[string]any{
		"name":              created.Name,
		"type":              string(created.Type),
		"origin":            string(created.Origin),
		"managed_by":        created.ManagedBy,
		"rest_auth_enabled": restAuthEnabled(created),
	})
	return &repositoryOutput{Body: toRepositoryResponse(created)}, nil
}

func (s *Server) updateRepository(ctx context.Context, in *updateRepositoryInput) (*repositoryOutput, error) {
	current, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("repository", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	params := store.UpdateRepositoryParams{}
	if in.Body.ManagedBy != nil {
		managedBy, err := validateUIUpdateManagedBy(*in.Body.ManagedBy)
		if err != nil {
			return nil, err
		}
		params.ManagedBy = &managedBy
	}
	if in.Body.Name != nil {
		name, err := validateRepositoryName(*in.Body.Name)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Name = &name
	}
	if in.Body.Location != nil {
		location, err := validateRepositoryLocation(current.Type, *in.Body.Location)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if current.Type == store.RepoTypeLocal {
			if localRepositoryLocationChanged(current.Location, location) {
				return nil, huma.Error400BadRequest("local repository location cannot be changed")
			}
		} else {
			params.Location = &location
		}
	}
	if err := applyUpdateRestAuth(&params, current.Type, current, in.Body.RestAuthEnabled, in.Body.RestUsername, in.Body.RestPassword); err != nil {
		return nil, err
	}
	if in.Body.Password != nil {
		if strings.TrimSpace(*in.Body.Password) == "" {
			return nil, huma.Error400BadRequest("password must not be empty")
		}
		params.Password = []byte(*in.Body.Password)
	}

	updated, err := s.updateRepositoryRecord(ctx, current, params, params.Password)
	if err != nil {
		return nil, err
	}
	s.invalidateRepo(current.Name)
	if updated.Name != current.Name {
		s.invalidateRepo(updated.Name)
	}
	s.invalidateSnapshots(updated.ID)
	return &repositoryOutput{Body: toRepositoryResponse(updated)}, nil
}

func (s *Server) deleteRepository(ctx context.Context, in *deleteRepositoryInput) (*deleteOutput, error) {
	repository, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("repository", repository.Name, repository.ManagedBy); err != nil {
		return nil, err
	}
	if err := s.store.DeleteRepository(ctx, in.RepoID); err != nil {
		return nil, apiError(err)
	}
	s.invalidateRepo(repository.Name)
	s.invalidateSnapshots(repository.ID)
	s.recordAdminAudit(ctx, "repo.delete", "repository", repository.ID, repository.Name, map[string]any{
		"name":       repository.Name,
		"type":       string(repository.Type),
		"origin":     string(repository.Origin),
		"managed_by": repository.ManagedBy,
	})
	return &deleteOutput{}, nil
}

func (s *Server) listRepoTokens(ctx context.Context, in *repositoryIDInput) (*tokenListOutput, error) {
	if _, err := s.store.GetRepository(ctx, in.RepoID); err != nil {
		return nil, apiError(err)
	}
	tokens, err := s.store.ListRepoTokens(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]tokenResponse, 0, len(tokens))
	for i := range tokens {
		out = append(out, toTokenResponse(&tokens[i]))
	}
	return &tokenListOutput{Body: tokenListResponse{Tokens: out}}, nil
}

// createRepoToken mints a token and returns the plaintext exactly once.
func (s *Server) createRepoToken(ctx context.Context, in *createTokenInput) (*tokenOutput, error) {
	if _, err := s.store.GetRepository(ctx, in.RepoID); err != nil {
		return nil, apiError(err)
	}
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	// Repository tokens are always append-only; request append_only values are
	// accepted for backward compatibility but ignored.
	token, plaintext, err := s.store.CreateRepoToken(ctx, in.RepoID, name, true)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "token.create", "repo_token", token.ID, token.Name, map[string]any{
		"repo_id":     token.RepoID,
		"name":        token.Name,
		"prefix":      token.TokenPrefix,
		"append_only": token.AppendOnly,
	})
	response := toTokenResponse(token)
	response.Token = plaintext
	return &tokenOutput{Body: response}, nil
}

func (s *Server) revokeRepoToken(ctx context.Context, in *revokeTokenInput) (*deleteOutput, error) {
	token, err := s.store.GetRepoToken(ctx, in.TokenID)
	if err != nil {
		return nil, apiError(err)
	}
	if token.RepoID != in.RepoID {
		// A token that belongs to another repository is indistinguishable from a
		// token that does not exist.
		return nil, huma.Error404NotFound("resource not found")
	}
	if err := s.store.RevokeRepoToken(ctx, in.TokenID); err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "token.revoke", "repo_token", token.ID, token.Name, map[string]any{
		"repo_id": token.RepoID,
		"name":    token.Name,
	})
	return &deleteOutput{}, nil
}

func (s *Server) listSnapshots(ctx context.Context, in *snapshotsInput) (*snapshotsOutput, error) {
	repository, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	entry, err := s.cachedSnapshots(ctx, repository)
	if err != nil {
		return nil, err
	}
	out := make([]snapshotResponse, 0, len(entry.Snapshots))
	for i := range entry.Snapshots {
		out = append(out, snapshotResponse{Snapshot: entry.Snapshots[i], IsLatest: i == 0})
	}
	return &snapshotsOutput{Body: snapshotListResponse{Snapshots: out, Count: len(out)}}, nil
}

func (s *Server) listBackups(ctx context.Context, _ *struct{}) (*backupListOutput, error) {
	backups, err := s.store.ListBackups(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	runIDs := make([]string, 0, len(backups))
	for i := range backups {
		if backups[i].LastRunID != "" {
			runIDs = append(runIDs, backups[i].LastRunID)
		}
	}
	parents, err := s.store.ListRunParentJobRuns(ctx, runIDs)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]backupResponse, 0, len(backups))
	for i := range backups {
		response := toBackupResponse(&backups[i])
		if parent, ok := parents[backups[i].LastRunID]; ok {
			copy := parent
			response.ParentJobRun = toParentJobRunResponse(&copy)
		}
		out = append(out, response)
	}
	return &backupListOutput{Body: backupListResponse{Backups: out}}, nil
}

func (s *Server) getBackup(ctx context.Context, in *backupIDInput) (*backupOutput, error) {
	backup, err := s.store.GetBackup(ctx, in.BackupID)
	if err != nil {
		return nil, apiError(err)
	}
	response := toBackupResponse(backup)
	if backup.LastRunID != "" {
		parent, err := s.store.GetRunParentJobRun(ctx, backup.LastRunID)
		if err != nil {
			return nil, apiError(err)
		}
		response.ParentJobRun = toParentJobRunResponse(parent)
	}
	return &backupOutput{Body: response}, nil
}

func (s *Server) applyDefaultOverlapPolicy(ctx context.Context, schedule *store.Schedule, explicit string) error {
	if schedule == nil || !schedule.Active() || strings.TrimSpace(explicit) != "" {
		return nil
	}
	policy, err := s.store.GetDefaultOverlapPolicy(ctx)
	if err != nil {
		return apiError(err)
	}
	schedule.OverlapPolicy = policy
	return nil
}

func (s *Server) applyDefaultOverlapPolicyOnUpdate(ctx context.Context, schedule *store.Schedule, explicit string, existing *store.Schedule) error {
	if schedule == nil || !schedule.Active() {
		return nil
	}
	if strings.TrimSpace(explicit) != "" {
		return nil
	}
	if existing != nil && existing.Active() && strings.TrimSpace(string(existing.OverlapPolicy)) != "" {
		schedule.OverlapPolicy = existing.OverlapPolicy
		return nil
	}
	return s.applyDefaultOverlapPolicy(ctx, schedule, "")
}

func resolveBackupAgentID(sourceAgentID, explicitAgentID string) (string, error) {
	src := strings.TrimSpace(sourceAgentID)
	exp := strings.TrimSpace(explicitAgentID)
	if src != "" && exp != "" && src != exp {
		return "", huma.Error400BadRequest("backup agent_id conflicts with bound source agent_id")
	}
	if src != "" {
		return src, nil
	}
	return exp, nil
}

func (s *Server) createBackup(ctx context.Context, in *createBackupInput) (*backupOutput, error) {
	managedBy, err := validateUICreateManagedBy(in.Body.ManagedBy)
	if err != nil {
		return nil, err
	}
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	repoID, err := requiredText("repo_id", in.Body.RepoID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	repository, err := s.store.GetRepository(ctx, repoID)
	if err != nil {
		return nil, apiError(err)
	}
	requestedSources := in.Body.Sources
	requestedExcludes := in.Body.Excludes
	sourceID := strings.TrimSpace(in.Body.SourceID)
	sourceAgentID := ""
	if sourceID != "" {
		source, err := s.store.GetSource(ctx, sourceID)
		if err != nil {
			return nil, apiError(err)
		}
		// A bound source is authoritative for paths and remote host; exclusion
		// rules belong to the backup so multiple backups can share one source.
		requestedSources = source.Paths
		sourceAgentID = source.AgentID
	}
	agentID, err := resolveBackupAgentID(sourceAgentID, in.Body.AgentID)
	if err != nil {
		return nil, err
	}
	sources, err := validateBackupSourcesForAgent(requestedSources, agentID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err := s.validateBackupSourcesNotSelf(repository, agentID, sources); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	excludes, err := validateBackupExcludes(requestedExcludes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	iexcludes, err := core.ValidateBackupPatternList("iexcludes", in.Body.IExcludes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	excludeFiles, err := core.ValidateBackupPatternList("exclude_files", in.Body.ExcludeFiles)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	excludeIfPresent, err := core.ValidateBackupPatternList("exclude_if_present", in.Body.ExcludeIfPresent)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	host := strings.TrimSpace(in.Body.Host)
	if hasControlChars(host) {
		return nil, huma.Error400BadRequest("host must not contain control characters")
	}
	compression, err := core.NormalizeCompression(in.Body.Compression)
	if err != nil {
		return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
	}
	excludeLargerThan, err := core.NormalizeExcludeLargerThan(in.Body.ExcludeLargerThan)
	if err != nil {
		return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
	}
	if err := core.ValidateBackupOptions(core.BackupOptions{
		ExcludeLargerThan: excludeLargerThan,
		Host:              host,
		Compression:       compression,
		LimitUpload:       in.Body.LimitUpload,
		LimitDownload:     in.Body.LimitDownload,
		ReadConcurrency:   in.Body.ReadConcurrency,
	}); err != nil {
		return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
	}
	if agentID != "" {
		if _, err := s.store.GetAgentByID(ctx, agentID); err != nil {
			return nil, apiError(err)
		}
	}
	schedule, err := scheduleFromRequest("backup", in.Body.Schedule)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if in.Body.Schedule != nil {
		if err := s.applyDefaultOverlapPolicy(ctx, schedule, in.Body.Schedule.OverlapPolicy); err != nil {
			return nil, err
		}
	}
	backup, err := s.store.CreateBackup(ctx, store.CreateBackupParams{
		Name:              name,
		RepoID:            repoID,
		SourceID:          sourceID,
		AgentID:           agentID,
		ManagedBy:         managedBy,
		Sources:           sources,
		Excludes:          excludes,
		IExcludes:         iexcludes,
		ExcludeFiles:      excludeFiles,
		ExcludeCaches:     in.Body.ExcludeCaches,
		ExcludeIfPresent:  excludeIfPresent,
		ExcludeLargerThan: excludeLargerThan,
		OneFileSystem:     in.Body.OneFileSystem,
		Host:              host,
		Compression:       compression,
		SkipIfUnchanged:   in.Body.SkipIfUnchanged,
		LimitUpload:       in.Body.LimitUpload,
		LimitDownload:     in.Body.LimitDownload,
		ReadConcurrency:   in.Body.ReadConcurrency,
		Tags:              in.Body.Tags,
		Retention:         in.Body.Retention,
		Schedule:          schedule,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &backupOutput{Body: toBackupResponse(backup)}, nil
}

func (s *Server) updateBackup(ctx context.Context, in *updateBackupInput) (*backupOutput, error) {
	current, err := s.store.GetBackup(ctx, in.BackupID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("backup", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if current.SourceID != "" && in.Body.SourceID == nil && in.Body.Sources != nil {
		return nil, huma.Error400BadRequest("backup sources are managed by the bound source; clear source_id to edit them manually")
	}
	params := store.UpdateBackupParams{
		Name:            trimmedPointer(in.Body.Name),
		RepoID:          trimmedPointer(in.Body.RepoID),
		SkipIfUnchanged: in.Body.SkipIfUnchanged,
		Tags:            in.Body.Tags,
		Retention:       in.Body.Retention,
	}
	if in.Body.ManagedBy != nil {
		managedBy, err := validateUIUpdateManagedBy(*in.Body.ManagedBy)
		if err != nil {
			return nil, err
		}
		params.ManagedBy = &managedBy
	}
	effectiveSourceID := current.SourceID
	var effectiveSource *store.Source
	if in.Body.SourceID != nil {
		effectiveSourceID = strings.TrimSpace(*in.Body.SourceID)
		params.SourceID = &effectiveSourceID
	}
	if effectiveSourceID != "" {
		source, err := s.store.GetSource(ctx, effectiveSourceID)
		if err != nil {
			return nil, apiError(err)
		}
		effectiveSource = source
	}
	sourceAgentID := ""
	if effectiveSource != nil {
		sourceAgentID = strings.TrimSpace(effectiveSource.AgentID)
	}
	effectiveAgentID := current.AgentID
	if in.Body.AgentID != nil {
		resolved, err := resolveBackupAgentID(sourceAgentID, *in.Body.AgentID)
		if err != nil {
			return nil, err
		}
		effectiveAgentID = resolved
	} else if in.Body.SourceID != nil {
		if sourceAgentID != "" {
			effectiveAgentID = sourceAgentID
		} else if current.SourceID != "" {
			// If moving away from a remote source to a local source (or inline
			// mode), clear the previously inherited remote agent_id.
			prevSource, prevErr := s.store.GetSource(ctx, current.SourceID)
			if prevErr == nil && strings.TrimSpace(prevSource.AgentID) != "" {
				effectiveAgentID = ""
			}
		}
	} else if sourceAgentID != "" {
		effectiveAgentID = sourceAgentID
	}
	if in.Body.AgentID != nil && effectiveAgentID != "" {
		if _, err := s.store.GetAgentByID(ctx, effectiveAgentID); err != nil {
			return nil, apiError(err)
		}
	}
	if in.Body.AgentID != nil || effectiveAgentID != current.AgentID {
		agentCopy := effectiveAgentID
		params.AgentID = &agentCopy
	}
	if in.Body.Sources != nil {
		sources, err := validateBackupSourcesForAgent(*in.Body.Sources, effectiveAgentID)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Sources = &sources
	}
	if in.Body.Excludes != nil {
		excludes, err := validateBackupExcludes(*in.Body.Excludes)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Excludes = &excludes
	}
	if in.Body.IExcludes != nil {
		iexcludes, err := core.ValidateBackupPatternList("iexcludes", *in.Body.IExcludes)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.IExcludes = &iexcludes
	}
	if in.Body.ExcludeFiles != nil {
		excludeFiles, err := core.ValidateBackupPatternList("exclude_files", *in.Body.ExcludeFiles)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.ExcludeFiles = &excludeFiles
	}
	if in.Body.ExcludeCaches != nil {
		params.ExcludeCaches = in.Body.ExcludeCaches
	}
	if in.Body.ExcludeIfPresent != nil {
		excludeIfPresent, err := core.ValidateBackupPatternList("exclude_if_present", *in.Body.ExcludeIfPresent)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.ExcludeIfPresent = &excludeIfPresent
	}
	if in.Body.ExcludeLargerThan != nil {
		excludeLargerThan, err := core.NormalizeExcludeLargerThan(*in.Body.ExcludeLargerThan)
		if err != nil {
			return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
		}
		params.ExcludeLargerThan = &excludeLargerThan
	}
	if in.Body.OneFileSystem != nil {
		params.OneFileSystem = in.Body.OneFileSystem
	}
	if in.Body.Host != nil {
		host := strings.TrimSpace(*in.Body.Host)
		if hasControlChars(host) {
			return nil, huma.Error400BadRequest("host must not contain control characters")
		}
		params.Host = &host
	}
	if in.Body.Compression != nil {
		compression, err := core.NormalizeCompression(*in.Body.Compression)
		if err != nil {
			return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
		}
		params.Compression = &compression
	}
	if in.Body.LimitUpload != nil {
		if err := core.ValidateBackupOptions(core.BackupOptions{LimitUpload: *in.Body.LimitUpload}); err != nil {
			return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
		}
		params.LimitUpload = in.Body.LimitUpload
	}
	if in.Body.LimitDownload != nil {
		if err := core.ValidateBackupOptions(core.BackupOptions{LimitDownload: *in.Body.LimitDownload}); err != nil {
			return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
		}
		params.LimitDownload = in.Body.LimitDownload
	}
	if in.Body.ReadConcurrency != nil {
		if err := core.ValidateBackupOptions(core.BackupOptions{ReadConcurrency: *in.Body.ReadConcurrency}); err != nil {
			return nil, huma.Error400BadRequest(strings.TrimPrefix(err.Error(), "backup: "))
		}
		params.ReadConcurrency = in.Body.ReadConcurrency
	}
	if in.Body.SourceID != nil && effectiveSource != nil {
		sources, err := validateBackupSourcesForAgent(effectiveSource.Paths, effectiveAgentID)
		if err != nil {
			return nil, huma.Error400BadRequest("stored source has invalid paths: " + err.Error())
		}
		params.Sources = &sources
	}
	if in.Body.Schedule != nil {
		schedule, err := scheduleFromRequest("backup", mergeScheduleRequest(current.Schedule, in.Body.Schedule))
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if err := s.applyDefaultOverlapPolicyOnUpdate(ctx, schedule, in.Body.Schedule.OverlapPolicy, &current.Schedule); err != nil {
			return nil, err
		}
		params.Schedule = schedule
	}
	effectiveRepoID := current.RepoID
	if params.RepoID != nil {
		effectiveRepoID = strings.TrimSpace(*params.RepoID)
	}
	effectiveSources := current.Sources
	if effectiveSource != nil {
		effectiveSources = effectiveSource.Paths
	} else if params.Sources != nil {
		effectiveSources = *params.Sources
	}
	effectiveRepository, err := s.store.GetRepository(ctx, effectiveRepoID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.validateBackupSourcesNotSelf(effectiveRepository, effectiveAgentID, effectiveSources); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	backup, err := s.store.UpdateBackup(ctx, in.BackupID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &backupOutput{Body: toBackupResponse(backup)}, nil
}

func (s *Server) deleteBackup(ctx context.Context, in *backupIDInput) (*deleteOutput, error) {
	current, err := s.store.GetBackup(ctx, in.BackupID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("backup", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if err := s.store.DeleteBackup(ctx, in.BackupID); err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &deleteOutput{}, nil
}

// startBackup creates the running row and launches the background backup.
func (s *Server) startBackup(ctx context.Context, in *backupIDInput) (*runOutput, error) {
	run, err := s.StartBackup(ctx, in.BackupID)
	if err != nil {
		return nil, err
	}
	return &runOutput{Body: toRunResponse(run, true)}, nil
}

// StartBackup validates a backup, creates its running row and launches the
// background restic backup. It is exported so the in-process scheduler can
// start backup runs through exactly the same path as the HTTP API.
func (s *Server) StartBackup(ctx context.Context, backupID string) (*store.Run, error) {
	backup, err := s.store.GetBackup(ctx, backupID)
	if err != nil {
		return nil, apiError(err)
	}
	rawSources := backup.Sources
	rawExcludes := backup.Excludes
	sourceName := ""
	agentID := strings.TrimSpace(backup.AgentID)
	if backup.SourceID != "" {
		source, err := s.store.GetSource(ctx, backup.SourceID)
		if err != nil {
			return nil, apiError(err)
		}
		sourceName = source.Name
		rawSources = source.Paths
		if strings.TrimSpace(source.AgentID) != "" {
			agentID = strings.TrimSpace(source.AgentID)
		}
	}
	if len(rawSources) == 0 {
		return nil, huma.Error400BadRequest("backup has no sources to back up")
	}
	// Backups can pre-date the validation rules or be inserted directly through the
	// store, so the stored paths are re-checked before restic runs them.
	sources, err := validateBackupSourcesForAgent(rawSources, agentID)
	if err != nil {
		return nil, huma.Error400BadRequest("stored backup has invalid sources: " + err.Error())
	}
	excludes, err := validateBackupExcludes(rawExcludes)
	if err != nil {
		return nil, huma.Error400BadRequest("stored backup has invalid excludes: " + err.Error())
	}
	repository, err := s.store.GetRepository(ctx, backup.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.validateBackupSourcesNotSelf(repository, agentID, sources); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}

	remote := agentID != ""
	var password, restSecret []byte
	var resticTarget core.Repository
	if remote {
		if s.agents == nil {
			return nil, huma.Error503ServiceUnavailable("remote agent execution is not configured")
		}
		statusCode, preflightMsg, err := s.validateRemoteDispatch(ctx, agentID, backup.RepoID, repository.Name)
		if err != nil {
			return nil, err
		}
		if statusCode != 0 {
			return nil, s.recordRemotePreflightFailure(ctx, backup, repository, agentID, sourceName, statusCode, preflightMsg)
		}
	} else {
		password, err = s.store.DecryptRepositoryPassword(repository)
		if err != nil {
			return nil, apiError(err)
		}
		resticTarget, restSecret, err = BuildResticRepository(s.store, repository, password)
		if err != nil {
			return nil, apiError(err)
		}
	}

	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, huma.Error503ServiceUnavailable("server is shutting down")
	}

	run, err := s.store.CreateRun(ctx, store.CreateRunParams{
		BackupID:   &backup.ID,
		RepoID:     backup.RepoID,
		AgentID:    agentID,
		SourceName: sourceName,
		Operation:  string(core.OperationBackup),
	})
	if err != nil {
		return nil, apiError(err)
	}

	runCtx, ctxCancel := context.WithCancel(s.baseCtx)
	if remote {
		cancelRequest := func() {
			// Cancel the run context so the Hub aborts a run that is still
			// starting (for example waiting for the repository lock) and sends
			// run.cancel with a grace period once it is active. The Hub also
			// tracks pending cancels for runs not yet registered.
			ctxCancel()
		}
		if !s.registerRun(run.ID, cancelRequest) {
			ctxCancel()
			_, _ = s.finishRun(context.Background(), run.ID, store.FinishRunParams{
				Status:   store.RunStatusCanceled,
				ErrorMsg: "server is shutting down",
			})
			return nil, huma.Error503ServiceUnavailable("server is shutting down")
		}
		validatedBackup := *backup
		validatedBackup.AgentID = agentID
		validatedBackup.Sources = sources
		validatedBackup.Excludes = excludes
		go s.runRemoteBackup(runCtx, ctxCancel, run.ID, &validatedBackup)
		s.logger.Info("backup started",
			"run_id", run.ID,
			"backup_id", backup.ID,
			"backup_name", backup.Name,
			"repo_id", backup.RepoID,
			"remote", true,
		)
		return run, nil
	}

	if !s.registerRun(run.ID, ctxCancel) {
		ctxCancel()
		_, _ = s.finishRun(context.Background(), run.ID, store.FinishRunParams{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "server is shutting down",
		})
		return nil, huma.Error503ServiceUnavailable("server is shutting down")
	}
	// Run with the validated (cleaned) paths rather than the raw stored values.
	validatedBackup := *backup
	validatedBackup.Sources = sources
	validatedBackup.Excludes = excludes
	go s.runBackup(runCtx, ctxCancel, run.ID, repository, password, restSecret, resticTarget, &validatedBackup)
	s.logger.Info("backup started",
		"run_id", run.ID,
		"backup_id", backup.ID,
		"backup_name", backup.Name,
		"repo_id", backup.RepoID,
		"remote", false,
	)

	return run, nil
}

func (s *Server) listRuns(ctx context.Context, in *listRunsInput) (*runListOutput, error) {
	var (
		runs []store.Run
		err  error
	)
	switch {
	case strings.TrimSpace(in.BackupID) != "":
		runs, err = s.store.ListRunsByBackup(ctx, in.BackupID)
	case strings.TrimSpace(in.RepoID) != "":
		runs, err = s.store.ListRunsByRepo(ctx, in.RepoID)
	default:
		limit, limitErr := parseRunLimit(in.Limit)
		if limitErr != nil {
			return nil, huma.Error400BadRequest(limitErr.Error())
		}
		runs, err = s.store.ListRuns(ctx, limit)
	}
	if err != nil {
		return nil, apiError(err)
	}
	status := strings.TrimSpace(in.Status)
	runIDs := make([]string, 0, len(runs))
	for i := range runs {
		runIDs = append(runIDs, runs[i].ID)
	}
	parents, err := s.store.ListRunParentJobRuns(ctx, runIDs)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]runResponse, 0, len(runs))
	for i := range runs {
		if status != "" && string(runs[i].Status) != status {
			continue
		}
		var parent *store.ParentJobRun
		if resolved, ok := parents[runs[i].ID]; ok {
			copy := resolved
			parent = &copy
		}
		out = append(out, toRunResponseWithParent(&runs[i], s.isCancelable(runs[i].ID), parent))
	}
	return &runListOutput{Body: runListResponse{Runs: out}}, nil
}

func (s *Server) getRun(ctx context.Context, in *runIDInput) (*runOutput, error) {
	run, err := s.store.GetRun(ctx, in.RunID)
	if err != nil {
		return nil, apiError(err)
	}
	parent, err := s.store.GetRunParentJobRun(ctx, run.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &runOutput{Body: toRunResponseWithParent(run, s.isCancelable(in.RunID), parent)}, nil
}

// cancelRun cancels a run started by this server. Runs recovered from a
// previous process (or already finished) cannot be canceled.
func (s *Server) cancelRun(ctx context.Context, in *runIDInput) (*runOutput, error) {
	run, err := s.store.GetRun(ctx, in.RunID)
	if err != nil {
		return nil, apiError(err)
	}
	if run.Status != store.RunStatusRunning {
		return nil, huma.Error409Conflict("run is not running")
	}
	s.mu.Lock()
	cancel, ok := s.cancels[in.RunID]
	s.mu.Unlock()
	if ok {
		cancel()
		s.logger.Info("run cancel requested", "run_id", in.RunID)
		return &runOutput{Body: toRunResponse(run, false)}, nil
	}
	if s.agents != nil {
		if err := s.agents.CancelRun(ctx, in.RunID, "cancel requested"); err == nil {
			s.logger.Info("run cancel requested", "run_id", in.RunID)
			return &runOutput{Body: toRunResponse(run, false)}, nil
		} else if !errors.Is(err, agenthub.ErrRunNotActive) {
			return nil, huma.Error500InternalServerError("run cancel could not be delivered")
		}
	}
	return nil, huma.Error409Conflict("run is not managed by this server")
}

func parseRunLimit(value string) (int, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return defaultRunListLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}
	if limit < 1 || limit > maxRunListLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxRunListLimit)
	}
	return limit, nil
}

// strictJSONUnmarshal keeps the previous "unknown fields are rejected" body
// contract on top of Huma's typed decoding.
func strictJSONUnmarshal(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing data after JSON body")
	}
	return nil
}
