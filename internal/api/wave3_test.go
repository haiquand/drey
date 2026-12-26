package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

func TestBackupSummaryColumnsUpdatedAtomicallyAndExposedWithoutRestic(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("summary-repo", "/srv/restic/summary", "pw")
	backup := env.createBackupViaStore("summary-backup", repo, "/data")

	if backup.LastRunStatus != store.BackupLastRunNever || backup.LastRunID != "" ||
		backup.LastSnapshotID != "" || backup.LastSnapshotSize != 0 || backup.LastRunAt != nil {
		t.Fatalf("new backup summary defaults = %+v", backup)
	}
	started := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	run, err := env.store.CreateRun(ctx, store.CreateRunParams{
		BackupID: &backup.ID, RepoID: repo.ID, Operation: "backup", StartedAt: started,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{
		Status: store.RunStatusCompletedWithWarnings, SnapshotID: "snap-latest",
		Summary: json.RawMessage(`{"restic":{"total_bytes_processed":4096,"data_added":512}}`),
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := env.store.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastRunID != run.ID || stored.LastRunStatus != string(store.RunStatusCompletedWithWarnings) ||
		stored.LastSnapshotID != "snap-latest" || stored.LastSnapshotSize != 4096 ||
		stored.LastRunAt == nil || !stored.LastRunAt.Equal(started) {
		t.Fatalf("backup summary after FinishRun = %+v", stored)
	}

	env.restic.mu.Lock()
	beforeSnapshots := len(env.restic.snapshotsCalls)
	beforeBackups := len(env.restic.backupCalls)
	env.restic.mu.Unlock()

	detail := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", detail.Code, detail.Body.String())
	}
	var body backupResponse
	decodeBody(t, detail, &body)
	if body.LastRunID != run.ID || body.LastRunStatus != string(store.RunStatusCompletedWithWarnings) ||
		body.LastSnapshotID != "snap-latest" || body.LastSnapshotSize != 4096 ||
		body.LastRunAt == nil || !body.LastRunAt.Equal(started) {
		t.Fatalf("backup detail summary = %+v", body)
	}
	list := env.request(http.MethodGet, "/api/v1/backups", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", list.Code, list.Body.String())
	}
	var listBody backupListResponse
	decodeBody(t, list, &listBody)
	if len(listBody.Backups) != 1 || listBody.Backups[0].LastSnapshotID != "snap-latest" ||
		listBody.Backups[0].LastSnapshotSize != 4096 {
		t.Fatalf("backup list summary = %+v", listBody.Backups)
	}
	env.restic.mu.Lock()
	afterSnapshots := len(env.restic.snapshotsCalls)
	afterBackups := len(env.restic.backupCalls)
	env.restic.mu.Unlock()
	if afterSnapshots != beforeSnapshots || afterBackups != beforeBackups {
		t.Fatalf("backup list/detail spawned restic: snapshots %d->%d backups %d->%d",
			beforeSnapshots, afterSnapshots, beforeBackups, afterBackups)
	}
}

func TestGlobalPauseCoversUIScheduledBackupsAndJobs(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("pause-jobs-repo", "/srv/restic/pause-jobs", "pw")
	uiSchedule := &store.Schedule{Enabled: true, CronExpr: "0 2 * * *", Timezone: "UTC", OverlapPolicy: store.ScheduleOverlapSkip}
	gitSchedule := &store.Schedule{Enabled: true, CronExpr: "0 3 * * *", Timezone: "UTC", OverlapPolicy: store.ScheduleOverlapSkip}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{Name: "pause-ui-backup", RepoID: repo.ID, Sources: []string{"/data"}, Schedule: uiSchedule}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{Name: "pause-git-backup", RepoID: repo.ID, Sources: []string{"/data"}, ManagedBy: "git:prod", Schedule: gitSchedule}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{Name: "pause-manual-backup", RepoID: repo.ID, Sources: []string{"/data"}}); err != nil {
		t.Fatal(err)
	}
	def := map[string]any{"steps": []any{map[string]any{"id": "plan", "action": "plan"}}}
	if _, err := env.store.CreateJob(ctx, store.CreateJobParams{Name: "pause-ui-job", Mode: store.JobModeGraph, Definition: def, Schedule: uiSchedule}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJob(ctx, store.CreateJobParams{Name: "pause-git-job", Mode: store.JobModeGraph, Definition: def, ManagedBy: "git:prod", Schedule: gitSchedule}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJob(ctx, store.CreateJobParams{Name: "pause-manual-job", Mode: store.JobModeGraph, Definition: def}); err != nil {
		t.Fatal(err)
	}

	pause := env.request(http.MethodPost, "/api/v1/backups/pause-all", nil)
	if pause.Code != http.StatusOK {
		t.Fatalf("pause status = %d: %s", pause.Code, pause.Body.String())
	}
	var paused pauseAllResponse
	decodeBody(t, pause, &paused)
	if !paused.Paused || paused.AffectedCount != 2 || paused.GitopsUnaffectedCount != 2 {
		t.Fatalf("pause response = %+v, want affected=2 gitops=2", paused)
	}
	resume := env.request(http.MethodPost, "/api/v1/backups/resume-all", nil)
	if resume.Code != http.StatusOK {
		t.Fatalf("resume status = %d: %s", resume.Code, resume.Body.String())
	}
	var resumed resumeAllResponse
	decodeBody(t, resume, &resumed)
	if resumed.Paused || resumed.AffectedCount != 2 {
		t.Fatalf("resume response = %+v, want affected=2", resumed)
	}
}

func TestManualOnlyBackupYAMLExportOmitsOn(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("manual-yaml-repo", "/srv/restic/manual-yaml", "pw")
	source, err := env.store.CreateSource(ctx, store.CreateSourceParams{Name: "manual-yaml-source", Paths: []string{"/data"}})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "manual-yaml-backup", RepoID: repo.ID, SourceID: source.ID, Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("backup yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var body yamlDocumentResponse
	decodeBody(t, rec, &body)
	if strings.Contains(body.YAML, "\non:") || strings.HasPrefix(body.YAML, "on:") {
		t.Fatalf("manual-only backup YAML must omit on: %q", body.YAML)
	}
	if !strings.Contains(body.YAML, "name: manual-yaml-backup") {
		t.Fatalf("backup YAML = %q", body.YAML)
	}
}

func TestUpdateRepositoryPasswordRotatesResticKeyAndSyncsDB(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const oldPassword = "old-repository-secret"
	const newPassword = "new-repository-secret"
	repo := env.createRepositoryViaStore("rekey-repo", "/srv/restic/rekey", oldPassword)
	rec := env.request(http.MethodPatch, "/api/v1/repos/"+repo.ID, map[string]any{"password": newPassword})
	if rec.Code != http.StatusOK {
		t.Fatalf("password update status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), oldPassword) || strings.Contains(rec.Body.String(), newPassword) {
		t.Fatalf("response leaked password: %s", rec.Body.String())
	}
	env.restic.mu.Lock()
	keyCalls := append([]core.KeyPasswdOptions(nil), env.restic.keyPasswdCalls...)
	keyRepos := append([]core.Repository(nil), env.restic.keyPasswdRepo...)
	env.restic.mu.Unlock()
	if len(keyCalls) != 1 || keyCalls[0].NewPassword != newPassword || len(keyRepos) != 1 || keyRepos[0].Password != oldPassword {
		t.Fatalf("key passwd calls = %+v repos = %+v", keyCalls, keyRepos)
	}
	stored, err := env.store.GetRepository(context.Background(), repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := env.store.DecryptRepositoryPassword(stored)
	if err != nil {
		t.Fatal(err)
	}
	if string(plaintext) != newPassword {
		t.Fatalf("stored password = %q, want new password", plaintext)
	}
}

func TestUpdateRepositoryPasswordFailureLeavesDatabaseUnchanged(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const oldPassword = "old-repository-secret"
	const newPassword = "new-repository-secret"
	repo := env.createRepositoryViaStore("rekey-fail-repo", "/srv/restic/rekey-fail", oldPassword)
	env.restic.mu.Lock()
	env.restic.keyPasswdErr = fmt.Errorf("restic key passwd failed old=%s new=%s", oldPassword, newPassword)
	env.restic.mu.Unlock()
	rec := env.request(http.MethodPatch, "/api/v1/repos/"+repo.ID, map[string]any{"password": newPassword})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("password update failure status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), oldPassword) || strings.Contains(rec.Body.String(), newPassword) {
		t.Fatalf("error response leaked password: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), maskedPassword) {
		t.Fatalf("error response missing mask: %s", rec.Body.String())
	}
	stored, err := env.store.GetRepository(context.Background(), repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := env.store.DecryptRepositoryPassword(stored)
	if err != nil {
		t.Fatal(err)
	}
	if string(plaintext) != oldPassword {
		t.Fatalf("stored password after failure = %q, want old password", plaintext)
	}
}

func TestGitProviderCRUDAndSyncBinding(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	create := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "github-main", "provider_type": "github", "base_url": "https://github.com/",
		"auth_type": "token", "auth_secret": "provider-pat-secret",
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create provider status = %d: %s", create.Code, create.Body.String())
	}
	if strings.Contains(create.Body.String(), "provider-pat-secret") {
		t.Fatalf("create provider leaked secret: %s", create.Body.String())
	}
	var provider gitProviderResponse
	decodeBody(t, create, &provider)
	if provider.Name != "github-main" || provider.ProviderType != "github" ||
		provider.BaseURL != "https://github.com" || provider.AuthType != "token" || !provider.HasAuthSecret {
		t.Fatalf("provider = %+v", provider)
	}
	if dup := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "github-main", "base_url": "https://github.com",
	}); dup.Code != http.StatusConflict {
		t.Fatalf("duplicate provider status = %d, want 409", dup.Code)
	}
	list := env.request(http.MethodGet, "/api/v1/git-providers", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list providers status = %d", list.Code)
	}
	var listBody gitProviderListResponse
	decodeBody(t, list, &listBody)
	if len(listBody.Providers) != 1 || listBody.Providers[0].ID != provider.ID {
		t.Fatalf("provider list = %+v", listBody.Providers)
	}

	// Binding a provider supplies the token credential, so no sync-level secret is required.
	syncCreate := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "bound-sync", "repo_url": "https://github.com/org/repo.git", "provider_id": provider.ID,
	})
	if syncCreate.Code != http.StatusCreated {
		t.Fatalf("create bound sync status = %d: %s", syncCreate.Code, syncCreate.Body.String())
	}
	var syncBody gitSyncResponse
	decodeBody(t, syncCreate, &syncBody)
	if syncBody.ProviderID != provider.ID || syncBody.AuthType != "token" {
		t.Fatalf("bound sync = %+v", syncBody)
	}
	if del := env.request(http.MethodDelete, "/api/v1/git-providers/"+provider.ID, nil); del.Code != http.StatusConflict {
		t.Fatalf("delete bound provider status = %d, want 409: %s", del.Code, del.Body.String())
	}
	// Unbind sync, update provider (rotate secret + rename), then delete it.
	unbind := env.request(http.MethodPatch, "/api/v1/syncs/"+syncBody.ID, map[string]any{"provider_id": "", "auth_type": "none"})
	if unbind.Code != http.StatusOK {
		t.Fatalf("unbind sync status = %d: %s", unbind.Code, unbind.Body.String())
	}
	updated := env.request(http.MethodPatch, "/api/v1/git-providers/"+provider.ID, map[string]any{
		"name": "github-renamed", "auth_secret": "rotated-pat-secret",
	})
	if updated.Code != http.StatusOK {
		t.Fatalf("update provider status = %d: %s", updated.Code, updated.Body.String())
	}
	if strings.Contains(updated.Body.String(), "rotated-pat-secret") {
		t.Fatalf("update provider leaked secret: %s", updated.Body.String())
	}
	secret, err := env.store.DecryptGitProviderAuthSecret(ctx, provider.ID)
	if err != nil || string(secret) != "rotated-pat-secret" {
		t.Fatalf("decrypted provider secret = %q, %v", secret, err)
	}
	if del := env.request(http.MethodDelete, "/api/v1/git-providers/"+provider.ID, nil); del.Code != http.StatusNoContent {
		t.Fatalf("delete unused provider status = %d: %s", del.Code, del.Body.String())
	}
	if unknown := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "unknown-provider-sync", "repo_url": "https://github.com/org/repo.git", "provider_id": "missing",
	}); unknown.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider binding status = %d, want 400", unknown.Code)
	}
}

type notificationCapture struct {
	mu       sync.Mutex
	requests []capturedNotification
}
type capturedNotification struct {
	Method string
	Header http.Header
	Body   string
	Err    string
}

func (c *notificationCapture) add(r *http.Request) {
	body, err := io.ReadAll(r.Body)
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	c.mu.Lock()
	c.requests = append(c.requests, capturedNotification{
		Method: r.Method,
		Header: r.Header.Clone(),
		Body:   string(body),
		Err:    errText,
	})
	c.mu.Unlock()
}

func (c *notificationCapture) waitMatch(t *testing.T, label string, match func(capturedNotification) bool) capturedNotification {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, req := range c.requests {
			if match(req) {
				c.mu.Unlock()
				return req
			}
		}
		c.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t.Fatalf("timed out waiting for %s notification; captured %d request(s): %+v", label, len(c.requests), c.requests)
	return capturedNotification{}
}

func matchNotificationEvent(wantEvent string) func(capturedNotification) bool {
	return func(req capturedNotification) bool {
		if req.Method != http.MethodPost || req.Err != "" || strings.TrimSpace(req.Body) == "" {
			return false
		}
		var payload struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(req.Body), &payload); err != nil {
			return false
		}
		return payload.Event == wantEvent
	}
}

func TestGlobalNotificationSettingsAPIAndDispatch(t *testing.T) {
	t.Parallel()
	capture := &notificationCapture{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.add(r)
		w.WriteHeader(http.StatusNoContent)
	}))
	// Register target cleanup before newTestEnv so LIFO cleanup runs server.Close()
	// (draining async notification goroutines) before closing target.
	t.Cleanup(target.Close)

	env := newTestEnv(t, func(cfg *Config) {
		cfg.HookAllowedHosts = hooks.AllowedHostsLoopback
	})

	if bad := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": "ftp://example.com/hook",
	}); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid URL notification settings status = %d, want 400", bad.Code)
	}
	if bad := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_success"},
	}); bad.Code != http.StatusBadRequest {
		t.Fatalf("unknown event status = %d, want 400", bad.Code)
	}
	if bad := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{},
	}); bad.Code != http.StatusBadRequest {
		t.Fatalf("empty events enabled status = %d, want 400", bad.Code)
	}
	const webhookSecret = "notification-webhook-secret-2026"
	put := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_error"}, "secret": webhookSecret,
	})
	if put.Code != http.StatusOK {
		t.Fatalf("put notification settings status = %d: %s", put.Code, put.Body.String())
	}
	if strings.Contains(put.Body.String(), webhookSecret) {
		t.Fatalf("put notification settings leaked secret: %s", put.Body.String())
	}
	var settings notificationSettingsResponse
	decodeBody(t, put, &settings)
	if !settings.Enabled || settings.URL != target.URL || !settings.HasSecret ||
		len(settings.Events) != 1 || settings.Events[0] != "on_error" {
		t.Fatalf("put settings = %+v", settings)
	}
	get := env.request(http.MethodGet, "/api/v1/settings/notifications", nil)
	if get.Code != http.StatusOK {
		t.Fatalf("get notification settings status = %d", get.Code)
	}
	var got notificationSettingsResponse
	decodeBody(t, get, &got)
	if !got.Enabled || got.URL != target.URL || !got.HasSecret || len(got.Events) != 1 || got.Events[0] != "on_error" {
		t.Fatalf("get settings = %+v", got)
	}
	if strings.Contains(get.Body.String(), webhookSecret) {
		t.Fatal("get notification settings leaked secret")
	}

	// Omitted secret preserves the stored one.
	preserve := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": target.URL, "events": []string{"on_error"},
	})
	if preserve.Code != http.StatusOK {
		t.Fatalf("preserve secret put status = %d", preserve.Code)
	}
	var preserved notificationSettingsResponse
	decodeBody(t, preserve, &preserved)
	if !preserved.HasSecret {
		t.Fatal("omitted secret cleared stored notification secret")
	}

	// Test endpoint sends a real outbound POST and records last_test state.
	testSend := env.request(http.MethodPost, "/api/v1/settings/notifications/test", nil)
	if testSend.Code != http.StatusOK {
		t.Fatalf("notification test status = %d: %s", testSend.Code, testSend.Body.String())
	}
	var testBody notificationTestResultResponse
	decodeBody(t, testSend, &testBody)
	if !testBody.OK || testBody.StatusCode != http.StatusNoContent {
		t.Fatalf("notification test response = %+v", testBody)
	}
	if strings.Contains(testSend.Body.String(), webhookSecret) {
		t.Fatal("notification test response leaked secret")
	}
	testReq := capture.waitMatch(t, "on_error test", matchNotificationEvent("on_error"))
	if got := testReq.Header.Get("Authorization"); got != "Bearer "+webhookSecret {
		t.Fatalf("notification Authorization = %q", got)
	}
	if !strings.Contains(testReq.Body, `"event":"on_error"`) {
		t.Fatalf("notification test body = %q", testReq.Body)
	}
	afterTest := env.request(http.MethodGet, "/api/v1/settings/notifications", nil)
	decodeBody(t, afterTest, &got)
	if got.LastTestAt == nil || got.LastTestOK == nil || !*got.LastTestOK {
		t.Fatalf("last_test state = %+v", got)
	}

	// Failed run finalization dispatches the built-in on_error webhook with the
	// backup failure payload and updates last_delivery_at.
	repo := env.createRepositoryViaStore("notify-repo", "/srv/restic/notify", "pw")
	backup := env.createBackupViaStore("notify-backup", repo, t.TempDir())
	env.restic.mu.Lock()
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationBackup, Status: core.StatusFailed, ExitCode: 1,
		}}, fmt.Errorf("backup failed deliberately")
	}
	env.restic.mu.Unlock()
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start backup status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	last := capture.waitMatch(t, "backup.failed", matchNotificationEvent("backup.failed"))
	if !strings.Contains(last.Body, `"event":"backup.failed"`) ||
		!strings.Contains(last.Body, `"backup":"notify-backup"`) ||
		!strings.Contains(last.Body, `"repository":"notify-repo"`) {
		t.Fatalf("failure notification body = %q", last.Body)
	}
	if strings.Contains(last.Body, "pw") && strings.Contains(last.Body, "restic") {
		t.Fatalf("notification body unexpectedly exposed config: %q", last.Body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		after := env.request(http.MethodGet, "/api/v1/settings/notifications", nil)
		decodeBody(t, after, &got)
		if got.LastDeliveryAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last_delivery_at not updated for run %s", run.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNotificationDispatchFailureDoesNotAffectRunOutcome(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) {
		cfg.HookAllowedHosts = hooks.AllowedHostsLoopback
	})
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	if put := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": closedURL, "events": []string{"on_error"},
	}); put.Code != http.StatusOK {
		t.Fatalf("put notifications status = %d: %s", put.Code, put.Body.String())
	}
	repo := env.createRepositoryViaStore("notify-fail-repo", "/srv/restic/notify-fail", "pw")
	backup := env.createBackupViaStore("notify-fail-backup", repo, t.TempDir())
	env.restic.mu.Lock()
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationBackup, Status: core.StatusFailed, ExitCode: 1,
		}}, fmt.Errorf("backup failed")
	}
	env.restic.mu.Unlock()
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	var accepted runResponse
	decodeBody(t, start, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if run.ErrorMsg == "" {
		t.Fatal("failed run error message was not persisted")
	}
	// Drain the async global failure notification goroutine before returning.
	env.server.Close()
}

func TestJobInlineHookYAMLImportRenderRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("inline-job-repo", "/srv/restic/inline-job", "pw")
	env.createBackupViaStore("inline-job-backup", repo, t.TempDir())
	bundleDoc := "version: 1\njobs:\n  - name: inline-job\n    hooks:\n      on_start:\n        - name: start-hook\n          http:\n            url: https://hooks.example.com/inline\n            method: POST\n            body_template: \"start\"\n    steps:\n      - id: run\n        uses: backup\n        with:\n          backup_name: inline-job-backup\n      - id: notify\n        http:\n          url: https://hooks.example.com/step\n          method: PUT\n          body_template: \"done\"\n"
	importRes := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundleDoc})
	if importRes.Code != http.StatusOK {
		t.Fatalf("apply inline job bundle status = %d: %s", importRes.Code, importRes.Body.String())
	}
	stored, err := env.store.GetJobByName(context.Background(), "inline-job")
	if err != nil {
		t.Fatal(err)
	}
	getRes := env.request(http.MethodGet, "/api/v1/jobs/"+stored.ID, nil)
	if getRes.Code != http.StatusOK {
		t.Fatalf("get inline job status = %d: %s", getRes.Code, getRes.Body.String())
	}
	var created jobResponse
	decodeBody(t, getRes, &created)
	if created.ID == "" {
		t.Fatal("imported job id is empty")
	}
	rawHooks, _ := json.Marshal(created.Hooks)
	if !strings.Contains(string(rawHooks), "https://hooks.example.com") {
		t.Fatalf("job response lost sanitized inline definition: %s", rawHooks)
	}
	if strings.Contains(string(rawHooks), "/inline") || strings.Contains(string(rawHooks), "/step") {
		t.Fatalf("job response exposed inline URL path/query tokens: %s", rawHooks)
	}
	rawDef, _ := json.Marshal(created.Definition)
	if !strings.Contains(string(rawDef), "https://hooks.example.com") ||
		strings.Contains(string(rawDef), "/inline") || strings.Contains(string(rawDef), "/step") {
		t.Fatalf("job definition response not URL-sanitized: %s", rawDef)
	}
	stored, err = env.store.GetJob(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawStoredHooks, _ := json.Marshal(stored.Hooks)
	rawStoredDef, _ := json.Marshal(stored.Definition)
	if !strings.Contains(string(rawStoredHooks), "https://hooks.example.com/inline") ||
		!strings.Contains(string(rawStoredDef), "https://hooks.example.com/step") {
		t.Fatalf("stored inline definitions did not preserve original URLs: hooks=%s def=%s", rawStoredHooks, rawStoredDef)
	}
	render := env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if render.Code != http.StatusOK {
		t.Fatalf("render inline job yaml status = %d: %s", render.Code, render.Body.String())
	}
	var rendered struct {
		YAML string `json:"yaml"`
	}
	decodeBody(t, render, &rendered)
	if !strings.Contains(rendered.YAML, "https://hooks.example.com") ||
		strings.Contains(rendered.YAML, "https://hooks.example.com/inline") ||
		strings.Contains(rendered.YAML, "https://hooks.example.com/step") ||
		strings.Count(rendered.YAML, "http:") < 2 {
		t.Fatalf("rendered job YAML not sanitized or lost inline definitions:\n%s", rendered.YAML)
	}
}

func TestRunLogCleanupRequiresSuccessfulDirectSnapshots(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return clock }))
	ctx := context.Background()
	repo := env.createRepositoryViaStore("cleanup-safety-repo", "/srv/restic/cleanup-safety", "pw")
	backup := env.createBackupViaStore("cleanup-safety-backup", repo, t.TempDir())
	run, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusCompleted, SnapshotID: "snap-stale"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutRunLog(ctx, run.ID, "stale log"); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)

	// Failed snapshots listing must never trigger run_logs deletion.
	env.restic.mu.Lock()
	env.restic.snapshotsErr = fmt.Errorf("restic snapshots failed")
	env.restic.mu.Unlock()
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repo.ID+"/snapshots", nil); rec.Code != http.StatusBadGateway {
		t.Fatalf("failed snapshots status = %d, want 502", rec.Code)
	}
	if _, err := env.store.GetRunLog(ctx, run.ID); err != nil {
		t.Fatalf("run log deleted after failed snapshots listing: %v", err)
	}

	// A successful direct snapshots --json listing now drives diff cleanup.
	env.restic.mu.Lock()
	env.restic.snapshotsErr = nil
	env.restic.snapshotsOut = &core.SnapshotsResult{
		CommandResult: core.CommandResult{Operation: core.OperationSnapshots, Status: core.StatusCompleted, ExitCode: 0},
		Snapshots:     []core.Snapshot{{ID: "snap-live"}},
	}
	env.restic.mu.Unlock()
	env.server.SnapshotCache().Clear()
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repo.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("successful snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetRunLog(ctx, run.ID); err == nil {
		t.Fatal("stale run log not removed after successful snapshots listing")
	}
}

func TestJobInlineHookLiteralSecretRejectedAndEnvRefRedacted(t *testing.T) {
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("inline-secret-repo", "/srv/restic/inline-secret", "pw")
	env.createBackupViaStore("inline-secret-backup", repo, t.TempDir())

	// Retired POST /api/v1/jobs is gone; declarative apply rejects literal
	// inline hook secrets.
	badBundle := `version: 1
jobs:
  - name: bad-inline-secret-job
    hooks:
      on_success:
        - http:
            url: https://hooks.example.com/inline
            secret: literal-plaintext-secret
    steps:
      - id: run
        uses: backup
        with:
          backup_name: inline-secret-backup
`
	if rec := env.request(http.MethodPost, "/api/v1/jobs", map[string]any{"name": "bad"}); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v1/jobs status = %d, want 405", rec.Code)
	}
	badJob := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": badBundle})
	if badJob.Code != http.StatusBadRequest {
		t.Fatalf("literal inline hook secret status = %d, want 400: %s", badJob.Code, badJob.Body.String())
	}

	// Declarative apply accepts only an env:// reference, persists the reference,
	// and never returns/renders the secret value.
	const resolvedSecret = "resolved-inline-secret-not-for-response"
	t.Setenv("DREY_SECRET_INLINE_API", resolvedSecret)
	yamlDoc := `version: 1
name: inline-secret-job
hooks:
  on_success:
    - name: inline-hook
      http:
        url: https://hooks.example.com/inline
        method: POST
        secret: env://DREY_SECRET_INLINE_API
steps:
  - id: run
    uses: backup
    with:
      backup_name: inline-secret-backup
  - id: notify
    http:
      url: https://hooks.example.com/step
      method: POST
      secret: env://DREY_SECRET_INLINE_API
`
	create := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": yamlDoc})
	if create.Code != http.StatusOK {
		t.Fatalf("env-ref inline job apply status = %d: %s", create.Code, create.Body.String())
	}
	if strings.Contains(create.Body.String(), resolvedSecret) || strings.Contains(create.Body.String(), "env://DREY_SECRET_INLINE_API") {
		t.Fatalf("job apply response leaked inline secret/ref: %s", create.Body.String())
	}
	stored, err := env.store.GetJobByName(context.Background(), "inline-secret-job")
	if err != nil {
		t.Fatal(err)
	}
	created := jobResponse{ID: stored.ID}
	rawStored, _ := json.Marshal(stored.Hooks)
	if !strings.Contains(string(rawStored), "env://DREY_SECRET_INLINE_API") || strings.Contains(string(rawStored), resolvedSecret) {
		t.Fatalf("stored hooks = %s, want env ref only", rawStored)
	}
	rawDef, _ := json.Marshal(stored.Definition)
	if !strings.Contains(string(rawDef), "env://DREY_SECRET_INLINE_API") || strings.Contains(string(rawDef), resolvedSecret) {
		t.Fatalf("stored definition = %s, want env ref only", rawDef)
	}

	detail := env.request(http.MethodGet, "/api/v1/jobs/"+created.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("job detail status = %d", detail.Code)
	}
	if strings.Contains(detail.Body.String(), resolvedSecret) || strings.Contains(detail.Body.String(), "env://DREY_SECRET_INLINE_API") {
		t.Fatalf("job detail leaked inline secret/ref: %s", detail.Body.String())
	}
	list := env.request(http.MethodGet, "/api/v1/jobs", nil)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), resolvedSecret) ||
		strings.Contains(list.Body.String(), "env://DREY_SECRET_INLINE_API") {
		t.Fatalf("job list leaked inline secret/ref: %s", list.Body.String())
	}
	render := env.request(http.MethodGet, "/api/v1/jobs/"+created.ID+"/yaml", nil)
	if render.Code != http.StatusOK {
		t.Fatalf("job yaml status = %d: %s", render.Code, render.Body.String())
	}
	if strings.Contains(render.Body.String(), resolvedSecret) ||
		strings.Contains(render.Body.String(), "env://DREY_SECRET_INLINE_API") ||
		strings.Contains(render.Body.String(), "/inline") ||
		strings.Contains(render.Body.String(), "/step") {
		t.Fatalf("job YAML render leaked inline secret ref or URL path/query: %s", render.Body.String())
	}
	var rendered jobYAMLResponse
	decodeBody(t, render, &rendered)
	reapply := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": yamlDoc})
	if reapply.Code != http.StatusOK {
		t.Fatalf("reapply job yaml status = %d: %s", reapply.Code, reapply.Body.String())
	}
	storedAfter, err := env.store.GetJob(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawHooksAfter, _ := json.Marshal(storedAfter.Hooks)
	rawDefAfter, _ := json.Marshal(storedAfter.Definition)
	if !strings.Contains(string(rawHooksAfter), "env://DREY_SECRET_INLINE_API") ||
		!strings.Contains(string(rawDefAfter), "env://DREY_SECRET_INLINE_API") ||
		strings.Contains(string(rawHooksAfter), resolvedSecret) || strings.Contains(string(rawDefAfter), resolvedSecret) {
		t.Fatalf("YAML round-trip lost env ref or leaked resolved secret: hooks=%s def=%s", rawHooksAfter, rawDefAfter)
	}

	// Declarative apply with literal inline step secret is rejected too.
	badStepBundle := `version: 1
jobs:
  - name: bad-inline-step-secret
    steps:
      - id: notify
        http:
          url: https://hooks.example.com/step
          secret: literal-step-secret
`
	badStep := env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": badStepBundle})
	if badStep.Code != http.StatusBadRequest {
		t.Fatalf("literal inline step secret status = %d, want 400: %s", badStep.Code, badStep.Body.String())
	}
}

func TestNotificationSettingsPUTValidatesHookConfig(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	put := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": "ftp://example.com/hook",
	})
	if put.Code != http.StatusBadRequest {
		t.Fatalf("PUT notifications ftp URL status = %d, want 400: %s", put.Code, put.Body.String())
	}
	blocked := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": "http://169.254.169.254/latest/meta-data",
	})
	if blocked.Code != http.StatusBadRequest {
		t.Fatalf("PUT notifications metadata-IP status = %d, want 400: %s", blocked.Code, blocked.Body.String())
	}
	credURL := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": "https://user:pass@example.com/hook",
	})
	if credURL.Code != http.StatusBadRequest {
		t.Fatalf("PUT notifications credentials URL status = %d, want 400: %s", credURL.Code, credURL.Body.String())
	}
	noURL := env.request(http.MethodPut, "/api/v1/settings/notifications", map[string]any{
		"enabled": true, "url": "",
	})
	if noURL.Code != http.StatusBadRequest {
		t.Fatalf("PUT notifications enabled without URL status = %d, want 400: %s", noURL.Code, noURL.Body.String())
	}
}

func TestUpdateRepositoryPasswordStoreFailureRollsBackKeyWithDetachedContext(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const oldPassword = "old-rollback-secret"
	const newPassword = "new-rollback-secret"
	repo := env.createRepositoryViaStore("rollback-repo", "/srv/restic/rollback", oldPassword)
	env.createRepositoryViaStore("taken-name", "/srv/restic/taken", "pw")
	rec := env.request(http.MethodPatch, "/api/v1/repos/"+repo.ID, map[string]any{
		"name": "taken-name", "password": newPassword,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate rename with password status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	env.restic.mu.Lock()
	calls := append([]core.KeyPasswdOptions(nil), env.restic.keyPasswdCalls...)
	repos := append([]core.Repository(nil), env.restic.keyPasswdRepo...)
	env.restic.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("key passwd calls = %+v, want rotation + rollback", calls)
	}
	if calls[0].NewPassword != newPassword || repos[0].Password != oldPassword ||
		calls[1].NewPassword != oldPassword || repos[1].Password != newPassword {
		t.Fatalf("rotation/rollback calls = %+v repos = %+v", calls, repos)
	}
	stored, err := env.store.GetRepository(context.Background(), repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := env.store.DecryptRepositoryPassword(stored)
	if err != nil || string(plaintext) != oldPassword {
		t.Fatalf("stored password after rollback = %q, %v", plaintext, err)
	}
}

func TestGitProviderBoundSyncValidatesEffectiveAuthHTTPS(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	createProvider := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "token-provider", "provider_type": "generic", "base_url": "https://example.com",
		"auth_type": "token", "auth_secret": "provider-token",
	})
	if createProvider.Code != http.StatusCreated {
		t.Fatalf("create provider status = %d: %s", createProvider.Code, createProvider.Body.String())
	}
	var tokenProvider gitProviderResponse
	decodeBody(t, createProvider, &tokenProvider)
	bad := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "ssh-with-token-provider", "repo_url": "ssh://git@example.com/org/repo.git",
		"provider_id": tokenProvider.ID, "auth_type": "none",
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("http sync bound to token provider status = %d, want 400: %s", bad.Code, bad.Body.String())
	}
	noneProviderRes := env.request(http.MethodPost, "/api/v1/git-providers", map[string]any{
		"name": "none-provider", "provider_type": "generic", "base_url": "https://example.com",
		"auth_type": "none",
	})
	if noneProviderRes.Code != http.StatusCreated {
		t.Fatalf("create none provider status = %d: %s", noneProviderRes.Code, noneProviderRes.Body.String())
	}
	var noneProvider gitProviderResponse
	decodeBody(t, noneProviderRes, &noneProvider)
	rejected := env.request(http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "ssh-with-none-provider", "repo_url": "ssh://git@example.com/org/repo.git",
		"provider_id": noneProvider.ID,
	})
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("ssh sync bound to none provider status = %d, want 400: %s", rejected.Code, rejected.Body.String())
	}
}
