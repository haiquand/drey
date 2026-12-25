package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/store"
)

func requireGitOpsOnlyForbidden(t *testing.T, rec *httptest.ResponseRecorder, label string) {
	t.Helper()
	if rec.Code != http.StatusForbidden {
		t.Fatalf("%s status = %d, want 403 Forbidden: %s", label, rec.Code, rec.Body.String())
	}
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s invalid JSON error body %q: %v", label, rec.Body.String(), err)
	}
	if payload.Error.Code != ErrCodeGitOpsOnlyMode {
		t.Fatalf("%s error.code = %q, want %q (body=%s)", label, payload.Error.Code, ErrCodeGitOpsOnlyMode, rec.Body.String())
	}
}

func TestGitOpsOnlyStateField(t *testing.T) {
	t.Parallel()
	defaultEnv := newTestEnv(t)
	rec := defaultEnv.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("default state status = %d: %s", rec.Code, rec.Body.String())
	}
	var defaultBody stateResponse
	decodeBody(t, rec, &defaultBody)
	if defaultBody.GitOpsOnly {
		t.Fatal("default /state gitops_only = true, want false")
	}

	strictEnv := newTestEnv(t, func(cfg *Config) { cfg.GitOpsOnly = true })
	rec = strictEnv.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("strict state status = %d: %s", rec.Code, rec.Body.String())
	}
	var strictBody stateResponse
	decodeBody(t, rec, &strictBody)
	if !strictBody.GitOpsOnly {
		t.Fatal("strict /state gitops_only = false, want true")
	}
}

func TestGitOpsOnlyBlocksDeclarativeWrites(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.GitOpsOnly = true })
	ctx := context.Background()
	repo := env.createRepositoryViaStore("strict-repo", "/srv/restic/strict", "pw")
	source, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "strict-source", Paths: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	backup := env.createBackupViaStore("strict-backup", repo, "/data")

	blocked := []struct {
		label  string
		method string
		path   string
		body   any
	}{
		{"POST /repos", http.MethodPost, "/api/v1/repos", map[string]any{"name": "x"}},
		{"PATCH /repos/{id}", http.MethodPatch, "/api/v1/repos/" + repo.ID, map[string]any{"name": "y"}},
		{"DELETE /repos/{id}", http.MethodDelete, "/api/v1/repos/" + repo.ID, nil},
		{"POST /repos/yaml", http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"PUT /repos/{id}/yaml", http.MethodPut, "/api/v1/repos/" + repo.ID + "/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"POST /sources", http.MethodPost, "/api/v1/sources", map[string]any{"name": "s", "paths": []string{"/data"}}},
		{"PUT /sources/{id}", http.MethodPut, "/api/v1/sources/" + source.ID, map[string]any{"name": "s2"}},
		{"DELETE /sources/{id}", http.MethodDelete, "/api/v1/sources/" + source.ID, nil},
		{"POST /sources/yaml", http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"PUT /sources/{id}/yaml", http.MethodPut, "/api/v1/sources/" + source.ID + "/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"POST /backups", http.MethodPost, "/api/v1/backups", map[string]any{"name": "b", "repo_id": repo.ID, "sources": []string{"/data"}}},
		{"PATCH /backups/{id}", http.MethodPatch, "/api/v1/backups/" + backup.ID, map[string]any{"name": "b2"}},
		{"DELETE /backups/{id}", http.MethodDelete, "/api/v1/backups/" + backup.ID, nil},
		{"POST /backups/yaml", http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"PUT /backups/{id}/yaml", http.MethodPut, "/api/v1/backups/" + backup.ID + "/yaml", map[string]any{"yaml": "version: 1\n"}},
		{"path normalization //repos", http.MethodPost, "/api/v1//repos", map[string]any{"name": "bypass"}},
		{"path traversal ../sources", http.MethodPost, "/api/v1/other/../sources", map[string]any{"name": "bypass"}},
	}
	for _, tc := range blocked {
		t.Run(tc.label, func(t *testing.T) {
			rec := env.request(tc.method, tc.path, tc.body)
			requireGitOpsOnlyForbidden(t, rec, tc.label)
		})
	}

	// POST /api/v1/yaml/apply rejects bundles containing repositories, sources,
	// backups, or jobs, while still allowing hook-only bundles.
	yamlBlocked := []struct {
		label string
		yaml  string
	}{
		{"bundle repository", "version: 1\nrepositories:\n  - name: r\n    type: local\n    location: /tmp/r\n    password: p\n"},
		{"bundle source", "version: 1\nsources:\n  - name: s\n    paths: [/tmp/src]\n"},
		{"bundle backup", "version: 1\nbackups:\n  - name: b\n    repo_name: strict-repo\n    paths: [/tmp/src]\n"},
		{"bundle job", "version: 1\njobs:\n  - name: j\n    steps:\n      - id: s\n        uses: approval\n"},
	}
	for _, tc := range yamlBlocked {
		t.Run("yaml/apply "+tc.label, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": tc.yaml})
			requireGitOpsOnlyForbidden(t, rec, tc.label)
		})
	}

	// Confirm the seeded entities remain intact and untouched.
	if _, err := env.store.GetRepository(ctx, repo.ID); err != nil {
		t.Fatalf("repository unexpectedly removed: %v", err)
	}
	if _, err := env.store.GetSource(ctx, source.ID); err != nil {
		t.Fatalf("source unexpectedly removed: %v", err)
	}
	if _, err := env.store.GetBackup(ctx, backup.ID); err != nil {
		t.Fatalf("backup unexpectedly removed: %v", err)
	}
}

func TestGitOpsOnlyAllowsOperationalAndNonDeclarativeEndpoints(t *testing.T) {
	t.Parallel()
	runtime := &fakeJobRuntime{}
	syncEngine := &fakeGitSyncEngine{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.GitOpsOnly = true
		cfg.Jobs = runtime
		cfg.GitSyncs = syncEngine
	})
	ctx := context.Background()
	repoDir := t.TempDir()
	restoreTarget := t.TempDir()
	repo := env.createRepositoryViaStore("ops-repo", repoDir, "pw")
	backup := env.createBackupViaStore("ops-backup", repo, t.TempDir())
	proc := createM3Job(t, env.store, "ops-job")

	// Safe read endpoints remain accessible.
	for _, path := range []string{
		"/api/v1/state",
		"/api/v1/repos",
		"/api/v1/sources",
		"/api/v1/backups",
		"/api/v1/jobs",
		"/api/v1/repos/" + repo.ID + "/snapshots",
	} {
		rec := env.request(http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Operational triggers, maintenance, restore, tokens, pause/resume.
	rec := env.request(http.MethodPost, "/api/v1/repos/validate-path", map[string]any{"location": repoDir})
	if rec.Code == http.StatusForbidden {
		t.Fatalf("POST /repos/validate-path blocked in gitops_only: %s", rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/check", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /repos/{id}/check status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/unlock", map[string]any{}); rec.Code == http.StatusForbidden || rec.Code == http.StatusBadRequest {
		t.Fatalf("POST /repos/{id}/unlock unexpected status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/restore", map[string]any{
		"snapshot_id": "latest", "target": restoreTarget,
	}); rec.Code == http.StatusForbidden || rec.Code == http.StatusBadRequest {
		t.Fatalf("POST /repos/{id}/restore unexpected status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/tokens", map[string]any{"name": "agent-tok"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /repos/{id}/tokens status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var tokenResp struct {
		ID string `json:"id"`
	}
	decodeBody(t, rec, &tokenResp)
	if rec = env.request(http.MethodDelete, "/api/v1/repos/"+repo.ID+"/tokens/"+tokenResp.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /repos/{id}/tokens/{tokenID} status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("POST /backups/{id}/backup status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/backups/pause-all", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /backups/pause-all status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/backups/resume-all", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /backups/resume-all status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPost, "/api/v1/jobs/"+proc.ID+"/run", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /jobs/{id}/run status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var runTrig jobRunTriggerResponse
	decodeBody(t, rec, &runTrig)
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: runTrig.JobRunID, StepID: "gate", Action: store.JobStepApproval,
		Status: store.JobStepWaitingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	if rec = env.request(http.MethodPost, "/api/v1/job-runs/"+runTrig.JobRunID+"/steps/gate/approve", map[string]any{"approved_by": "owner"}); rec.Code != http.StatusAccepted {
		t.Fatalf("approve status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/job-runs/"+runTrig.JobRunID+"/cancel", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d, want 202: %s", rec.Code, rec.Body.String())
	}

	// Hooks, hook-only yaml/apply, yaml/plan, yaml/format, git-providers, agents, settings, syncs.
	hookYAML := "version: 1\nhooks:\n  - name: ops-hook\n    enabled: true\n    http:\n      url: https://hooks.example.test/ops\n      method: POST\n"
	if rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": hookYAML}); rec.Code != http.StatusOK {
		t.Fatalf("hook-only yaml/apply status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": hookYAML}); rec.Code != http.StatusOK {
		t.Fatalf("POST /yaml/plan status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/yaml/format", map[string]any{"yaml": hookYAML}); rec.Code != http.StatusOK {
		t.Fatalf("POST /yaml/format status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/hooks", map[string]any{
		"name": "direct-hook", "type": "http", "config": map[string]any{"url": "https://hooks.example.test/d"},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST /hooks status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "node-1"}); rec.Code != http.StatusCreated {
		t.Fatalf("POST /agents status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "gh", "base_url": "https://github.com", "auth_type": "none",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST /git-providers status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPut, "/api/v1/settings/system", map[string]any{
		"max_concurrent_backups": 2,
	}); rec.Code != http.StatusOK {
		t.Fatalf("PUT /settings/system status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "strict-sync", "repo_url": "https://example.test/repo.git", "branch": "main",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /syncs status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var createdSync struct {
		ID string `json:"id"`
	}
	decodeBody(t, rec, &createdSync)
	if rec = env.request(http.MethodPost, "/api/v1/syncs/"+createdSync.ID+"/plan", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /syncs/{id}/plan status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/syncs/"+createdSync.ID+"/apply", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("POST /syncs/{id}/apply status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestGitOpsOnlyDefaultModeAllowsDeclarativeWrites(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "default-source", "paths": []string{"/tmp/default-source"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("default POST /sources status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	repo := env.createRepositoryViaStore("default-repo", t.TempDir(), "pw")
	rec = env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "default-backup", "repo_id": repo.ID, "sources": []string{"/tmp/default-source"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("default POST /backups status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
}

func TestGitOpsOnlyWebhookTriggersAutoApply(t *testing.T) {
	t.Parallel()
	fakeEngine := &fakeGitSyncEngine{
		applyFn: func(_ context.Context, _ gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
			return &gitopssync.ApplyResult{Status: store.GitSyncStatusSucceeded}, nil
		},
	}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.GitOpsOnly = true
		cfg.GitSyncs = fakeEngine
	})
	secret := "super-secret-webhook-key"
	enabled := true
	syncCfg, err := env.store.CreateGitSync(context.Background(), store.CreateGitSyncParams{
		Name:           "webhook-strict",
		RepoURL:        "https://example.test/repo.git",
		Branch:         "main",
		WebhookEnabled: &enabled,
		WebhookSecret:  []byte(secret),
		AutoApply:      false,
		Enabled:        &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"ref":"refs/heads/main"}`
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/hooks/github/sync/"+syncCfg.ID, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", sig)
	req.Header.Set("X-GitHub-Delivery", "delivery-strict-1")
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("webhook status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	fakeEngine.mu.Lock()
	applyCalls := len(fakeEngine.applyCalls)
	var gotApply gitopssync.ApplyRequest
	if applyCalls > 0 {
		gotApply = fakeEngine.applyCalls[0]
	}
	fakeEngine.mu.Unlock()
	if applyCalls != 1 || !gotApply.AutoApply || gotApply.Trigger != store.AuditTriggerWebhook {
		t.Fatalf("webhook in gitops_only mode did not auto-apply: calls=%d req=%+v", applyCalls, gotApply)
	}
}
