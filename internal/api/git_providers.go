package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type gitProviderResponse struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	ProviderType  string    `json:"provider_type"`
	BaseURL       string    `json:"base_url"`
	AuthType      string    `json:"auth_type"`
	HasAuthSecret bool      `json:"has_auth_secret"`
	UsedByCount   int       `json:"used_by_count"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type gitProviderListResponse struct {
	Providers []gitProviderResponse `json:"providers"`
}

type createGitProviderRequest struct {
	Name         string `json:"name"`
	ProviderType string `json:"provider_type,omitempty"`
	BaseURL      string `json:"base_url"`
	AuthType     string `json:"auth_type,omitempty"`
	AuthSecret   string `json:"auth_secret,omitempty"`
}

type updateGitProviderRequest struct {
	Name         *string `json:"name,omitempty"`
	ProviderType *string `json:"provider_type,omitempty"`
	BaseURL      *string `json:"base_url,omitempty"`
	AuthType     *string `json:"auth_type,omitempty"`
	AuthSecret   *string `json:"auth_secret,omitempty"`
}

type gitProviderListOutput struct{ Body gitProviderListResponse }
type gitProviderOutput struct{ Body gitProviderResponse }
type createGitProviderInput struct{ Body createGitProviderRequest }
type updateGitProviderInput struct {
	ID   string `path:"id" doc:"Git provider id"`
	Body updateGitProviderRequest
}
type gitProviderIDInput struct {
	ID string `path:"id" doc:"Git provider id"`
}

func (s *Server) registerGitProviderOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listGitProviders", Method: http.MethodGet,
		Path: apiPrefix + "/git-providers", Summary: "List reusable Git providers",
		Tags: []string{"git-providers"},
	}, s.listGitProviders)
	huma.Register(api, huma.Operation{
		OperationID: "getGitProvider", Method: http.MethodGet,
		Path: apiPrefix + "/git-providers/{id}", Summary: "Get one Git provider",
		Tags: []string{"git-providers"},
	}, s.getGitProvider)
	huma.Register(api, huma.Operation{
		OperationID: "createGitProvider", Method: http.MethodPost,
		Path: apiPrefix + "/git-providers", Summary: "Create a reusable Git provider",
		Tags: []string{"git-providers"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.createGitProvider)
	huma.Register(api, huma.Operation{
		OperationID: "updateGitProvider", Method: http.MethodPatch,
		Path: apiPrefix + "/git-providers/{id}", Summary: "Update a reusable Git provider",
		Tags: []string{"git-providers"}, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateGitProvider)
	huma.Register(api, huma.Operation{
		OperationID: "deleteGitProvider", Method: http.MethodDelete,
		Path: apiPrefix + "/git-providers/{id}", Summary: "Delete an unused Git provider",
		Tags: []string{"git-providers"}, DefaultStatus: http.StatusNoContent,
	}, s.deleteGitProvider)
}

func toGitProviderResponse(provider *store.GitProvider, usedByCount int) gitProviderResponse {
	return gitProviderResponse{
		ID:            provider.ID,
		Name:          provider.Name,
		ProviderType:  string(provider.ProviderType),
		BaseURL:       provider.BaseURL,
		AuthType:      string(provider.AuthType),
		HasAuthSecret: provider.HasAuthSecret,
		UsedByCount:   usedByCount,
		CreatedAt:     provider.CreatedAt,
		UpdatedAt:     provider.UpdatedAt,
	}
}

func (s *Server) gitProviderResponseFor(ctx context.Context, provider *store.GitProvider) (gitProviderResponse, error) {
	count, err := s.store.CountGitSyncsByProvider(ctx, provider.ID)
	if err != nil {
		return gitProviderResponse{}, apiError(err)
	}
	return toGitProviderResponse(provider, count), nil
}

func validateGitProviderAuthType(raw string) (store.GitSyncAuthType, error) {
	authType := store.GitSyncAuthType(strings.TrimSpace(raw))
	if authType == "" {
		authType = store.GitSyncAuthNone
	}
	if authType != store.GitSyncAuthNone && authType != store.GitSyncAuthToken {
		return "", huma.Error400BadRequest(`only Token (PAT) authentication is supported; auth_type must be "none" or "token"`)
	}
	return authType, nil
}

func validateGitProviderBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", huma.Error400BadRequest("base_url must not be empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", huma.Error400BadRequest("base_url must be a valid absolute URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", huma.Error400BadRequest("base_url must use http or https")
	}
	if parsed.User != nil {
		return "", huma.Error400BadRequest("base_url must not embed credentials")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func validateGitProviderType(raw string) (store.GitProviderType, error) {
	providerType := store.GitProviderType(strings.TrimSpace(raw))
	if providerType == "" {
		providerType = store.GitProviderGeneric
	}
	switch providerType {
	case store.GitProviderGitHub, store.GitProviderGitea, store.GitProviderForgejo, store.GitProviderGitLab, store.GitProviderGeneric:
		return providerType, nil
	default:
		return "", huma.Error400BadRequest("provider_type must be github, gitea, forgejo, gitlab or generic")
	}
}

func (s *Server) listGitProviders(ctx context.Context, _ *struct{}) (*gitProviderListOutput, error) {
	providers, err := s.store.ListGitProviders(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]gitProviderResponse, 0, len(providers))
	for i := range providers {
		response, err := s.gitProviderResponseFor(ctx, &providers[i])
		if err != nil {
			return nil, err
		}
		out = append(out, response)
	}
	return &gitProviderListOutput{Body: gitProviderListResponse{Providers: out}}, nil
}

func (s *Server) getGitProvider(ctx context.Context, in *gitProviderIDInput) (*gitProviderOutput, error) {
	provider, err := s.store.GetGitProviderByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	response, err := s.gitProviderResponseFor(ctx, provider)
	if err != nil {
		return nil, err
	}
	return &gitProviderOutput{Body: response}, nil
}

func (s *Server) createGitProvider(ctx context.Context, in *createGitProviderInput) (*gitProviderOutput, error) {
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	providerType, err := validateGitProviderType(in.Body.ProviderType)
	if err != nil {
		return nil, err
	}
	baseURL, err := validateGitProviderBaseURL(in.Body.BaseURL)
	if err != nil {
		return nil, err
	}
	authType, err := validateGitProviderAuthType(in.Body.AuthType)
	if err != nil {
		return nil, err
	}
	secret := strings.TrimSpace(in.Body.AuthSecret)
	if authType == store.GitSyncAuthToken && secret == "" {
		return nil, huma.Error400BadRequest("auth_secret is required when auth_type is token")
	}
	var secretBytes []byte
	if authType == store.GitSyncAuthToken {
		secretBytes = []byte(secret)
	}
	created, err := s.store.CreateGitProvider(ctx, store.CreateGitProviderParams{
		Name: name, ProviderType: providerType, BaseURL: baseURL,
		AuthType: authType, AuthSecret: secretBytes,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "git_provider.create", "git_provider", created.ID, created.Name, map[string]any{
		"name": created.Name, "provider_type": string(created.ProviderType),
		"base_url": created.BaseURL, "auth_type": string(created.AuthType),
		"has_auth_secret": created.HasAuthSecret,
	})
	response, err := s.gitProviderResponseFor(ctx, created)
	if err != nil {
		return nil, err
	}
	return &gitProviderOutput{Body: response}, nil
}

func (s *Server) updateGitProvider(ctx context.Context, in *updateGitProviderInput) (*gitProviderOutput, error) {
	current, err := s.store.GetGitProviderByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	params := store.UpdateGitProviderParams{}
	changed := make([]string, 0, 5)
	if in.Body.Name != nil {
		name, err := requiredText("name", *in.Body.Name)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		params.Name = &name
		changed = append(changed, "name")
	}
	if in.Body.ProviderType != nil {
		providerType, err := validateGitProviderType(*in.Body.ProviderType)
		if err != nil {
			return nil, err
		}
		params.ProviderType = &providerType
		changed = append(changed, "provider_type")
	}
	if in.Body.BaseURL != nil {
		baseURL, err := validateGitProviderBaseURL(*in.Body.BaseURL)
		if err != nil {
			return nil, err
		}
		params.BaseURL = &baseURL
		changed = append(changed, "base_url")
	}
	effectiveAuthType := current.AuthType
	if in.Body.AuthType != nil {
		authType, err := validateGitProviderAuthType(*in.Body.AuthType)
		if err != nil {
			return nil, err
		}
		params.AuthType = &authType
		effectiveAuthType = authType
		changed = append(changed, "auth_type")
	}
	var newSecret []byte
	if in.Body.AuthSecret != nil {
		secret := strings.TrimSpace(*in.Body.AuthSecret)
		newSecret = []byte(secret)
		params.AuthSecret = newSecret
		changed = append(changed, "auth_secret")
	}
	if effectiveAuthType == store.GitSyncAuthNone {
		params.AuthSecret = []byte{}
		newSecret = []byte{}
	}
	effectiveHasSecret := current.HasAuthSecret
	if in.Body.AuthSecret != nil {
		effectiveHasSecret = len(newSecret) > 0
	}
	if effectiveAuthType == store.GitSyncAuthToken && !effectiveHasSecret {
		return nil, huma.Error400BadRequest("auth_secret is required when auth_type is token")
	}
	updated, err := s.store.UpdateGitProvider(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "git_provider.update", "git_provider", updated.ID, updated.Name, map[string]any{
		"name": updated.Name, "changed_fields": changed,
		"provider_type": string(updated.ProviderType), "base_url": updated.BaseURL,
		"auth_type": string(updated.AuthType), "has_auth_secret": updated.HasAuthSecret,
	})
	response, err := s.gitProviderResponseFor(ctx, updated)
	if err != nil {
		return nil, err
	}
	return &gitProviderOutput{Body: response}, nil
}

func (s *Server) deleteGitProvider(ctx context.Context, in *gitProviderIDInput) (*deleteOutput, error) {
	current, err := s.store.GetGitProviderByID(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.store.DeleteGitProvider(ctx, in.ID); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, huma.Error409Conflict("git provider is still referenced by a sync")
		}
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "git_provider.delete", "git_provider", current.ID, current.Name, map[string]any{
		"name": current.Name,
	})
	return &deleteOutput{}, nil
}
