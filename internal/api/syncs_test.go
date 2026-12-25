package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/store"
)

type fakeGitSyncEngine struct {
	mu         sync.Mutex
	planCalls  []gitopssync.PlanRequest
	applyCalls []gitopssync.ApplyRequest
	planFn     func(context.Context, gitopssync.PlanRequest) (*gitopssync.SyncPlan, error)
	applyFn    func(context.Context, gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error)
}

func (f *fakeGitSyncEngine) PlanWithRequest(ctx context.Context, req gitopssync.PlanRequest) (*gitopssync.SyncPlan, error) {
	f.mu.Lock()
	f.planCalls = append(f.planCalls, req)
	fn := f.planFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &gitopssync.SyncPlan{
		SyncID:      req.SyncID,
		SyncName:    "prod",
		ManagedBy:   "git:prod",
		CommitSHA:   "commit-abc",
		GeneratedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Items:       []gitopssync.PlanItem{},
	}, nil
}

func (f *fakeGitSyncEngine) Apply(ctx context.Context, req gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
	f.mu.Lock()
	f.applyCalls = append(f.applyCalls, req)
	fn := f.applyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &gitopssync.ApplyResult{
		Plan: &gitopssync.SyncPlan{
			SyncID:    req.SyncID,
			SyncName:  "prod",
			ManagedBy: "git:prod",
			CommitSHA: "commit-abc",
			Items:     []gitopssync.PlanItem{},
		},
		Status:    store.GitSyncStatusSucceeded,
		Applied:   1,
		Created:   1,
		CommitSHA: "commit-abc",
	}, nil
}

func (f *fakeGitSyncEngine) counts() (plans, applies int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.planCalls), len(f.applyCalls)
}

func (f *fakeGitSyncEngine) lastPlan() gitopssync.PlanRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.planCalls) == 0 {
		return gitopssync.PlanRequest{}
	}
	return f.planCalls[len(f.planCalls)-1]
}

func (f *fakeGitSyncEngine) lastApply() gitopssync.ApplyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.applyCalls) == 0 {
		return gitopssync.ApplyRequest{}
	}
	return f.applyCalls[len(f.applyCalls)-1]
}

type fakeSyncCleaner struct {
	mu      sync.Mutex
	cleaned []string
	err     error
}

func (f *fakeSyncCleaner) Cleanup(syncID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.cleaned = append(f.cleaned, syncID)
	return nil
}

type fakeSyncNotifier struct {
	mu      sync.Mutex
	reloads int
	err     error
}

func (f *fakeSyncNotifier) Reload(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloads++
	return f.err
}

func (f *fakeSyncNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reloads
}

func newSyncAPIEnv(t *testing.T, extra ...func(*Config)) (*testEnv, *fakeGitSyncEngine, *fakeSyncCleaner, *fakeSyncNotifier) {
	t.Helper()
	engine := &fakeGitSyncEngine{}
	cleaner := &fakeSyncCleaner{}
	notifier := &fakeSyncNotifier{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.GitSyncs = engine
		cfg.SyncWorkspaceCleaner = cleaner
		cfg.Syncs = notifier
		cfg.PublicURL = "https://drey.example.com"
		for _, mutate := range extra {
			mutate(cfg)
		}
	})
	return env, engine, cleaner, notifier
}

func TestGitSyncCRUDWebhookSecretRotateAndRenameRejection(t *testing.T) {
	t.Parallel()
	env, _, cleaner, notifier := newSyncAPIEnv(t)
	const pat = "ghp_test_sync_pat_secret_1234567890"

	rec := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name":              "prod",
		"repo_url":          "https://example.com/infra.git",
		"branch":            "main",
		"scan_paths":        []string{"."},
		"auth_type":         "token",
		"auth_secret":       pat,
		"poll_interval_sec": 120,
		"auto_apply":        true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sync status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), pat) {
		t.Fatalf("create response leaked PAT: %s", rec.Body.String())
	}
	var created gitSyncResponse
	decodeBody(t, rec, &created)
	if created.ID == "" || created.Name != "prod" || !created.HasAuthSecret || !created.HasWebhookSecret {
		t.Fatalf("created sync = %+v", created)
	}
	if len(created.WebhookSecret) < 64 {
		t.Fatalf("webhook secret length = %d, want high entropy", len(created.WebhookSecret))
	}
	if !strings.Contains(created.WebhookURL, "/hooks/generic/sync/"+created.Name) ||
		!strings.HasPrefix(created.WebhookURL, "https://drey.example.com") {
		t.Fatalf("webhook_url = %q", created.WebhookURL)
	}
	if notifier.count() != 1 {
		t.Fatalf("sync reload count after create = %d, want 1", notifier.count())
	}
	authSecret, err := env.store.DecryptGitSyncAuthSecret(context.Background(), created.ID)
	if err != nil || string(authSecret) != pat {
		t.Fatalf("stored PAT = %q, %v", authSecret, err)
	}
	webhookSecret, err := env.store.DecryptGitSyncWebhookSecret(context.Background(), created.ID)
	if err != nil || string(webhookSecret) != created.WebhookSecret {
		t.Fatalf("stored webhook secret mismatch: %q, %v", webhookSecret, err)
	}

	// List and get never return secrets or sealed bytes.
	for _, path := range []string{"/api/v1/syncs", "/api/v1/syncs/" + created.ID} {
		rec = env.request(http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		for _, forbidden := range []string{pat, created.WebhookSecret, "sealed", `"auth_secret"`} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("GET %s leaked %q: %s", path, forbidden, raw)
			}
		}
	}

	// Rename is rejected while the sync exists.
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{"name": "renamed"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("rename status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	unchanged, err := env.store.GetGitSyncByID(context.Background(), created.ID)
	if err != nil || unchanged.Name != "prod" {
		t.Fatalf("rename mutated sync: %+v, %v", unchanged, err)
	}

	const rotatedPAT = "ghp_rotated_pat_secret_0987654321"
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
		"branch":      "release",
		"auth_secret": rotatedPAT,
		"auto_apply":  false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update sync status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated gitSyncResponse
	decodeBody(t, rec, &updated)
	if updated.Branch != "release" || updated.AutoApply || updated.WebhookSecret != "" {
		t.Fatalf("updated sync = %+v", updated)
	}
	if strings.Contains(rec.Body.String(), rotatedPAT) {
		t.Fatalf("update response leaked PAT: %s", rec.Body.String())
	}
	authSecret, _ = env.store.DecryptGitSyncAuthSecret(context.Background(), created.ID)
	if string(authSecret) != rotatedPAT {
		t.Fatalf("rotated PAT = %q, want %q", authSecret, rotatedPAT)
	}

	rec = env.request(http.MethodPost, "/api/v1/syncs/"+created.ID+"/rotate-webhook-secret", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d: %s", rec.Code, rec.Body.String())
	}
	var rotated gitSyncResponse
	decodeBody(t, rec, &rotated)
	if rotated.WebhookSecret == "" || rotated.WebhookSecret == created.WebhookSecret {
		t.Fatalf("rotated webhook secret not new: %+v", rotated)
	}
	webhookSecret, _ = env.store.DecryptGitSyncWebhookSecret(context.Background(), created.ID)
	if string(webhookSecret) != rotated.WebhookSecret {
		t.Fatalf("stored rotated webhook secret mismatch")
	}
	if got, _ := env.store.DecryptGitSyncAuthSecret(context.Background(), created.ID); string(got) != rotatedPAT {
		t.Fatalf("rotation changed PAT unexpectedly")
	}

	rec = env.request(http.MethodDelete, "/api/v1/syncs/"+created.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(cleaner.cleaned) != 1 || cleaner.cleaned[0] != created.ID {
		t.Fatalf("workspace cleanup calls = %v", cleaner.cleaned)
	}
	if notifier.count() != 3 {
		t.Fatalf("sync reload count = %d, want 3", notifier.count())
	}
	if rec = env.request(http.MethodGet, "/api/v1/syncs/"+created.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted sync status = %d, want 404", rec.Code)
	}

	// Audit actions are recorded without any secret material.
	audits, err := env.store.ListAudits(context.Background(), store.AuditFilter{ResourceType: "git_sync", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, audit := range audits {
		actions[audit.Action] = true
		raw, _ := json.Marshal(audit.Detail)
		rendered := string(raw) + " " + audit.ErrorMsg
		for _, secret := range []string{pat, rotatedPAT, created.WebhookSecret, rotated.WebhookSecret} {
			if strings.Contains(rendered, secret) {
				t.Fatalf("audit %s leaked secret %q: %s", audit.Action, secret, rendered)
			}
		}
	}
	for _, want := range []string{"sync.create", "sync.update", "sync.rotate_webhook_secret", "sync.delete"} {
		if !actions[want] {
			t.Fatalf("missing audit action %q in %v", want, actions)
		}
	}
}

func TestGitSyncPlanApplyAuditsAndPendingState(t *testing.T) {
	t.Parallel()
	env, engine, _, _ := newSyncAPIEnv(t)
	created, err := env.store.CreateGitSync(context.Background(), store.CreateGitSyncParams{
		Name: "prod", RepoURL: "https://example.com/infra.git",
		WebhookSecret: []byte("secret"),
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := env.request(http.MethodPost, "/api/v1/syncs/"+created.ID+"/plan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("plan status = %d: %s", rec.Code, rec.Body.String())
	}
	var plan gitopssync.SyncPlan
	decodeBody(t, rec, &plan)
	if plan.SyncID != created.ID || plan.CommitSHA != "commit-abc" {
		t.Fatalf("plan response = %+v", plan)
	}
	lastPlan := engine.lastPlan()
	if lastPlan.SyncID != created.ID || lastPlan.Trigger != "manual" || lastPlan.Actor != "admin" {
		t.Fatalf("plan request = %+v", lastPlan)
	}

	rec = env.request(http.MethodPost, "/api/v1/syncs/"+created.ID+"/apply", map[string]any{
		"expected_commit_sha": "commit-abc",
		"confirm_deletes":     true,
		"confirm_repo_names":  []string{"main-repo"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status = %d: %s", rec.Code, rec.Body.String())
	}
	var result gitopssync.ApplyResult
	decodeBody(t, rec, &result)
	if result.Status != store.GitSyncStatusSucceeded || result.CommitSHA != "commit-abc" {
		t.Fatalf("apply response = %+v", result)
	}
	lastApply := engine.lastApply()
	if lastApply.SyncID != created.ID || lastApply.ExpectedCommitSHA != "commit-abc" ||
		!lastApply.ConfirmDeletes || len(lastApply.ConfirmRepoNames) != 1 ||
		lastApply.Trigger != "manual" || lastApply.Actor != "admin" {
		t.Fatalf("apply request = %+v", lastApply)
	}

	// Seed audit records and verify both audit query endpoints.
	now := time.Now().UTC()
	for _, action := range []string{"sync.plan", "sync.apply"} {
		if _, err := env.store.RecordAudit(context.Background(), store.RecordAuditParams{
			Actor: "admin", Action: action, ResourceType: "git_sync",
			ResourceID: created.ID, ResourceName: created.Name,
			Status: store.AuditStatusSucceeded, Detail: map[string]any{"commit_sha": "commit-abc"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.RecordAudit(context.Background(), store.RecordAuditParams{
		Actor: "admin", Action: "sync.plan", ResourceType: "repository",
		ResourceID: "repo-other", Status: store.AuditStatusSucceeded,
	}); err != nil {
		t.Fatal(err)
	}
	_ = now

	rec = env.request(http.MethodGet, "/api/v1/syncs/"+created.ID+"/audits", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync audits status = %d: %s", rec.Code, rec.Body.String())
	}
	var syncAudits auditListResponse
	decodeBody(t, rec, &syncAudits)
	if len(syncAudits.Audits) != 2 {
		t.Fatalf("sync audits len = %d, want 2", len(syncAudits.Audits))
	}
	for _, audit := range syncAudits.Audits {
		if audit.ResourceType != "git_sync" || audit.ResourceID != created.ID {
			t.Fatalf("unexpected audit = %+v", audit)
		}
	}

	rec = env.request(http.MethodGet, "/api/v1/audits?resource_type=git_sync&resource_id="+created.ID+"&action=sync.plan&limit=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered audits status = %d: %s", rec.Code, rec.Body.String())
	}
	var filtered auditListResponse
	decodeBody(t, rec, &filtered)
	if len(filtered.Audits) != 1 || filtered.Audits[0].Action != "sync.plan" {
		t.Fatalf("filtered audits = %+v", filtered.Audits)
	}
	if rec = env.request(http.MethodGet, "/api/v1/audits?limit=0", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid audit limit status = %d, want 400", rec.Code)
	}

	// pending_sync_count reflects pending_approval syncs in GET /state.
	rec = env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var state stateResponse
	decodeBody(t, rec, &state)
	if state.PendingSyncCount != 0 {
		t.Fatalf("pending_sync_count = %d, want 0", state.PendingSyncCount)
	}
	pending := store.GitSyncStatusPendingApproval
	if _, err := env.store.UpdateGitSync(context.Background(), created.ID, store.UpdateGitSyncParams{LastStatus: &pending}); err != nil {
		t.Fatal(err)
	}
	rec = env.request(http.MethodGet, "/api/v1/state", nil)
	decodeBody(t, rec, &state)
	if state.PendingSyncCount != 1 {
		t.Fatalf("pending_sync_count = %d, want 1", state.PendingSyncCount)
	}

	// Engine errors map to clear statuses.
	engine.planFn = func(context.Context, gitopssync.PlanRequest) (*gitopssync.SyncPlan, error) {
		return nil, errors.New("boom")
	}
	if rec = env.request(http.MethodPost, "/api/v1/syncs/"+created.ID+"/plan", nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal plan error status = %d, want 500", rec.Code)
	}
}

func TestEntityDetachAndGitManagedReadOnlyLock(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()

	repo, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "git-repo", Type: store.RepoTypeLocal, Location: "/tmp/git-repo",
		Origin: store.RepoOriginAttach, Password: []byte("pw"), ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "git-source", Paths: []string{"/data"}, ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "git-backup", RepoID: repo.ID, Sources: []string{"/data"}, ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
		Name: "git-hook", Type: store.HookTypeHTTP,
		Config: map[string]any{"url": "https://example.com/hook"}, Enabled: true, ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	job, err := env.store.CreateJob(ctx, store.CreateJobParams{
		Name: "git-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{"id": "plan", "action": "plan"},
		}},
		ManagedBy: "git:prod",
	})
	if err != nil {
		t.Fatal(err)
	}

	locked := []struct {
		label  string
		method string
		path   string
		body   any
	}{
		{"repo patch", http.MethodPatch, "/api/v1/repos/" + repo.ID, map[string]any{"location": "/tmp/other"}},
		{"repo delete", http.MethodDelete, "/api/v1/repos/" + repo.ID, nil},
		{"repo yaml", http.MethodPut, "/api/v1/repos/" + repo.ID + "/yaml", map[string]any{"yaml": ""}},
		{"source update", http.MethodPut, "/api/v1/sources/" + source.ID, map[string]any{"paths": []string{"/tmp/other"}}},
		{"source delete", http.MethodDelete, "/api/v1/sources/" + source.ID, nil},
		{"source yaml", http.MethodPut, "/api/v1/sources/" + source.ID + "/yaml", map[string]any{"yaml": ""}},
		{"backup patch", http.MethodPatch, "/api/v1/backups/" + backup.ID, map[string]any{"name": "changed"}},
		{"backup delete", http.MethodDelete, "/api/v1/backups/" + backup.ID, nil},
		{"backup yaml", http.MethodPut, "/api/v1/backups/" + backup.ID + "/yaml", map[string]any{"yaml": ""}},
		{"hook update", http.MethodPut, "/api/v1/hooks/" + hook.ID, map[string]any{"name": "changed"}},
		{"hook delete", http.MethodDelete, "/api/v1/hooks/" + hook.ID, nil},
		{"hook yaml", http.MethodPut, "/api/v1/hooks/" + hook.ID + "/yaml", map[string]any{"yaml": ""}},
	}
	for _, tc := range locked {
		t.Run(tc.label, func(t *testing.T) {
			rec := env.request(tc.method, tc.path, tc.body)
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s status = %d, want 409: %s", tc.label, rec.Code, rec.Body.String())
			}
			body := strings.ToLower(rec.Body.String())
			if !strings.Contains(body, "prod") || !strings.Contains(body, "read-only") || !strings.Contains(body, "git") {
				t.Fatalf("%s conflict message lacks owning sync/read-only guidance: %s", tc.label, rec.Body.String())
			}
		})
	}
	// Job write routes are retired entirely and return 405 Method Not Allowed.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/api/v1/jobs/" + job.ID, map[string]any{"name": "changed"}},
		{http.MethodDelete, "/api/v1/jobs/" + job.ID, nil},
		{http.MethodPut, "/api/v1/jobs/" + job.ID + "/yaml", map[string]any{"yaml": ""}},
	} {
		rec := env.request(tc.method, tc.path, tc.body)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s status = %d, want 405: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	detaches := []struct {
		path string
		kind string
	}{
		{"/api/v1/repos/" + repo.ID + "/detach", "repository"},
		{"/api/v1/sources/" + source.ID + "/detach", "source"},
		{"/api/v1/backups/" + backup.ID + "/detach", "backup"},
		{"/api/v1/hooks/" + hook.ID + "/detach", "hook"},
		{"/api/v1/jobs/" + job.ID + "/detach", "job"},
	}
	for _, tc := range detaches {
		rec := env.request(http.MethodPost, tc.path, nil)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s status = %d, want route removed (404/405): %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	if got, _ := env.store.GetRepository(ctx, repo.ID); got.ManagedBy != "git:prod" {
		t.Fatalf("repo managed_by = %q, want git:prod", got.ManagedBy)
	}
	if got, _ := env.store.GetSource(ctx, source.ID); got.ManagedBy != "git:prod" {
		t.Fatalf("source managed_by = %q, want git:prod", got.ManagedBy)
	}
	if got, _ := env.store.GetBackup(ctx, backup.ID); got.ManagedBy != "git:prod" {
		t.Fatalf("backup managed_by = %q, want git:prod", got.ManagedBy)
	}
	if got, _ := env.store.GetHook(ctx, hook.ID); got.ManagedBy != "git:prod" {
		t.Fatalf("hook managed_by = %q, want git:prod", got.ManagedBy)
	}
	if got, _ := env.store.GetJob(ctx, job.ID); got.ManagedBy != "git:prod" {
		t.Fatalf("job managed_by = %q, want git:prod", got.ManagedBy)
	}
	// Git-managed entities remain read-only for UI writes after detach removal.
	if rec := env.request(http.MethodPatch, "/api/v1/repos/"+repo.ID, map[string]any{"name": repo.Name + "-renamed"}); rec.Code != http.StatusConflict {
		t.Fatalf("update after removed detach status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	audits, err := env.store.ListAudits(ctx, store.AuditFilter{Action: "entity.detach", Limit: 20})
	if err != nil || len(audits) != 0 {
		t.Fatalf("entity.detach audits = %+v, %v, want none", audits, err)
	}
}

func TestUnifiedAuditInstrumentationIsSecretFree(t *testing.T) {
	t.Parallel()
	runtime := &fakeJobRuntime{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Jobs = runtime })
	ctx := context.Background()

	const repoPassword = "repo-audit-pw-secret-xyz"
	rec := env.request(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "audit-repo", "type": "local", "location": "/srv/restic/audit-repo",
		"origin": "init", "password": repoPassword,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create repo status = %d: %s", rec.Code, rec.Body.String())
	}
	var repo repositoryResponse
	decodeBody(t, rec, &repo)

	rec = env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/tokens", map[string]any{"name": "ci-token"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token status = %d: %s", rec.Code, rec.Body.String())
	}
	var token tokenResponse
	decodeBody(t, rec, &token)
	if token.Token == "" {
		t.Fatal("token plaintext not returned once")
	}
	if rec = env.request(http.MethodDelete, "/api/v1/repos/"+repo.ID+"/tokens/"+token.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke token status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "audit-agent"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d: %s", rec.Code, rec.Body.String())
	}
	var agent agentResponse
	decodeBody(t, rec, &agent)
	if agent.Token == "" {
		t.Fatal("agent plaintext not returned once")
	}
	rec = env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{"permission": "append_only"})
	if rec.Code != http.StatusOK {
		t.Fatalf("upsert grant status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete grant status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/agents/"+agent.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke agent status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete agent status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodDelete, "/api/v1/repos/"+repo.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete repo status = %d: %s", rec.Code, rec.Body.String())
	}

	// Job approval/rejection audit entries.
	proc := createM3Job(t, env.store, "audit-job")
	run, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &proc.ID, Trigger: store.JobTriggerManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: run.ID, StepID: "approve", Action: store.JobStepApproval,
		Status: store.JobStepWaitingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	if rec = env.request(http.MethodPost, "/api/v1/job-runs/"+run.ID+"/steps/approve/approve", map[string]any{"approved_by": "alice"}); rec.Code != http.StatusAccepted {
		t.Fatalf("approve status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = env.request(http.MethodPost, "/api/v1/job-runs/"+run.ID+"/steps/approve/reject", map[string]any{"rejected_by": "bob", "reason": "change freeze"}); rec.Code != http.StatusAccepted {
		t.Fatalf("reject status = %d: %s", rec.Code, rec.Body.String())
	}

	audits, err := env.store.ListAudits(ctx, store.AuditFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	approvalAudits := map[string]store.AuditLog{}
	for _, audit := range audits {
		actions[audit.Action] = true
		if audit.Action == "job.approve" || audit.Action == "job.reject" {
			approvalAudits[audit.Action] = audit
		}
		raw, _ := json.Marshal(audit.Detail)
		rendered := string(raw) + " " + audit.ErrorMsg
		for _, secret := range []string{repoPassword, token.Token, agent.Token} {
			if strings.Contains(rendered, secret) {
				t.Fatalf("audit %s leaked secret %q: %s", audit.Action, secret, rendered)
			}
		}
	}
	for _, want := range []string{
		"repo.create", "repo.delete", "token.create", "token.revoke",
		"agent.create", "agent.revoke", "agent.delete",
		"grant.upsert", "grant.delete", "job.approve", "job.reject",
	} {
		if !actions[want] {
			t.Fatalf("missing audit action %q; got %v", want, actions)
		}
	}
	wantResourceName := fmt.Sprintf("audit-job #%d", run.RunNumber)
	for action, wantDecision := range map[string]string{
		"job.approve": "approved",
		"job.reject":  "rejected",
	} {
		audit := approvalAudits[action]
		if audit.ResourceID != run.ID {
			t.Fatalf("%s ResourceID = %q, want %q", action, audit.ResourceID, run.ID)
		}
		if audit.ResourceName != wantResourceName {
			t.Fatalf("%s ResourceName = %q, want %q", action, audit.ResourceName, wantResourceName)
		}
		if got, _ := audit.Detail["decision"].(string); got != wantDecision {
			t.Fatalf("%s detail.decision = %q, want %q", action, got, wantDecision)
		}
	}

	// Unified API query works and returns secret-free details.
	rec = env.request(http.MethodGet, "/api/v1/audits?limit=500", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audits status = %d: %s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	for _, secret := range []string{repoPassword, token.Token, agent.Token} {
		if strings.Contains(raw, secret) {
			t.Fatalf("GET /api/v1/audits leaked secret %q", secret)
		}
	}
	var list auditListResponse
	decodeBody(t, rec, &list)
	if len(list.Audits) == 0 {
		t.Fatal("audit list is empty")
	}
}

func TestGitSyncValidationRejectsUnsafeURLAndBranch(t *testing.T) {
	t.Parallel()
	env, _, _, _ := newSyncAPIEnv(t)

	invalidCreates := map[string]map[string]any{
		"userinfo url": {
			"name": "userinfo", "repo_url": "https://user:pass@example.com/infra.git",
		},
		"flag url": {
			"name": "flag-url", "repo_url": "--upload-pack=evil",
		},
		"remote helper url": {
			"name": "remote-helper", "repo_url": "ext::sh -c id",
		},
		"unsupported scheme": {
			"name": "bad-scheme", "repo_url": "ftp://example.com/infra.git",
		},
		"flag branch": {
			"name": "flag-branch", "repo_url": "https://example.com/infra.git", "branch": "-main",
		},
		"http with token": {
			"name": "http-token", "repo_url": "http://example.com/infra.git",
			"auth_type": "token", "auth_secret": "pat-secret",
		},
	}
	for name, payload := range invalidCreates {
		t.Run("create "+name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/syncs", payload)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
	if syncs, err := env.store.ListGitSyncs(context.Background()); err != nil || len(syncs) != 0 {
		t.Fatalf("invalid creates persisted syncs = %+v, %v", syncs, err)
	}

	rec := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "prod", "repo_url": "https://example.com/infra.git", "branch": "main",
		"auth_type": "token", "auth_secret": "pat-secret",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created gitSyncResponse
	decodeBody(t, rec, &created)

	invalidUpdates := map[string]map[string]any{
		"userinfo url": {"repo_url": "https://user:pass@example.com/infra.git"},
		"flag url":     {"repo_url": "-oProxyCommand=evil"},
		"helper url":   {"repo_url": "ext::sh -c id"},
		"flag branch":  {"branch": "-release"},
		"http url":     {"repo_url": "http://example.com/infra.git"},
	}
	for name, payload := range invalidUpdates {
		t.Run("update "+name, func(t *testing.T) {
			rec := env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, payload)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
	stored, err := env.store.GetGitSyncByID(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RepoURL != "https://example.com/infra.git" || stored.Branch != "main" {
		t.Fatalf("invalid updates mutated sync = %+v", stored)
	}
}

func TestGitSyncUpdateAuthSecretRules(t *testing.T) {
	t.Parallel()
	env, _, _, _ := newSyncAPIEnv(t)
	rec := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "auth-rules", "repo_url": "https://example.com/infra.git",
		"auth_type": "none",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created gitSyncResponse
	decodeBody(t, rec, &created)
	if created.HasAuthSecret {
		t.Fatalf("created sync unexpectedly has auth secret: %+v", created)
	}

	// Switching to token without any existing or newly supplied secret is rejected.
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
		"auth_type": "token",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("token without secret status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	stored, err := env.store.GetGitSyncByID(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AuthType != store.GitSyncAuthNone || stored.HasAuthSecret {
		t.Fatalf("rejected update mutated auth config: %+v", stored)
	}

	// Providing a secret alongside token succeeds.
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
		"auth_type":   "token",
		"auth_secret": "pat-secret-value",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("token with secret status = %d: %s", rec.Code, rec.Body.String())
	}
	var withToken gitSyncResponse
	decodeBody(t, rec, &withToken)
	if withToken.AuthType != "token" || !withToken.HasAuthSecret {
		t.Fatalf("token update response = %+v", withToken)
	}
	if got, err := env.store.DecryptGitSyncAuthSecret(context.Background(), created.ID); err != nil || string(got) != "pat-secret-value" {
		t.Fatalf("stored auth secret = %q, %v", got, err)
	}

	// Keeping token while patching unrelated fields reuses the existing secret.
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
		"auth_type":  "token",
		"auto_apply": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("keep token status = %d: %s", rec.Code, rec.Body.String())
	}
	var kept gitSyncResponse
	decodeBody(t, rec, &kept)
	if !kept.HasAuthSecret || !kept.AutoApply {
		t.Fatalf("kept token response = %+v", kept)
	}

	// Switching to none clears the sealed auth secret.
	rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
		"auth_type": "none",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("switch to none status = %d: %s", rec.Code, rec.Body.String())
	}
	var cleared gitSyncResponse
	decodeBody(t, rec, &cleared)
	if cleared.AuthType != "none" || cleared.HasAuthSecret {
		t.Fatalf("cleared auth response = %+v", cleared)
	}
	if _, err := env.store.DecryptGitSyncAuthSecret(context.Background(), created.ID); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("DecryptGitSyncAuthSecret after clear error = %v, want ErrInvalid", err)
	}
}

func TestGitSyncConfigChangeClearsStalePlanState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{"branch", map[string]any{"branch": "release"}},
		{"repo_url", map[string]any{"repo_url": "https://example.com/other.git"}},
		{"scan_paths", map[string]any{"scan_paths": []string{"infra"}}},
		{"auth config", map[string]any{"auth_type": "token", "auth_secret": "rotated-pat"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, _, _, _ := newSyncAPIEnv(t)
			rec := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
				"name": "stale-plan", "repo_url": "https://example.com/infra.git",
				"branch": "main", "scan_paths": []string{"."},
			})
			if rec.Code != http.StatusCreated {
				t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
			}
			var created gitSyncResponse
			decodeBody(t, rec, &created)

			stalePlan := json.RawMessage(`{"sync_id":"stale","items":[{"name":"old"}]}`)
			staleSHA := "deadbeefdeadbeef"
			staleStatus := store.GitSyncStatusPendingApproval
			staleError := "stale plan error"
			if _, err := env.store.UpdateGitSync(ctx, created.ID, store.UpdateGitSyncParams{
				LastPlan:      &stalePlan,
				LastCommitSHA: &staleSHA,
				LastStatus:    &staleStatus,
				LastError:     &staleError,
			}); err != nil {
				t.Fatal(err)
			}

			rec = env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, tc.payload)
			if rec.Code != http.StatusOK {
				t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
			}
			var updated gitSyncResponse
			decodeBody(t, rec, &updated)
			if updated.LastCommitSHA != "" || updated.LastStatus != store.GitSyncStatusIdle ||
				updated.LastError != "" || updated.LastPlan != nil {
				t.Fatalf("stale state was not cleared: %+v", updated)
			}
			stored, err := env.store.GetGitSyncByID(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(stored.LastPlan) != 0 || stored.LastCommitSHA != "" ||
				stored.LastStatus != store.GitSyncStatusIdle || stored.LastError != "" {
				t.Fatalf("stored stale state was not cleared: %+v", stored)
			}
		})
	}
}
