package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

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
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	Token       string     `json:"token,omitempty"`
}

type tokenListResponse struct {
	Tokens []tokenResponse `json:"tokens"`
}

type createTokenRequest struct {
	Name       string `json:"name"`
	AppendOnly bool   `json:"append_only"`
}

func toTokenResponse(token *store.RepoToken) tokenResponse {
	return tokenResponse{
		ID:          token.ID,
		RepoID:      token.RepoID,
		Name:        token.Name,
		Prefix:      token.TokenPrefix,
		Fingerprint: token.TokenFingerprint,
		Masked:      token.Masked(),
		AppendOnly:  token.AppendOnly,
		CreatedAt:   token.CreatedAt,
		RevokedAt:   token.RevokedAt,
	}
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "repoID")
	if _, err := s.store.GetRepository(r.Context(), repoID); err != nil {
		writeStoreError(w, err)
		return
	}
	tokens, err := s.store.ListRepoTokens(r.Context(), repoID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]tokenResponse, 0, len(tokens))
	for i := range tokens {
		out = append(out, toTokenResponse(&tokens[i]))
	}
	writeJSON(w, http.StatusOK, tokenListResponse{Tokens: out})
}

// handleCreateToken mints a token and returns the plaintext exactly once.
func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "repoID")
	if _, err := s.store.GetRepository(r.Context(), repoID); err != nil {
		writeStoreError(w, err)
		return
	}
	var req createTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	name, err := requiredText("name", req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	token, plaintext, err := s.store.CreateRepoToken(r.Context(), repoID, name, req.AppendOnly)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	response := toTokenResponse(token)
	response.Token = plaintext
	writeJSON(w, http.StatusCreated, response)
}

// handleRevokeToken revokes one token of a repository.
func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	repoID := chi.URLParam(r, "repoID")
	tokenID := chi.URLParam(r, "tokenID")
	token, err := s.store.GetRepoToken(r.Context(), tokenID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if token.RepoID != repoID {
		// A token that belongs to another repository is indistinguishable from a
		// token that does not exist.
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if err := s.store.RevokeRepoToken(r.Context(), tokenID); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
