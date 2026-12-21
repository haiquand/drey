package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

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

type createAgentRequest struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname,omitempty"`
	OS       string `json:"os,omitempty"`
	Arch     string `json:"arch,omitempty"`
	Version  string `json:"version,omitempty"`
}

type agentOutput struct{ Body agentResponse }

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
	Permission string `json:"permission,omitempty" doc:"append_only (default) or full"`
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
		Summary:       "Delete an unbound agent (409 when bound to a backup)",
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
		Summary:      "Grant or update an agent's repository permission",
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
}

func toAgentResponse(agent *store.Agent) agentResponse {
	return agentResponse{
		ID:               agent.ID,
		Name:             agent.Name,
		TokenPrefix:      agent.TokenPrefix,
		TokenFingerprint: agent.TokenFingerprint,
		Masked:           agent.Masked(),
		Hostname:         agent.Hostname,
		OS:               agent.OS,
		Arch:             agent.Arch,
		Version:          agent.Version,
		// No live WebSocket registry exists in Wave 1; online flips to true
		// once the agenthub reports an active connection.
		Online:           false,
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
		out = append(out, toAgentResponse(&agents[i]))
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
	response := toAgentResponse(agent)
	response.Token = plaintext
	return &agentOutput{Body: response}, nil
}

func (s *Server) getAgent(ctx context.Context, in *agentIDInput) (*agentOutput, error) {
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	return &agentOutput{Body: toAgentResponse(agent)}, nil
}

func (s *Server) deleteAgent(ctx context.Context, in *agentIDInput) (*deleteOutput, error) {
	if err := s.store.DeleteAgent(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	return &deleteOutput{}, nil
}

func (s *Server) revokeAgent(ctx context.Context, in *agentIDInput) (*agentOutput, error) {
	if err := s.store.RevokeAgent(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	agent, err := s.store.GetAgentByID(ctx, in.AgentID)
	if err != nil {
		return nil, apiError(err)
	}
	return &agentOutput{Body: toAgentResponse(agent)}, nil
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
	if _, err := s.store.GetAgentByID(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	if _, err := s.store.GetRepository(ctx, in.RepoID); err != nil {
		return nil, apiError(err)
	}
	permission := store.GrantPermission(strings.TrimSpace(in.Body.Permission))
	if permission == "" {
		permission = store.GrantPermissionAppendOnly
	}
	if permission != store.GrantPermissionAppendOnly && permission != store.GrantPermissionFull {
		return nil, huma.Error400BadRequest("permission must be append_only or full")
	}
	grant, err := s.store.UpsertGrant(ctx, store.UpsertGrantParams{
		AgentID:    in.AgentID,
		RepoID:     in.RepoID,
		Permission: permission,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &grantOutput{Body: toGrantResponse(grant)}, nil
}

func (s *Server) deleteAgentGrant(ctx context.Context, in *grantIDInput) (*deleteOutput, error) {
	if _, err := s.store.GetAgentByID(ctx, in.AgentID); err != nil {
		return nil, apiError(err)
	}
	if err := s.store.DeleteGrant(ctx, in.AgentID, in.RepoID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error404NotFound("grant not found")
		}
		return nil, apiError(err)
	}
	return &deleteOutput{}, nil
}
