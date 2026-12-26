package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

// agentResponse is the only serialised representation of an agent. The token
// hash is never present, and Token (the plaintext) is only set on the response
// to POST /api/v1/agents.
type agentResponse struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	TokenPrefix      string     `json:"token_prefix"`
	TokenFingerprint string     `json:"token_fingerprint"`
	Masked           string     `json:"masked"`
	Hostname         string     `json:"hostname"`
	OS               string     `json:"os"`
	Arch             string     `json:"arch"`
	Version          string     `json:"version"`
	Online           bool       `json:"online"`
	LastSeenAt       *time.Time `json:"last_seen_at,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	GrantedRepoCount int        `json:"granted_repo_count"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	Token            string     `json:"token,omitempty"`
}

type agentListResponse struct {
	Agents []agentResponse `json:"agents"`
}

// agentBoundSourceResponse / agentBoundBackupResponse power the detail page's
// Bound Resources card. Sources are bound directly via sources.agent_id.
type agentBoundSourceResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PathCount int    `json:"path_count"`
	// MissingPaths is omitted for remote Agent sources because server-local
	// os.Stat cannot validate paths on the Agent host.
	MissingPaths []string `json:"missing_paths,omitempty" doc:"Always omitted for remote Agent sources because paths live on the Agent host rather than the server."`
}

type agentBoundBackupResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	LastStatus string `json:"last_status"`
}

type agentDetailResponse struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	TokenPrefix      string                     `json:"token_prefix"`
	TokenFingerprint string                     `json:"token_fingerprint"`
	Masked           string                     `json:"masked"`
	Hostname         string                     `json:"hostname"`
	OS               string                     `json:"os"`
	Arch             string                     `json:"arch"`
	Version          string                     `json:"version"`
	Online           bool                       `json:"online"`
	LastSeenAt       *time.Time                 `json:"last_seen_at,omitempty"`
	RevokedAt        *time.Time                 `json:"revoked_at,omitempty"`
	GrantedRepoCount int                        `json:"granted_repo_count"`
	CreatedAt        time.Time                  `json:"created_at"`
	UpdatedAt        time.Time                  `json:"updated_at"`
	BoundSources     []agentBoundSourceResponse `json:"bound_sources"`
	BoundBackups     []agentBoundBackupResponse `json:"bound_backups"`
}

type createAgentRequest struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname,omitempty"`
	OS       string `json:"os,omitempty"`
	Arch     string `json:"arch,omitempty"`
	Version  string `json:"version,omitempty"`
}

type agentOutput struct{ Body agentResponse }
type agentDetailOutput struct{ Body agentDetailResponse }

type agentListOutput struct{ Body agentListResponse }

type createAgentInput struct {
	Body createAgentRequest
}

type agentIDInput struct {
	AgentID string `path:"agentID" doc:"Agent id"`
}

type grantResponse struct {
	ID         string    `json:"id"`
	AgentID    string    `json:"agent_id"`
	RepoID     string    `json:"repo_id"`
	Permission string    `json:"permission"`
	CreatedAt  time.Time `json:"created_at"`
}

type grantListResponse struct {
	Grants []grantResponse `json:"grants"`
}

type grantListOutput struct{ Body grantListResponse }

type upsertGrantRequest struct {
	Permission string `json:"permission,omitempty" doc:"Repository permission; only append_only is supported (default append_only)"`
}

type upsertGrantInput struct {
	AgentID string `path:"agentID" doc:"Agent id"`
	RepoID  string `path:"repoID" doc:"Repository id"`
	Body    upsertGrantRequest
}

type grantOutput struct{ Body grantResponse }

type grantIDInput struct {
	AgentID string `path:"agentID" doc:"Agent id"`
	RepoID  string `path:"repoID" doc:"Repository id"`
}

func (s *Server) registerAgentsOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAgents",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/agents",
		Summary:     "List registered agents",
		Tags:        []string{"agents"},
	}, s.listAgents)
	huma.Register(api, huma.Operation{
		OperationID:   "createAgent",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/agents",
		Summary:       "Register an agent (plaintext drey_ag_ token returned once)",
		Tags:          []string{"agents"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createAgent)
	huma.Register(api, huma.Operation{
		OperationID: "getAgent",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/agents/{agentID}",
		Summary:     "Get one agent",
		Tags:        []string{"agents"},
	}, s.getAgent)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteAgent",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/agents/{agentID}",
		Summary:       "Delete an unbound agent (409 when bound to a source or backup)",
		Tags:          []string{"agents"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteAgent)
	huma.Register(api, huma.Operation{
		OperationID: "revokeAgent",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/agents/{agentID}/revoke",
		Summary:     "Revoke an agent token",
		Tags:        []string{"agents"},
	}, s.revokeAgent)
	huma.Register(api, huma.Operation{
		OperationID: "listAgentGrants",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/agents/{agentID}/grants",
		Summary:     "List repository grants of an agent",
		Tags:        []string{"agents"},
	}, s.listAgentGrants)
	huma.Register(api, huma.Operation{
		OperationID:  "upsertAgentGrant",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/agents/{agentID}/grants/{repoID}",
		Summary:      "Grant or update an agent's repository permission (append_only only)",
		Tags:         []string{"agents"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.upsertAgentGrant)
	huma.Register(api, huma.Operation{
		OperationID:   "deleteAgentGrant",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/agents/{agentID}/grants/{repoID}",
		Summary:       "Revoke an agent's repository grant",
		Tags:          []string{"agents"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteAgentGrant)
	huma.Register(api, huma.Operation{
		OperationID: "browseAgentFilesystemTree",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/agents/{agentID}/fs/tree",
		Summary:     "Browse remote agent directories (read-only, admin only)",
		Tags:        []string{"agents", "filesystem"},
	}, s.browseAgentFilesystemTree)
}

func (s *Server) toAgentResponse(agent *store.Agent) agentResponse {
	hostname, osName, arch, version := agent.Hostname, agent.OS, agent.Arch, agent.Version
	if s != nil && s.agents != nil {
		if meta, ok := s.agents.AgentMetadata(agent.ID); ok {
			hostname, osName, arch, version = meta.Hostname, meta.OS, meta.Arch, meta.Version
		}
	}
	online := s != nil && s.agents != nil && s.agents.IsOnline(agent.ID)
	return agentResponse{
		ID:               agent.ID,
		Name:             agent.Name,
		TokenPrefix:      agent.TokenPrefix,
		TokenFingerprint: agent.TokenFingerprint,
		Masked:           agent.Masked(),
		Hostname:         hostname,
		OS:               osName,
		Arch:             arch,
		Version:          version,
		Online:           online,
		LastSeenAt:       agent.LastSeenAt,
		RevokedAt:        agent.RevokedAt,
		GrantedRepoCount: agent.GrantedRepoCount,
		CreatedAt:        agent.CreatedAt,
		UpdatedAt:        agent.UpdatedAt,
	}
}

func toGrantResponse(grant *store.AgentRepoGrant) grantResponse {
	return grantResponse{
		ID:         grant.ID,
		AgentID:    grant.AgentID,
		RepoID:     grant.RepoID,
		Permission: string(grant.Permission),
		CreatedAt:  grant.CreatedAt,
	}
}

func (s *Server) listAgents(ctx context.Context, _ *struct{}) (*agentListOutput, error) {
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]agentResponse, 0, len(agents))
	for i := range agents {
		out = append(out, s.toAgentResponse(&agents[i]))
	}
	return &agentListOutput{Body: agentListResponse{Agents: out}}, nil
}

func (s *Server) createAgent(ctx context.Context, in *createAgentInput) (*agentOutput, error) {
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	agent, plaintext, err := s.store.CreateAgent(ctx, store.CreateAgentParams{
		Name:     name,
		Hostname: in.Body.Hostname,
		OS:       in.Body.OS,
		Arch:     in.Body.Arch,
		Version:  in.Body.Version,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "agent.create", "agent", agent.ID, agent.Name, map[string]any{
		"name":         agent.Name,
		"hostname":     agent.Hostname,
		"os":           agent.OS,
		"arch":         agent.Arch,
		"token_prefix": agent.TokenPrefix,
	})
	response := s.toAgentResponse(agent)
	response.Token = plaintext
	return &agentOutput{Body: response}, nil
}

func (s *Server) getAgent(ctx context.Context, in *agentIDInput) (*agentDetailOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	sources, backups, err := s.store.GetAgentBoundResources(ctx, agent.ID)
	if err != nil {
		return nil, apiError(err)
	}
	boundSources := make([]agentBoundSourceResponse, 0, len(sources))
	for _, source := range sources {
		boundSources = append(boundSources, agentBoundSourceResponse{
			ID:        source.ID,
			Name:      source.Name,
			PathCount: source.PathCount,
		})
	}
	boundBackups := make([]agentBoundBackupResponse, 0, len(backups))
	for _, backup := range backups {
		boundBackups = append(boundBackups, agentBoundBackupResponse{
			ID: backup.ID, Name: backup.Name, LastStatus: backup.LastStatus,
		})
	}
	base := s.toAgentResponse(agent)
	return &agentDetailOutput{Body: agentDetailResponse{
		ID:               base.ID,
		Name:             base.Name,
		TokenPrefix:      base.TokenPrefix,
		TokenFingerprint: base.TokenFingerprint,
		Masked:           base.Masked,
		Hostname:         base.Hostname,
		OS:               base.OS,
		Arch:             base.Arch,
		Version:          base.Version,
		Online:           base.Online,
		LastSeenAt:       base.LastSeenAt,
		RevokedAt:        base.RevokedAt,
		GrantedRepoCount: base.GrantedRepoCount,
		CreatedAt:        base.CreatedAt,
		UpdatedAt:        base.UpdatedAt,
		BoundSources:     boundSources,
		BoundBackups:     boundBackups,
	}}, nil
}

func (s *Server) deleteAgent(ctx context.Context, in *agentIDInput) (*deleteOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.store.DeleteAgent(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	if s.agents != nil {
		s.agents.DisconnectAgent(in.AgentID, "agent deleted")
	}
	s.recordAdminAudit(ctx, "agent.delete", "agent", agent.ID, agent.Name, map[string]any{
		"name": agent.Name,
	})
	return &deleteOutput{}, nil
}

func (s *Server) revokeAgent(ctx context.Context, in *agentIDInput) (*agentOutput, error) {
	if err := s.store.RevokeAgent(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	if s.agents != nil {
		s.agents.DisconnectAgent(in.AgentID, "agent token revoked")
	}
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "agent.revoke", "agent", agent.ID, agent.Name, map[string]any{
		"name": agent.Name,
	})
	return &agentOutput{Body: s.toAgentResponse(agent)}, nil
}

func (s *Server) listAgentGrants(ctx context.Context, in *agentIDInput) (*grantListOutput, error) {
	if _, err := s.store.GetAgentByID(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	grants, err := s.store.ListGrantsByAgent(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]grantResponse, 0, len(grants))
	for i := range grants {
		out = append(out, toGrantResponse(&grants[i]))
	}
	return &grantListOutput{Body: grantListResponse{Grants: out}}, nil
}

func (s *Server) upsertAgentGrant(ctx context.Context, in *upsertGrantInput) (*grantOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	repository, err := s.store.GetRepository(ctx, in.RepoID)
	if err != nil {
		return nil, apiError(err)
	}
	permission := store.GrantPermission(strings.TrimSpace(in.Body.Permission))
	if permission == "" {
		permission = store.GrantPermissionAppendOnly
	}
	if permission != store.GrantPermissionAppendOnly {
		return nil, huma.Error400BadRequest("permission must be append_only")
	}
	grant, err := s.store.UpsertGrant(ctx, store.UpsertGrantParams{
		AgentID:    in.AgentID,
		RepoID:     in.RepoID,
		Permission: permission,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "grant.upsert", "agent_grant", in.AgentID+":"+in.RepoID, repository.Name, map[string]any{
		"grant_id":   grant.ID,
		"agent_id":   in.AgentID,
		"agent_name": agent.Name,
		"repo_id":    in.RepoID,
		"repo_name":  repository.Name,
		"permission": string(permission),
	})
	return &grantOutput{Body: toGrantResponse(grant)}, nil
}

func (s *Server) deleteAgentGrant(ctx context.Context, in *grantIDInput) (*deleteOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.store.DeleteGrant(ctx, in.AgentID, in.RepoID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error404NotFound("grant not found")
		}
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "grant.delete", "agent_grant", in.AgentID+":"+in.RepoID, in.RepoID, map[string]any{
		"agent_id":   in.AgentID,
		"agent_name": agent.Name,
		"repo_id":    in.RepoID,
	})
	return &deleteOutput{}, nil
}

// handleAgentWS mounts the remote Agent WebSocket control plane. Authentication
// (Authorization: Bearer drey_ag_...) is performed by the Hub before the
// WebSocket upgrade, so missing/invalid/revoked tokens receive a plain 401.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeError(w, http.StatusServiceUnavailable, "agent_hub_unavailable", "remote agent hub is not configured")
		return
	}
	s.agents.ServeWS(w, r)
}

type agentFSTreeInput struct {
	AgentID      string `path:"agentID" doc:"Agent id"`
	Path         string `query:"path" doc:"Absolute directory path on the remote agent (defaults to /)"`
	IncludeFiles bool   `query:"include_files" doc:"Include regular files in the listing"`
}

func (s *Server) browseAgentFilesystemTree(ctx context.Context, in *agentFSTreeInput) (*fsTreeOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" {
		rawPath = defaultBrowseRoot
	}
	if len(rawPath) > maxLocationLength {
		return nil, huma.Error400BadRequest("path is too long")
	}
	if hasControlChars(rawPath) {
		return nil, huma.Error400BadRequest("path must not contain control characters")
	}
	validatedPath, err := validateRemoteBackupSourcePath("path", rawPath)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if agent.Revoked() {
		return nil, &huma.ErrorModel{
			Status: http.StatusConflict,
			Title:  "agent_revoked",
			Detail: "agent is revoked",
		}
	}
	if s.agents == nil || !s.agents.IsOnline(agent.ID) {
		return nil, &huma.ErrorModel{
			Status: http.StatusServiceUnavailable,
			Title:  "agent_offline",
			Detail: "agent is offline",
		}
	}
	resp, err := s.agents.ListDir(ctx, agent.ID, validatedPath, in.IncludeFiles)
	if err != nil {
		switch {
		case errors.Is(err, agenthub.ErrAgentRevoked):
			return nil, &huma.ErrorModel{
				Status: http.StatusConflict,
				Title:  "agent_revoked",
				Detail: "agent is revoked",
			}
		case errors.Is(err, agenthub.ErrAgentOffline):
			return nil, &huma.ErrorModel{
				Status: http.StatusServiceUnavailable,
				Title:  "agent_offline",
				Detail: "agent is offline",
			}
		case errors.Is(err, agenthub.ErrListDirTimeout):
			return nil, &huma.ErrorModel{
				Status: http.StatusGatewayTimeout,
				Title:  "agent_timeout",
				Detail: "directory listing timed out",
			}
		default:
			return nil, &huma.ErrorModel{
				Status: http.StatusBadGateway,
				Title:  "agent_error",
				Detail: "agent failed to list directory",
			}
		}
	}
	if resp.ErrorCode != "" || resp.Error != "" {
		switch resp.ErrorCode {
		case "not_found":
			return nil, huma.Error404NotFound("path does not exist")
		case "permission_denied":
			return nil, huma.Error403Forbidden("directory is not readable")
		case "not_directory":
			return nil, huma.Error400BadRequest("path is not a directory")
		case "invalid_path":
			return nil, huma.Error400BadRequest("invalid directory path")
		case "timeout":
			return nil, &huma.ErrorModel{
				Status: http.StatusGatewayTimeout,
				Title:  "agent_timeout",
				Detail: "directory listing timed out",
			}
		case "busy":
			return nil, &huma.ErrorModel{
				Status: http.StatusTooManyRequests,
				Title:  "agent_busy",
				Detail: "too many concurrent directory listings",
			}
		default:
			return nil, &huma.ErrorModel{
				Status: http.StatusBadGateway,
				Title:  "agent_error",
				Detail: "agent failed to read directory",
			}
		}
	}
	entries := make([]fsTreeEntry, 0, len(resp.Entries))
	for _, entry := range resp.Entries {
		entries = append(entries, fsTreeEntry{
			Name:        entry.Name,
			Path:        entry.Path,
			IsDir:       entry.IsDir,
			HasChildren: entry.HasChildren,
			Size:        entry.Size,
		})
	}
	displayPath := resp.Path
	if displayPath == "" {
		displayPath = validatedPath
	}
	return &fsTreeOutput{Body: fsTreeResponse{
		Path:      displayPath,
		Entries:   entries,
		Truncated: resp.Truncated,
	}}, nil
}

func (s *Server) validateRemoteDispatch(ctx context.Context, agentID, repoID, repoName string) (statusCode int, message string, err error) {
	if s.agents == nil {
		return 0, "", nil
	}
	dispatchErr := s.agents.ValidateDispatch(ctx, agentID, repoID)
	if dispatchErr == nil {
		return 0, "", nil
	}
	agentLabel := agentID
	if agent, getErr := s.store.GetAgentByID(ctx, agentID); getErr == nil && strings.TrimSpace(agent.Name) != "" {
		agentLabel = strings.TrimSpace(agent.Name)
	}
	switch {
	case errors.Is(dispatchErr, agenthub.ErrAgentRevoked):
		return http.StatusConflict, "agent " + agentLabel + " is revoked or deleted", nil
	case errors.Is(dispatchErr, agenthub.ErrAgentOffline):
		return http.StatusConflict, "agent " + agentLabel + " is offline", nil
	case errors.Is(dispatchErr, agenthub.ErrAgentNotGranted):
		repoLabel := repoName
		if strings.TrimSpace(repoLabel) == "" {
			repoLabel = repoID
		}
		return http.StatusForbidden, "agent " + agentLabel + " is not authorized for repository " + repoLabel, nil
	default:
		return 0, "", apiError(dispatchErr)
	}
}

func (s *Server) recordRemotePreflightFailure(ctx context.Context, backup *store.Backup, repository *store.Repository, agentID, sourceName string, statusCode int, message string) error {
	clean := strings.TrimSpace(message)
	persistCtx := context.WithoutCancel(ctx)
	run, err := s.store.CreateRun(persistCtx, store.CreateRunParams{
		BackupID:   &backup.ID,
		RepoID:     backup.RepoID,
		AgentID:    agentID,
		SourceName: sourceName,
		Operation:  string(core.OperationBackup),
	})
	if err != nil {
		s.logger.Error("persist remote preflight failure run failed", "backup_id", backup.ID, "error", err)
		payload := globalFailureNotification{
			Event:  "backup.failed",
			Status: "failed",
			Backup: backup.Name,
			Source: sourceName,
			Error:  clean,
		}
		if repository != nil {
			payload.Repository = repository.Name
		}
		s.deliverGlobalFailure(payload)
		return huma.NewError(statusCode, clean)
	}
	if _, err := s.finishRun(persistCtx, run.ID, store.FinishRunParams{
		Status:   store.RunStatusFailed,
		ErrorMsg: clean,
	}); err != nil {
		s.logger.Error("finish remote preflight failure run failed", "run_id", run.ID, "backup_id", backup.ID, "error", err)
	}
	return huma.NewError(statusCode, clean)
}
