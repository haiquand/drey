package api

import (
	"net/http"
	"testing"

	"github.com/haiquand/drey/internal/core"
)

func TestGitOpsOnlyAllowsRepoCopyAndBlocksRepoCreate(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.GitOpsOnly = true })
	src := env.createRepositoryViaStore("go-src", "/srv/restic/go-src", "pw1")
	dst := env.createRepositoryViaStore("go-dst", "/srv/restic/go-dst", "pw2")

	// Regular repo creation stays blocked (403).
	if got := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "blocked", "type": "local", "location": t.TempDir(), "origin": "init", "password": "pw3",
	}).Code; got != http.StatusForbidden {
		t.Fatalf("POST /api/v1/repos in gitops-only = %d, want 403", got)
	}

	// Manual maintenance copy is allowed.
	rec := env.request(http.MethodPost, "/api/v1/repos/"+dst.ID+"/copy", map[string]any{
		"from_repo": src.Name,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/repos/{id}/copy in gitops-only = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp copyRepositoryResponse
	decodeBody(t, rec, &resp)
	if resp.Operation != string(core.OperationCopy) || resp.Status != "completed" {
		t.Fatalf("unexpected copy response: %+v", resp)
	}
}
