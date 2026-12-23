package api

import (
	"time"

	"github.com/haiquand/drey/internal/store"
)

// tokenResponse describes an Agent token. TokenHash is deliberately absent and
// Token (the plaintext) is only ever set on the creation response.
type tokenResponse struct {
	ID          string     `json:"id"`
	RepoID      string     `json:"repo_id"`
	Name        string     `json:"name"`
	Prefix      string     `json:"prefix"`
	Fingerprint string     `json:"fingerprint"`
	Masked      string     `json:"masked"`
	AppendOnly  bool       `json:"append_only"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	Token       string     `json:"token,omitempty"`
}

type tokenListResponse struct {
	Tokens []tokenResponse `json:"tokens"`
}

type createTokenRequest struct {
	Name       string `json:"name"`
	AppendOnly bool   `json:"append_only,omitempty" doc:"Ignored for backward compatibility; repository tokens are always append-only"`
}

func toTokenResponse(token *store.RepoToken) tokenResponse {
	return tokenResponse{
		ID:          token.ID,
		RepoID:      token.RepoID,
		Name:        token.Name,
		Prefix:      token.TokenPrefix,
		Fingerprint: token.TokenFingerprint,
		Masked:      token.Masked(),
		AppendOnly:  true,
		LastUsedAt:  token.LastUsedAt,
		CreatedAt:   token.CreatedAt,
		RevokedAt:   token.RevokedAt,
	}
}
