package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

// ownerAPITokenResponse is the serialised personal access token. TokenHash is
// deliberately absent and Token (the plaintext) is only set on the creation
// response.
type ownerAPITokenResponse struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	Fingerprint string     `json:"fingerprint"`
	Masked      string     `json:"masked"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Token       string     `json:"token,omitempty"`
}

type ownerAPITokenListResponse struct {
	Tokens []ownerAPITokenResponse `json:"tokens"`
}

type ownerAPITokenListOutput struct{ Body ownerAPITokenListResponse }

type ownerAPITokenOutput struct{ Body ownerAPITokenResponse }

type createOwnerAPITokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays *int   `json:"expires_in_days,omitempty"`
}

type createOwnerAPITokenInput struct {
	Body createOwnerAPITokenRequest
}

type revokeOwnerAPITokenInput struct {
	TokenID string `path:"id" doc:"Owner API token id"`
}

func toOwnerAPITokenResponse(token *store.OwnerAPIToken) ownerAPITokenResponse {
	return ownerAPITokenResponse{
		ID:          token.ID,
		Name:        token.Name,
		Prefix:      token.TokenPrefix,
		Fingerprint: token.TokenFingerprint,
		Masked:      token.Masked(),
		LastUsedAt:  token.LastUsedAt,
		RevokedAt:   token.RevokedAt,
		ExpiresAt:   token.ExpiresAt,
		CreatedAt:   token.CreatedAt,
	}
}

// requireInitializedOwnerAuth is a defense-in-depth check for every token CRUD
// handler: the middleware already gates these routes, but the handlers must
// never mint/revoke a durable credential without an authenticated owner.
// Token CRUD is admin-of-admin: it requires a real cookie session. Personal
// access tokens and Bearer session tokens are rejected with 403.
func (s *Server) requireInitializedOwnerAuth(ctx context.Context) error {
	if err := requireCookieSessionAuth(ctx); err != nil {
		return err
	}
	initialized, err := s.store.IsOwnerInitialized(ctx)
	if err != nil {
		return apiError(err)
	}
	if !initialized {
		return huma.Error401Unauthorized("owner account is not initialized")
	}
	return nil
}

func (s *Server) registerOwnerTokenOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listOwnerAPITokens",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/auth/tokens",
		Summary:     "List owner personal API tokens (masked)",
		Tags:        []string{"auth"},
	}, s.listOwnerAPITokens)
	huma.Register(api, huma.Operation{
		OperationID:   "createOwnerAPIToken",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/auth/tokens",
		Summary:       "Create an owner personal API token (plaintext returned once)",
		Tags:          []string{"auth"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.createOwnerAPIToken)
	huma.Register(api, huma.Operation{
		OperationID:   "revokeOwnerAPIToken",
		Method:        http.MethodDelete,
		Path:          apiPrefix + "/auth/tokens/{id}",
		Summary:       "Revoke an owner personal API token",
		Tags:          []string{"auth"},
		DefaultStatus: http.StatusNoContent,
	}, s.revokeOwnerAPIToken)
}

func (s *Server) listOwnerAPITokens(ctx context.Context, _ *struct{}) (*ownerAPITokenListOutput, error) {
	if err := s.requireInitializedOwnerAuth(ctx); err != nil {
		return nil, err
	}
	tokens, err := s.store.ListOwnerAPITokens(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]ownerAPITokenResponse, 0, len(tokens))
	for i := range tokens {
		out = append(out, toOwnerAPITokenResponse(&tokens[i]))
	}
	return &ownerAPITokenListOutput{Body: ownerAPITokenListResponse{Tokens: out}}, nil
}

// createOwnerAPIToken mints a drey_pat_ token and returns the plaintext exactly
// once. Listings only ever expose prefix and fingerprint metadata.
func (s *Server) createOwnerAPIToken(ctx context.Context, in *createOwnerAPITokenInput) (*ownerAPITokenOutput, error) {
	if err := s.requireInitializedOwnerAuth(ctx); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Body.Name)
	if name == "" {
		return nil, huma.Error400BadRequest("name must not be empty")
	}
	var expiresAt *time.Time
	if in.Body.ExpiresInDays != nil {
		days := *in.Body.ExpiresInDays
		if days == 0 {
			expiresAt = nil
		} else if days < 1 || days > 3650 {
			return nil, huma.Error400BadRequest("expires_in_days must be 0 (never) or between 1 and 3650")
		} else {
			value := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
			expiresAt = &value
		}
	}
	token, plaintext, err := s.store.CreateOwnerAPITokenWithExpiry(ctx, name, expiresAt)
	if err != nil {
		return nil, apiError(err)
	}
	auditDetail := map[string]any{
		"name":        token.Name,
		"prefix":      token.TokenPrefix,
		"fingerprint": token.TokenFingerprint,
	}
	if token.ExpiresAt != nil {
		auditDetail["expires_at"] = token.ExpiresAt.UTC().Format(time.RFC3339)
	}
	s.recordAdminAudit(ctx, "api_token.create", "owner_api_token", token.ID, token.Name, auditDetail)
	response := toOwnerAPITokenResponse(token)
	response.Token = plaintext
	return &ownerAPITokenOutput{Body: response}, nil
}

func (s *Server) revokeOwnerAPIToken(ctx context.Context, in *revokeOwnerAPITokenInput) (*deleteOutput, error) {
	if err := s.requireInitializedOwnerAuth(ctx); err != nil {
		return nil, err
	}
	token, err := s.store.GetOwnerAPIToken(ctx, in.TokenID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := s.store.RevokeOwnerAPIToken(ctx, token.ID); err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "api_token.revoke", "owner_api_token", token.ID, token.Name, map[string]any{
		"name":        token.Name,
		"prefix":      token.TokenPrefix,
		"fingerprint": token.TokenFingerprint,
	})
	return &deleteOutput{}, nil
}
