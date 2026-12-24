package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	gitopssync "github.com/haiquand/drey/internal/gitops/sync"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

func TestSanitizeSecretLongestFirstHandlesOverlap(t *testing.T) {
	t.Parallel()
	short := "hunter2"
	long := "hunter2-and-more-secret"
	got := sanitizeSecret("password long="+long+" short="+short, []byte(short), []byte(long), []byte(short))
	want := "password long=*** short=***"
	if got != want {
		t.Fatalf("sanitizeSecret() = %q, want %q", got, want)
	}
}

func TestPreferencesSetupGetPutAndValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	setup := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123",
		"preferences": map[string]any{
			"language": "zh", "theme": "dark", "time_display": "absolute",
			"time_format": "12h", "timezone": "Asia/Shanghai",
		},
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d: %s", setup.Code, setup.Body.String())
	}
	cookie := ""
	for _, c := range setup.Result().Cookies() {
		if c.Name == SessionCookieName {
			cookie = c.Value
		}
	}
	if cookie == "" {
		t.Fatal("setup did not issue session cookie")
	}
	get := env.requestWithCookie(http.MethodGet, "/api/v1/auth/preferences", cookie, nil)
	if get.Code != http.StatusOK {
		t.Fatalf("GET preferences status = %d: %s", get.Code, get.Body.String())
	}
	var prefs preferencesDocument
	decodeBody(t, get, &prefs)
	if prefs.Language != "zh" || prefs.Theme != "dark" || prefs.TimeDisplay != "absolute" ||
		prefs.TimeFormat != "12h" || prefs.Timezone != "Asia/Shanghai" {
		t.Fatalf("setup preferences = %+v", prefs)
	}
	put := env.requestWithCookie(http.MethodPut, "/api/v1/auth/preferences", cookie, map[string]any{
		"language": "en", "theme": "system", "time_display": "relative",
		"time_format": "24h", "timezone": "",
	})
	if put.Code != http.StatusOK {
		t.Fatalf("PUT preferences status = %d: %s", put.Code, put.Body.String())
	}
	for _, bad := range []map[string]any{
		{"language": "fr"},
		{"theme": "blue"},
		{"time_display": "sometimes"},
		{"time_format": "13h"},
		{"timezone": "Mars/Base"},
		{"timezone": "   "},
	} {
		rec := env.requestWithCookie(http.MethodPut, "/api/v1/auth/preferences", cookie, bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid preferences %v status = %d, want 400: %s", bad, rec.Code, rec.Body.String())
		}
	}
	// Unauthenticated access stays protected.
	if rec := env.request(http.MethodGet, "/api/v1/auth/preferences", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preferences status = %d, want 401", rec.Code)
	}
	// Setup without preferences persists defaults.
	env2 := newTestEnv(t)
	token := env2.initializeOwner(t)
	got := env2.requestWithCookie(http.MethodGet, "/api/v1/auth/preferences", token, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("default preferences status = %d", got.Code)
	}
	var defaults preferencesDocument
	decodeBody(t, got, &defaults)
	if defaults.Language != "system" || defaults.Theme != "system" || defaults.TimeDisplay != "relative" ||
		defaults.TimeFormat != "24h" || defaults.Timezone != "" {
		t.Fatalf("default preferences = %+v", defaults)
	}
}

func TestSystemSettingsAndEnvLock(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/api/v1/settings/system", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET system settings status = %d: %s", rec.Code, rec.Body.String())
	}
	var body systemSettingsResponse
	decodeBody(t, rec, &body)
	if body.MaxConcurrentBackups != 4 || body.MaxConcurrentBackupsEnvLocked || body.DefaultOverlap != "skip" ||
		body.ResticVersion == "" || body.BuildCommit == "" || body.UptimeSeconds < 0 {
		t.Fatalf("system settings = %+v", body)
	}
	put := env.request(http.MethodPut, "/api/v1/settings/system", map[string]any{
		"max_concurrent_backups": 8, "default_overlap": "queue",
	})
	if put.Code != http.StatusOK {
		t.Fatalf("PUT system settings status = %d: %s", put.Code, put.Body.String())
	}
	decodeBody(t, put, &body)
	if body.MaxConcurrentBackups != 8 || body.DefaultOverlap != "queue" {
		t.Fatalf("updated system settings = %+v", body)
	}
	for _, bad := range []map[string]any{
		{"max_concurrent_backups": 0},
		{"max_concurrent_backups": 17},
		{"default_overlap": "overlap"},
	} {
		badRec := env.request(http.MethodPut, "/api/v1/settings/system", bad)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("invalid system settings %v status = %d, want 400", bad, badRec.Code)
		}
	}
	// Default overlap policy applies when a new scheduled backup omits it.
	repo := env.createRepositoryViaStore("overlap-repo", "/srv/restic/overlap", "pw")
	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "overlap-backup", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{"enabled": true, "cron_expr": "0 2 * * *", "timezone": "UTC"},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)
	if backup.Schedule == nil || backup.Schedule.OverlapPolicy != "queue" {
		t.Fatalf("backup schedule overlap = %+v, want queue default", backup.Schedule)
	}

	locked := newTestEnv(t, func(cfg *Config) {
		value := 2
		cfg.MaxConcurrentBackupsEnv = &value
		cfg.ResticVersion = "restic 0.18.1 (compiled manually)"
	})
	getLocked := locked.request(http.MethodGet, "/api/v1/settings/system", nil)
	decodeBody(t, getLocked, &body)
	if body.MaxConcurrentBackups != 2 || !body.MaxConcurrentBackupsEnvLocked ||
		body.ResticVersion != "restic 0.18.1 (compiled manually)" {
		t.Fatalf("env-locked system settings = %+v", body)
	}
	conflict := locked.request(http.MethodPut, "/api/v1/settings/system", map[string]any{"max_concurrent_backups": 3})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("env-locked update status = %d, want 409: %s", conflict.Code, conflict.Body.String())
	}
	same := locked.request(http.MethodPut, "/api/v1/settings/system", map[string]any{"max_concurrent_backups": 2})
	if same.Code != http.StatusOK {
		t.Fatalf("env-locked same value status = %d: %s", same.Code, same.Body.String())
	}
}

func TestGlobalBackupConcurrencyLimiterAcrossAPIRuns(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("concurrency-repo", "/srv/restic/concurrency", "pw")
	backups := make([]*store.Backup, 0, 3)
	for i := 0; i < 3; i++ {
		backups = append(backups, env.createBackupViaStore(fmt.Sprintf("concurrency-backup-%d", i), repo, "/data"))
	}
	sourceDir := t.TempDir()
	if err := os.WriteFile(sourceDir+"/data.txt", []byte("payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, backup := range backups {
		if _, err := env.store.UpdateBackup(context.Background(), backup.ID, store.UpdateBackupParams{Sources: &[]string{sourceDir}}); err != nil {
			t.Fatal(err)
		}
		backups[i], _ = env.store.GetBackup(context.Background(), backup.ID)
	}
	var active, maxActive int32
	releaseAll := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseAll) }) }
	t.Cleanup(release)
	started := make(chan struct{}, 3)
	env.restic.mu.Lock()
	env.restic.backupFn = func(ctx context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		now := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&maxActive)
			if now <= old || atomic.CompareAndSwapInt32(&maxActive, old, now) {
				break
			}
		}
		started <- struct{}{}
		select {
		case <-releaseAll:
		case <-ctx.Done():
		}
		atomic.AddInt32(&active, -1)
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationBackup, Status: core.StatusCompleted,
		}}, nil
	}
	env.restic.mu.Unlock()
	limits := env.request(http.MethodPut, "/api/v1/settings/system", map[string]any{"max_concurrent_backups": 2})
	if limits.Code != http.StatusOK {
		t.Fatalf("set concurrency limit status = %d: %s", limits.Code, limits.Body.String())
	}
	runIDs := make([]string, 0, 3)
	for _, backup := range backups {
		res := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
		if res.Code != http.StatusAccepted {
			t.Fatalf("start backup status = %d: %s", res.Code, res.Body.String())
		}
		var accepted runResponse
		decodeBody(t, res, &accepted)
		runIDs = append(runIDs, accepted.ID)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("two backups did not acquire slots")
		}
	}
	select {
	case <-started:
		t.Fatal("third backup started while cap of 2 was saturated")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("queued third backup did not start after release")
	}
	for _, id := range runIDs {
		env.waitForRunStatus(id, store.RunStatusCompleted, 5*time.Second)
	}
	if got := atomic.LoadInt32(&maxActive); got > 2 {
		t.Fatalf("max concurrent backups = %d, want <= 2", got)
	}
}

func TestOwnerPATExpiryMaskingAndRejection(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := env.initializeOwner(t)
	created := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", session, map[string]any{
		"name": "with-expiry", "expires_in_days": 90,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create PAT status = %d: %s", created.Code, created.Body.String())
	}
	var token ownerAPITokenResponse
	decodeBody(t, created, &token)
	if token.ExpiresAt == nil || token.Token == "" {
		t.Fatalf("created PAT = %+v", token)
	}
	if len(token.Prefix) != 13 || !strings.HasPrefix(token.Masked, "drey_pat_••••") ||
		len(token.Masked) != len("drey_pat_••••")+4 {
		t.Fatalf("PAT mask format = prefix_len=%d masked_prefix_ok=%v masked_suffix_len=%d", len(token.Prefix), strings.HasPrefix(token.Masked, "drey_pat_••••"), len(token.Masked))
	}
	if token.Masked[len(token.Masked)-4:] != token.Token[len("drey_pat_"):len("drey_pat_")+4] {
		t.Fatalf("PAT masked suffix does not match stored prefix random part")
	}
	list := env.requestWithCookie(http.MethodGet, "/api/v1/auth/tokens", session, nil)
	var listBody ownerAPITokenListResponse
	decodeBody(t, list, &listBody)
	if len(listBody.Tokens) != 1 || listBody.Tokens[0].ExpiresAt == nil ||
		listBody.Tokens[0].Token != "" {
		t.Fatalf("PAT list = %+v", listBody)
	}
	// 0 means never; invalid ranges rejected.
	never := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", session, map[string]any{
		"name": "never", "expires_in_days": 0,
	})
	if never.Code != http.StatusCreated {
		t.Fatalf("never-expiring PAT status = %d: %s", never.Code, never.Body.String())
	}
	var neverToken ownerAPITokenResponse
	decodeBody(t, never, &neverToken)
	if neverToken.ExpiresAt != nil {
		t.Fatalf("never PAT expires_at = %v", neverToken.ExpiresAt)
	}
	for _, days := range []int{-1, 3651} {
		bad := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", session, map[string]any{
			"name": fmt.Sprintf("bad-%d", days), "expires_in_days": days,
		})
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("expires_in_days=%d status = %d, want 400", days, bad.Code)
		}
	}
	// Direct expired token must be rejected with 401 and must not touch last_used_at.
	expiredAt := time.Now().UTC().Add(-time.Hour)
	expiredToken, expiredPlaintext, err := env.store.CreateOwnerAPITokenWithExpiry(context.Background(), "expired", &expiredAt)
	if err != nil {
		t.Fatal(err)
	}
	expiredReq := env.requestWithToken(http.MethodGet, "/api/v1/state", expiredPlaintext)
	if expiredReq.Code != http.StatusUnauthorized {
		t.Fatalf("expired PAT status = %d, want 401", expiredReq.Code)
	}
	stored, err := env.store.GetOwnerAPIToken(context.Background(), expiredToken.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastUsedAt != nil {
		t.Fatalf("expired PAT last_used_at = %v, want nil", stored.LastUsedAt)
	}
}

func TestGitProviderUsedByCountAndTokenOnlyAuth(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	for _, authType := range []string{"basic", "password"} {
		bad := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
			"name": "bad-" + authType, "provider_type": "github", "base_url": "https://github.com",
			"auth_type": authType, "auth_secret": "secret",
		})
		if bad.Code != http.StatusBadRequest || !strings.Contains(strings.ToLower(bad.Body.String()), "token") {
			t.Fatalf("auth_type %q status = %d body = %s", authType, bad.Code, bad.Body.String())
		}
	}
	providerRes := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "github-main", "provider_type": "github", "base_url": "https://github.com",
		"auth_type": "token", "auth_secret": "pat-secret",
	})
	if providerRes.Code != http.StatusCreated {
		t.Fatalf("create provider status = %d: %s", providerRes.Code, providerRes.Body.String())
	}
	var provider gitProviderResponse
	decodeBody(t, providerRes, &provider)
	if provider.UsedByCount != 0 {
		t.Fatalf("used_by_count = %d, want 0", provider.UsedByCount)
	}
	syncRes := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "bound-sync", "repo_url": "https://github.com/org/repo.git", "provider_id": provider.ID,
	})
	if syncRes.Code != http.StatusCreated {
		t.Fatalf("create bound sync status = %d: %s", syncRes.Code, syncRes.Body.String())
	}
	var syncBody gitSyncResponse
	decodeBody(t, syncRes, &syncBody)
	if !strings.Contains(syncBody.WebhookURL, "/hooks/github/sync/bound-sync") {
		t.Fatalf("webhook_url = %q, want provider-based /hooks/github/sync/bound-sync", syncBody.WebhookURL)
	}
	if !syncBody.WebhookEnabled || syncBody.SopsEnabled || syncBody.RemoteHeadSHA != "" {
		t.Fatalf("sync defaults = %+v", syncBody)
	}
	got := env.request(http.MethodGet, "/api/v1/git-providers/"+provider.ID, nil)
	var gotProvider gitProviderResponse
	decodeBody(t, got, &gotProvider)
	if gotProvider.UsedByCount != 1 {
		t.Fatalf("used_by_count = %d, want 1", gotProvider.UsedByCount)
	}
	list := env.request(http.MethodGet, "/api/v1/git-providers", nil)
	var listBody gitProviderListResponse
	decodeBody(t, list, &listBody)
	if len(listBody.Providers) != 1 || listBody.Providers[0].UsedByCount != 1 {
		t.Fatalf("provider list = %+v", listBody.Providers)
	}
	del := env.request(http.MethodDelete, "/api/v1/git-providers/"+provider.ID, nil)
	if del.Code != http.StatusConflict {
		t.Fatalf("delete referenced provider status = %d, want 409", del.Code)
	}
	// webhook_enabled=false disables the webhook endpoint (404).
	disabled := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "disabled-webhook-sync", "repo_url": "https://github.com/org/repo2.git", "webhook_enabled": false,
	})
	if disabled.Code != http.StatusCreated {
		t.Fatalf("create disabled webhook sync status = %d: %s", disabled.Code, disabled.Body.String())
	}
	var disabledSync gitSyncResponse
	decodeBody(t, disabled, &disabledSync)
	if disabledSync.WebhookEnabled {
		t.Fatal("webhook_enabled=false was not persisted")
	}
	hookReq := httptest.NewRequest(http.MethodPost, "/hooks/generic/sync/"+disabledSync.Name, strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, hookReq)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled webhook status = %d, want 404", rec.Code)
	}
}

func TestSopsKeySettingsAPIAndEnvPrecedence(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	initial := env.request(http.MethodGet, "/api/v1/settings/sops-key", nil)
	var body sopsKeyResponse
	decodeBody(t, initial, &body)
	if body.Configured || body.Source != "none" {
		t.Fatalf("initial sops key = %+v", body)
	}
	const keyValue = "AGE-SECRET-KEY-1-SMOKEKEYVALUE"
	put := env.request(http.MethodPut, "/api/v1/settings/sops-key", map[string]any{"private_key": keyValue})
	if put.Code != http.StatusOK {
		t.Fatalf("PUT sops key status = %d: %s", put.Code, put.Body.String())
	}
	if strings.Contains(put.Body.String(), keyValue) {
		t.Fatal("PUT sops key response leaked private key")
	}
	decodeBody(t, put, &body)
	if !body.Configured || body.Source != "stored" || body.UpdatedAt == nil {
		t.Fatalf("stored sops key = %+v", body)
	}
	audits, err := env.store.ListAudits(ctx, store.AuditFilter{Action: "settings.sops_key.update", Limit: 10})
	if err != nil || len(audits) != 1 {
		t.Fatalf("sops key audits = %+v, %v", audits, err)
	}
	rawAudit, _ := json.Marshal(audits[0])
	if strings.Contains(string(rawAudit), keyValue) {
		t.Fatal("sops key audit leaked private key")
	}
	for _, bad := range []string{"", "AGE-SECRET-KEY-2-WRONG", "AGE-SECRET-KEY-1-TWO KEYS", "AGE-SECRET-KEY-1-A\nAGE-SECRET-KEY-1-B"} {
		rec := env.request(http.MethodPut, "/api/v1/settings/sops-key", map[string]any{"private_key": bad})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid sops key %q status = %d, want 400", bad, rec.Code)
		}
	}
	del := env.request(http.MethodDelete, "/api/v1/settings/sops-key", nil)
	if del.Code != http.StatusNoContent {
		t.Fatalf("DELETE sops key status = %d: %s", del.Code, del.Body.String())
	}
	after := env.request(http.MethodGet, "/api/v1/settings/sops-key", nil)
	decodeBody(t, after, &body)
	if body.Configured || body.Source != "none" {
		t.Fatalf("sops key after delete = %+v", body)
	}
	// Env takes precedence and locks UI writes/deletes.
	t.Setenv("SOPS_AGE_KEY", "AGE-SECRET-KEY-1-ENVKEY")
	envResp := env.request(http.MethodGet, "/api/v1/settings/sops-key", nil)
	decodeBody(t, envResp, &body)
	if !body.Configured || body.Source != "env" || body.EnvVar != "SOPS_AGE_KEY" {
		t.Fatalf("env sops key = %+v", body)
	}
	if rec := env.request(http.MethodPut, "/api/v1/settings/sops-key", map[string]any{"private_key": "AGE-SECRET-KEY-1-OTHER"}); rec.Code != http.StatusConflict {
		t.Fatalf("PUT with env sops key status = %d, want 409", rec.Code)
	}
	if rec := env.request(http.MethodDelete, "/api/v1/settings/sops-key", nil); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE with env sops key status = %d, want 409", rec.Code)
	}
	_ = os.Unsetenv("SOPS_AGE_KEY")
}

func TestNotificationSettingsSecretClearAndNoLeak(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.HookAllowedHosts = hooks.AllowedHostsLoopback })
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	const secret = "notify-secret-value"
	put := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_error"}, "secret": secret,
	})
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), secret) {
		t.Fatalf("PUT notifications status = %d body = %s", put.Code, put.Body.String())
	}
	var body notificationSettingsResponse
	decodeBody(t, put, &body)
	if !body.HasSecret {
		t.Fatal("HasSecret = false after setting secret")
	}
	// Clear with empty string.
	clear := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_error"}, "secret": "",
	})
	decodeBody(t, clear, &body)
	if body.HasSecret {
		t.Fatal("HasSecret = true after clearing secret with empty string")
	}
	// Disabled/no URL test returns 400.
	disable := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": false, "url": "",
	})
	if disable.Code != http.StatusOK {
		t.Fatalf("disable notifications status = %d: %s", disable.Code, disable.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/settings/notifications/test", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("test while disabled status = %d, want 400", rec.Code)
	}
}

func TestJobRunResponseIncludesRunNumber(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	job, err := env.store.CreateJob(ctx, store.CreateJobParams{
		Name: "runnum-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "p", "action": "plan"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 2; i++ {
		run, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
			JobID: &job.ID, Trigger: store.JobTriggerManual, StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if run.RunNumber != i {
			t.Fatalf("job run %d run_number = %d, want %d", i, run.RunNumber, i)
		}
	}
	rec := env.request(http.MethodGet, "/api/v1/job-runs?job_id="+job.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("job runs status = %d: %s", rec.Code, rec.Body.String())
	}
	var list jobRunListResponse
	decodeBody(t, rec, &list)
	if len(list.Runs) != 2 || list.Runs[0].RunNumber != 2 || list.Runs[1].RunNumber != 1 {
		t.Fatalf("job runs = %+v", list.Runs)
	}
}

type fakeApplyAwareEngine struct {
	mu             sync.Mutex
	applying       bool
	commit         string
	queued         int
	queueCalls     int
	planCalls      int
	applyErr       error
	lastPlanCommit string
}

func (f *fakeApplyAwareEngine) PlanWithRequest(_ context.Context, _ gitopssync.PlanRequest) (*gitopssync.SyncPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planCalls++
	return &gitopssync.SyncPlan{CommitSHA: f.commit}, nil
}

func (f *fakeApplyAwareEngine) Apply(_ context.Context, _ gitopssync.ApplyRequest) (*gitopssync.ApplyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.applyErr != nil {
		return nil, f.applyErr
	}
	return &gitopssync.ApplyResult{Status: store.GitSyncStatusSucceeded, CommitSHA: f.commit}, nil
}

func (f *fakeApplyAwareEngine) Applying(string) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.applying, f.commit
}

func (f *fakeApplyAwareEngine) TryQueueWebhook(string) (bool, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.applying {
		return false, f.queued
	}
	f.queued++
	return true, f.queued
}

func (f *fakeApplyAwareEngine) QueueWebhook(string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued++
	f.queueCalls++
	return f.queued
}

func (f *fakeApplyAwareEngine) QueuedWebhookCount(string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queued
}

func TestSyncApplyLockWebhookQueueAndDeleteProtectionAPI(t *testing.T) {
	t.Parallel()
	engine := &fakeApplyAwareEngine{commit: "abcdef1234567890"}
	env := newTestEnv(t, func(cfg *Config) { cfg.GitSyncs = engine })
	create := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "locked-sync", "repo_url": "https://example.com/repo.git",
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create sync status = %d: %s", create.Code, create.Body.String())
	}
	var created gitSyncResponse
	decodeBody(t, create, &created)
	secret := created.WebhookSecret
	engine.mu.Lock()
	engine.applying = true
	engine.mu.Unlock()
	get := env.request(http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
	var syncBody gitSyncResponse
	decodeBody(t, get, &syncBody)
	if !syncBody.Applying || syncBody.ApplyingCommitSHA != "abcdef1234567890" {
		t.Fatalf("applying state response = %+v", syncBody)
	}
	// Queued webhook returns 202 and increments the in-memory count without planning.
	req := httptest.NewRequest(http.MethodPost, "/hooks/generic/sync/"+created.Name, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queued webhook status = %d: %s", rec.Code, rec.Body.String())
	}
	var queued webhookResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	if queued.Status != "queued" || !queued.Queued || queued.SyncID != created.ID || queued.SyncName != created.Name {
		t.Fatalf("queued webhook response = %+v", queued)
	}
	if engine.planCalls != 0 {
		t.Fatalf("queued webhook called Plan %d times, want 0", engine.planCalls)
	}
	get = env.request(http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
	decodeBody(t, get, &syncBody)
	if syncBody.QueuedWebhooks != 1 {
		t.Fatalf("queued_webhooks = %d, want 1", syncBody.QueuedWebhooks)
	}
	// Concurrent apply / PATCH / DELETE during apply return 409.
	engine.mu.Lock()
	engine.applyErr = gitopssync.ErrApplyInProgress
	engine.mu.Unlock()
	apply := env.request(http.MethodPost, "/api/v1/syncs/"+created.ID+"/apply", map[string]any{})
	if apply.Code != http.StatusConflict {
		t.Fatalf("concurrent apply status = %d, want 409: %s", apply.Code, apply.Body.String())
	}
	patch := env.request(http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{"auto_apply": true})
	if patch.Code != http.StatusConflict {
		t.Fatalf("PATCH during apply status = %d, want 409: %s", patch.Code, patch.Body.String())
	}
	del := env.request(http.MethodDelete, "/api/v1/syncs/"+created.ID, nil)
	if del.Code != http.StatusConflict {
		t.Fatalf("DELETE during apply status = %d, want 409: %s", del.Code, del.Body.String())
	}
	// Finish apply and verify cascade delete protection against an external UI backup.
	engine.mu.Lock()
	engine.applying = false
	engine.applyErr = nil
	engine.mu.Unlock()
	ctx := context.Background()
	ownedRepo, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "api-owned-repo", Type: store.RepoTypeLocal, Location: "/srv/api-owned", Origin: store.RepoOriginInit,
		Password: []byte("pw"), ManagedBy: "git:" + created.Name,
	})
	if err != nil {
		t.Fatal(err)
	}
	extBackup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "api-external-backup", RepoID: ownedRepo.ID, Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := env.request(http.MethodDelete, "/api/v1/syncs/"+created.ID, nil)
	if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), extBackup.Name) {
		t.Fatalf("protected delete status = %d body = %s", blocked.Code, blocked.Body.String())
	}
	if _, err := env.store.GetGitSyncByID(ctx, created.ID); err != nil {
		t.Fatalf("sync deleted despite external reference: %v", err)
	}
	if err := env.store.DeleteBackup(ctx, extBackup.ID); err != nil {
		t.Fatal(err)
	}
	deleted := env.request(http.MethodDelete, "/api/v1/syncs/"+created.ID, nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("cascade delete status = %d: %s", deleted.Code, deleted.Body.String())
	}
	if _, err := env.store.GetRepository(ctx, ownedRepo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("owned repository after cascade = %v, want ErrNotFound", err)
	}
}

func TestJobFailureNotificationPayloadAndNotificationTestFailure(t *testing.T) {
	t.Parallel()
	capture := &notificationCapture{}
	var status atomic.Int32
	status.Store(http.StatusOK)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.add(r)
		w.WriteHeader(int(status.Load()))
	}))
	// Register target cleanup before newTestEnv so LIFO cleanup runs server.Close()
	// (draining async notification goroutines) before closing target.
	t.Cleanup(target.Close)
	env := newTestEnv(t, func(cfg *Config) { cfg.HookAllowedHosts = hooks.AllowedHostsLoopback })
	put := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_error"},
	})
	if put.Code != http.StatusOK {
		t.Fatalf("put notifications status = %d: %s", put.Code, put.Body.String())
	}
	ctx := context.Background()
	repo := env.createRepositoryViaStore("job-notify-repo", "/srv/restic/job-notify", "pw")
	backup := env.createBackupViaStore("job-notify-backup", repo, "/data")
	job, err := env.store.CreateJob(ctx, store.CreateJobParams{
		Name: "job-notify", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{
			"id": "b", "action": "backup", "params": map[string]any{"backup_id": backup.ID},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{JobID: &job.ID, Trigger: store.JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishJobRun(ctx, run.ID, store.FinishJobRunParams{
		Status: store.JobRunFailed, ErrorMsg: "job failed deliberately",
	}); err != nil {
		t.Fatal(err)
	}
	storedRun, err := env.store.GetJobRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	env.server.NotifyJobRunOutcome(ctx, storedRun)
	req := capture.waitMatch(t, "job.failed", matchNotificationEvent("job.failed"))
	if req.Method != http.MethodPost {
		t.Fatalf("job failure notification method = %q, want POST", req.Method)
	}
	if ct := req.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("job failure notification Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(req.Body, `"event":"job.failed"`) ||
		!strings.Contains(req.Body, `"job":"job-notify"`) ||
		!strings.Contains(req.Body, `"repository":"job-notify-repo"`) ||
		!strings.Contains(req.Body, `"status":"failed"`) {
		t.Fatalf("job failure notification body = %q", req.Body)
	}
	// Failing test delivery still records last_test_at/last_test_ok=false.
	status.Store(http.StatusInternalServerError)
	failResp := env.request(http.MethodPost, "/api/v1/settings/notifications/test", nil)
	if failResp.Code != http.StatusOK {
		t.Fatalf("failed notification test HTTP status = %d: %s", failResp.Code, failResp.Body.String())
	}
	var testResult notificationTestResultResponse
	decodeBody(t, failResp, &testResult)
	if testResult.OK || testResult.StatusCode != http.StatusInternalServerError || testResult.Error == "" {
		t.Fatalf("failed notification test result = %+v", testResult)
	}
	get := env.request(http.MethodGet, "/api/v1/settings/notifications", nil)
	var settings notificationSettingsResponse
	decodeBody(t, get, &settings)
	if settings.LastTestAt == nil || settings.LastTestOK == nil || *settings.LastTestOK {
		t.Fatalf("last_test state after failure = %+v", settings)
	}
}

func TestDeleteGitSyncCascadeReloadsScheduleAndSyncNotifiers(t *testing.T) {
	t.Parallel()
	schedules := &fakeScheduleNotifier{}
	syncs := &fakeSyncNotifier{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Schedules = schedules
		cfg.Syncs = syncs
	})
	ctx := context.Background()
	create := func(name string) gitSyncResponse {
		t.Helper()
		rec := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
			"name": name, "repo_url": "https://example.com/" + name + ".git",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create sync %s status = %d: %s", name, rec.Code, rec.Body.String())
		}
		var body gitSyncResponse
		decodeBody(t, rec, &body)
		return body
	}

	// Successful cascade delete reloads both scheduler and sync poller.
	okSync := create("reload-ok")
	ownedRepo, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "reload-owned-repo", Type: store.RepoTypeLocal, Location: "/srv/reload-owned",
		Origin: store.RepoOriginInit, Password: []byte("pw"), ManagedBy: "git:" + okSync.Name,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "reload-owned-backup", RepoID: ownedRepo.ID, Sources: []string{"/data"},
		ManagedBy: "git:" + okSync.Name,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJob(ctx, store.CreateJobParams{
		Name: "reload-owned-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "p", "action": "plan"}}},
		ManagedBy:  "git:" + okSync.Name,
	}); err != nil {
		t.Fatal(err)
	}
	syncBefore, scheduleBefore := syncs.count(), schedules.count()
	del := env.request(http.MethodDelete, "/api/v1/syncs/"+okSync.ID, nil)
	if del.Code != http.StatusNoContent {
		t.Fatalf("cascade delete status = %d: %s", del.Code, del.Body.String())
	}
	if syncs.count() != syncBefore+1 {
		t.Fatalf("sync reload count = %d, want %d", syncs.count(), syncBefore+1)
	}
	if schedules.count() != scheduleBefore+1 {
		t.Fatalf("schedule reload count = %d, want %d", schedules.count(), scheduleBefore+1)
	}

	// Blocked delete (external reference) must not reload either notifier.
	blockedSync := create("reload-blocked")
	blockedRepo, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "reload-blocked-repo", Type: store.RepoTypeLocal, Location: "/srv/reload-blocked",
		Origin: store.RepoOriginInit, Password: []byte("pw"), ManagedBy: "git:" + blockedSync.Name,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "reload-external-backup", RepoID: blockedRepo.ID, Sources: []string{"/data"},
	}); err != nil {
		t.Fatal(err)
	}
	syncBefore, scheduleBefore = syncs.count(), schedules.count()
	blocked := env.request(http.MethodDelete, "/api/v1/syncs/"+blockedSync.ID, nil)
	if blocked.Code != http.StatusConflict {
		t.Fatalf("blocked delete status = %d, want 409: %s", blocked.Code, blocked.Body.String())
	}
	if syncs.count() != syncBefore || schedules.count() != scheduleBefore {
		t.Fatalf("blocked delete reloaded notifiers: sync %d->%d schedules %d->%d",
			syncBefore, syncs.count(), scheduleBefore, schedules.count())
	}
}

func TestWebhookApplyRaceConvertsToQueued202Not409(t *testing.T) {
	t.Parallel()
	engine := &fakeApplyAwareEngine{commit: "abcdef1234567890", applyErr: gitopssync.ErrApplyInProgress}
	env := newTestEnv(t, func(cfg *Config) { cfg.GitSyncs = engine })
	create := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "race-sync", "repo_url": "https://example.com/race.git", "auto_apply": true,
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create sync status = %d: %s", create.Code, create.Body.String())
	}
	var created gitSyncResponse
	decodeBody(t, create, &created)
	req := httptest.NewRequest(http.MethodPost, "/hooks/generic/sync/"+created.Name, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+created.WebhookSecret)
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("webhook apply race status = %d, want 202 queued: %s", rec.Code, rec.Body.String())
	}
	var response webhookResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Status != "queued" || !response.Queued || response.SyncID != created.ID {
		t.Fatalf("webhook apply race response = %+v", response)
	}
	engine.mu.Lock()
	queueCalls := engine.queueCalls
	engine.mu.Unlock()
	if queueCalls != 1 {
		t.Fatalf("QueueWebhook calls = %d, want 1", queueCalls)
	}
}

func TestSystemSettingsInvalidSecondFieldDoesNotPartiallyPersist(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodPut, "/api/v1/settings/system", map[string]any{
		"max_concurrent_backups": 8,
		"default_overlap":        "invalid",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid combined system settings status = %d: %s", rec.Code, rec.Body.String())
	}
	get := env.request(http.MethodGet, "/api/v1/settings/system", nil)
	var body systemSettingsResponse
	decodeBody(t, get, &body)
	if body.MaxConcurrentBackups != 4 || body.DefaultOverlap != "skip" {
		t.Fatalf("settings partially persisted after invalid update: %+v", body)
	}
	if got := env.server.BackupLimiter().Limit(); got != 4 {
		t.Fatalf("backup limiter changed after invalid update: %d, want 4", got)
	}
	storedMax, err := env.store.GetMaxConcurrentBackups(context.Background())
	if err != nil || storedMax != 4 {
		t.Fatalf("stored max_concurrent_backups = %d, %v, want 4", storedMax, err)
	}
}

func TestBackupSchedulePatchPreservesExistingOverlapPolicy(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	put := env.request(http.MethodPut, "/api/v1/settings/system", map[string]any{"default_overlap": "queue"})
	if put.Code != http.StatusOK {
		t.Fatalf("set default overlap status = %d: %s", put.Code, put.Body.String())
	}
	repo := env.createRepositoryViaStore("overlap-patch-repo", "/srv/restic/overlap-patch", "pw")
	create := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "overlap-patch-backup", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{
			"enabled": true, "cron_expr": "0 2 * * *", "timezone": "UTC", "overlap_policy": "skip",
		},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", create.Code, create.Body.String())
	}
	var created backupResponse
	decodeBody(t, create, &created)
	patch := env.request(http.MethodPatch, "/api/v1/backups/"+created.ID, map[string]any{
		"schedule": map[string]any{"cron_expr": "0 3 * * *"},
	})
	if patch.Code != http.StatusOK {
		t.Fatalf("patch backup schedule status = %d: %s", patch.Code, patch.Body.String())
	}
	var patched backupResponse
	decodeBody(t, patch, &patched)
	if patched.Schedule == nil || patched.Schedule.CronExpr != "0 3 * * *" ||
		patched.Schedule.OverlapPolicy != "skip" {
		t.Fatalf("patched schedule = %+v, want cron updated and existing skip preserved", patched.Schedule)
	}
	// A newly created backup with omitted overlap still inherits the global default.
	nextCreate := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "overlap-default-new", "repo_id": repo.ID, "sources": []string{"/data"},
		"schedule": map[string]any{
			"enabled": true, "cron_expr": "0 4 * * *", "timezone": "UTC",
		},
	})
	if nextCreate.Code != http.StatusCreated {
		t.Fatalf("create second backup status = %d: %s", nextCreate.Code, nextCreate.Body.String())
	}
	var next backupResponse
	decodeBody(t, nextCreate, &next)
	if next.Schedule == nil || next.Schedule.OverlapPolicy != "queue" {
		t.Fatalf("new backup schedule = %+v, want default queue", next.Schedule)
	}
}
