package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestCreateTokenReturnsPlaintextOnce(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("token-repo", "/srv/restic/token", "p")

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{
		"name":        "agent",
		"append_only": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created tokenResponse
	decodeBody(t, rec, &created)
	if !strings.HasPrefix(created.Token, "drey_rp_") || len(created.Token) != 51 {
		t.Fatalf("plaintext token = %q, want a 51 character drey_rp_ token", created.Token)
	}
	if !created.AppendOnly || created.Name != "agent" || created.RepoID != repository.ID {
		t.Fatalf("token response = %+v", created)
	}
	if created.Prefix == "" || created.Fingerprint == "" || created.Masked == "" {
		t.Fatalf("token response lacks display metadata: %+v", created)
	}
	if strings.Contains(rec.Body.String(), "token_hash") {
		t.Fatalf("response exposes the token hash: %s", rec.Body.String())
	}

	// The plaintext is verifiable at the store and never appears again.
	if _, err := env.store.VerifyRepoToken(t.Context(), created.Token); err != nil {
		t.Fatalf("VerifyRepoToken() error = %v", err)
	}
	list := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/tokens", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	if strings.Contains(list.Body.String(), created.Token) {
		t.Fatalf("list leaks the plaintext token: %s", list.Body.String())
	}
	var body tokenListResponse
	decodeBody(t, list, &body)
	if len(body.Tokens) != 1 {
		t.Fatalf("tokens = %d, want 1", len(body.Tokens))
	}
	if body.Tokens[0].Token != "" {
		t.Fatalf("listed token carries a plaintext value: %q", body.Tokens[0].Token)
	}
	if body.Tokens[0].Masked != created.Masked {
		t.Fatalf("masked = %q, want %q", body.Tokens[0].Masked, created.Masked)
	}
}

func TestListTokensMasksMetadataOnly(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("token-list", "/srv/restic/tokenlist", "p")
	_, plaintext, err := env.store.CreateRepoToken(t.Context(), repository.ID, "agent-a", false)
	if err != nil {
		t.Fatalf("CreateRepoToken() error = %v", err)
	}
	tokens, err := env.store.ListRepoTokens(t.Context(), repository.ID)
	if err != nil {
		t.Fatalf("ListRepoTokens() error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/tokens", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, plaintext) {
		t.Fatalf("response leaks plaintext: %s", body)
	}
	if strings.Contains(body, tokens[0].TokenHash) {
		t.Fatalf("response leaks the token hash: %s", body)
	}
	var decoded tokenListResponse
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Tokens) != 1 || decoded.Tokens[0].Token != "" || decoded.Tokens[0].Prefix == "" {
		t.Fatalf("tokens = %+v", decoded.Tokens)
	}
}

func TestRevokeToken(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("token-revoke", "/srv/restic/revoke", "p")
	created := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{"name": "agent"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", created.Code)
	}
	var token tokenResponse
	decodeBody(t, created, &token)

	rec := env.request(http.MethodDelete, "/api/v1/repos/"+repository.ID+"/tokens/"+token.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.VerifyRepoToken(t.Context(), token.Token); err == nil {
		t.Fatal("revoked token still verifies")
	}
	if got := env.request(http.MethodDelete, "/api/v1/repos/"+repository.ID+"/tokens/missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing token status = %d, want 404", got)
	}
}

func TestTokenRoutesAreRepositoryScoped(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	first := env.createRepositoryViaStore("scope-a", "/srv/restic/a", "p")
	second := env.createRepositoryViaStore("scope-b", "/srv/restic/b", "p")
	created := env.request(http.MethodPost, "/api/v1/repos/"+first.ID+"/tokens", map[string]any{"name": "agent"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", created.Code)
	}
	var token tokenResponse
	decodeBody(t, created, &token)

	// A token of another repository is indistinguishable from a missing one.
	if got := env.request(http.MethodDelete, "/api/v1/repos/"+second.ID+"/tokens/"+token.ID, nil).Code; got != http.StatusNotFound {
		t.Fatalf("cross-repository revoke status = %d, want 404", got)
	}
	// The token is still active.
	if _, err := env.store.VerifyRepoToken(t.Context(), token.Token); err != nil {
		t.Fatalf("VerifyRepoToken() error = %v", err)
	}
	if got := env.request(http.MethodGet, "/api/v1/repos/missing/tokens", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repository status = %d, want 404", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/missing/tokens", map[string]any{"name": "x"}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repository create status = %d, want 404", got)
	}
}

func TestCreateTokenValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("token-validation", "/srv/restic/tv", "p")
	if got := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{"name": " "}).Code; got != http.StatusBadRequest {
		t.Fatalf("blank name status = %d, want 400", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", "{oops").Code; got != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{"name": "dupe"}).Code; got != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{"name": "dupe"}).Code; got != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409", got)
	}
}

var _ = store.RunStatusRunning
