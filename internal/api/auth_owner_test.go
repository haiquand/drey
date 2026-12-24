package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func doRequest(t *testing.T, env *testEnv, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(encoded))
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	return rec
}

func TestOwnerAuthSetupLoginLogoutFlow(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()

	status := env.request(http.MethodGet, "/api/v1/auth/status", nil)
	if status.Code != http.StatusOK {
		t.Fatalf("initial status = %d: %s", status.Code, status.Body.String())
	}
	var st authStatusResponse
	decodeBody(t, status, &st)
	if st.Initialized || st.AuthEnabled || st.SetupTokenRequired || st.Authenticated || st.Username != "" {
		t.Fatalf("initial auth status = %+v", st)
	}

	short := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "short",
	})
	if short.Code != http.StatusBadRequest {
		t.Fatalf("short password setup status = %d, want 400", short.Code)
	}

	setup := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "correct horse battery",
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d: %s", setup.Code, setup.Body.String())
	}
	if strings.Contains(setup.Body.String(), "correct horse battery") || strings.Contains(setup.Body.String(), "$2a$") {
		t.Fatalf("setup response leaked password material: %s", setup.Body.String())
	}
	var session authSessionResponse
	decodeBody(t, setup, &session)
	if session.Username != "owner" {
		t.Fatalf("setup session = %+v", session)
	}
	var tokenKeys map[string]any
	decodeBody(t, setup, &tokenKeys)
	if _, exists := tokenKeys["token"]; exists {
		t.Fatalf("setup response must not contain a token field: %s", setup.Body.String())
	}
	cookies := setup.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("setup did not set drey_session cookie")
	}
	cookie := cookies[0]
	if cookie.Name != SessionCookieName || cookie.Value == "" || !cookie.HttpOnly ||
		cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Secure {
		t.Fatalf("setup cookie = %+v", cookie)
	}
	sessionToken := cookie.Value
	if strings.Contains(setup.Body.String(), "drey_session") {
		t.Fatal("unexpected cookie name in body")
	}
	// Only the SHA-256 hash is stored, never the plaintext token.
	sessions, err := env.store.ListOwnerSessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListOwnerSessions() = %+v, %v", sessions, err)
	}
	if sessions[0].TokenHash == sessionToken || sessions[0].TokenHash != hashOwnerSessionToken(sessionToken) {
		t.Fatalf("stored token_hash = %q, want SHA-256 hash", sessions[0].TokenHash)
	}
	account, err := env.store.GetOwnerAccount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if account.PasswordHash == "correct horse battery" || !strings.HasPrefix(account.PasswordHash, "$2") {
		t.Fatalf("stored password_hash = %q, want bcrypt hash", account.PasswordHash)
	}

	again := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "other", "password": "another password",
	})
	if again.Code != http.StatusConflict {
		t.Fatalf("second setup status = %d, want 409", again.Code)
	}

	// Protected endpoints now require auth; both cookie and session bearer work.
	if rec := env.request(http.MethodGet, "/api/v1/repos", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated protected status = %d, want 401", rec.Code)
	}
	if rec := doRequest(t, env, http.MethodGet, "/api/v1/repos", nil, map[string]string{"Cookie": SessionCookieName + "=" + sessionToken}); rec.Code != http.StatusOK {
		t.Fatalf("cookie auth status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/repos", sessionToken); rec.Code != http.StatusOK {
		t.Fatalf("bearer session status = %d: %s", rec.Code, rec.Body.String())
	}

	authedStatus := env.requestWithToken(http.MethodGet, "/api/v1/auth/status", sessionToken)
	if authedStatus.Code != http.StatusOK {
		t.Fatalf("authed status = %d", authedStatus.Code)
	}
	decodeBody(t, authedStatus, &st)
	if !st.Initialized || !st.AuthEnabled || st.SetupTokenRequired || !st.Authenticated || st.Username != "owner" {
		t.Fatalf("authed status = %+v", st)
	}

	// Login failures always return 401.
	for _, body := range []map[string]any{
		{"username": "owner", "password": "wrong password"},
		{"username": "unknown", "password": "wrong password"},
		{"username": "", "password": ""},
	} {
		if rec := env.request(http.MethodPost, "/api/v1/auth/login", body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("login failure status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
	}

	login := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "correct horse battery",
	})
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.Code, login.Body.String())
	}
	var second authSessionResponse
	decodeBody(t, login, &second)
	if second.Username != "owner" {
		t.Fatalf("login response = %+v", second)
	}
	loginKeys := map[string]any{}
	decodeBody(t, login, &loginKeys)
	if _, exists := loginKeys["token"]; exists {
		t.Fatalf("login response must not contain a token field: %s", login.Body.String())
	}
	loginCookies := login.Result().Cookies()
	if len(loginCookies) == 0 || loginCookies[0].Value == "" || loginCookies[0].Value == sessionToken {
		t.Fatalf("login cookie = %+v, want a fresh token", loginCookies)
	}
	secondToken := loginCookies[0].Value

	// Logout revokes the cookie session and clears the cookie.
	logout := doRequest(t, env, http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"Cookie": SessionCookieName + "=" + sessionToken,
	})
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status = %d: %s", logout.Code, logout.Body.String())
	}
	cleared := logout.Result().Cookies()
	if len(cleared) == 0 || cleared[0].Name != SessionCookieName || cleared[0].MaxAge >= 0 || cleared[0].Value != "" {
		t.Fatalf("logout cookie = %+v, want cleared", cleared)
	}
	if rec := doRequest(t, env, http.MethodGet, "/api/v1/repos", nil, map[string]string{"Cookie": SessionCookieName + "=" + sessionToken}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/repos", secondToken); rec.Code != http.StatusOK {
		t.Fatalf("other session status = %d, want 200", rec.Code)
	}

	// Logout requires authentication.
	if rec := env.request(http.MethodPost, "/api/v1/auth/logout", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated logout status = %d, want 401", rec.Code)
	}
}

func TestOwnerAuthNeverLogsSecrets(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	const password = "very-secret-password-value"
	setup := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": password,
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d: %s", setup.Code, setup.Body.String())
	}
	cookies := setup.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("setup did not set a session cookie")
	}
	sessionToken := cookies[0].Value
	tokenHash := hashOwnerSessionToken(sessionToken)
	if strings.Contains(logs.String(), password) || strings.Contains(logs.String(), sessionToken) || strings.Contains(logs.String(), tokenHash) {
		t.Fatalf("logs leaked auth secrets: %s", logs.String())
	}
	audits, err := env.store.ListAudits(context.Background(), store.AuditFilter{Action: "owner.setup", Limit: 10})
	if err != nil || len(audits) != 1 {
		t.Fatalf("owner.setup audits = %+v, %v", audits, err)
	}
	encoded, _ := json.Marshal(audits[0])
	if strings.Contains(string(encoded), password) || strings.Contains(string(encoded), sessionToken) || strings.Contains(string(encoded), tokenHash) {
		t.Fatalf("audit leaked auth secrets: %s", encoded)
	}
}

func TestPauseResumeAllBackups(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("pause-repo", "/srv/restic/pause", "pw")
	uiBackup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "ui-scheduled", RepoID: repo.ID, Sources: []string{"/data"},
		Schedule: &store.Schedule{Enabled: true, CronExpr: "0 2 * * *", Timezone: "UTC", OverlapPolicy: store.ScheduleOverlapSkip},
	})
	if err != nil {
		t.Fatal(err)
	}
	gitBackup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "git-scheduled", RepoID: repo.ID, Sources: []string{"/data"}, ManagedBy: "git:prod",
		Schedule: &store.Schedule{Enabled: true, CronExpr: "0 3 * * *", Timezone: "UTC", OverlapPolicy: store.ScheduleOverlapSkip},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "ui-manual", RepoID: repo.ID, Sources: []string{"/data"},
	}); err != nil {
		t.Fatal(err)
	}

	pause := env.request(http.MethodPost, "/api/v1/backups/pause-all", nil)
	if pause.Code != http.StatusOK {
		t.Fatalf("pause status = %d: %s", pause.Code, pause.Body.String())
	}
	var paused pauseAllResponse
	decodeBody(t, pause, &paused)
	if !paused.Paused || paused.AffectedCount != 1 || paused.GitopsUnaffectedCount != 1 {
		t.Fatalf("pause response = %+v", paused)
	}
	// Individual schedule.enabled flags are untouched.
	for _, id := range []string{uiBackup.ID, gitBackup.ID} {
		stored, err := env.store.GetBackup(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !stored.Schedule.Enabled {
			t.Fatalf("backup %q schedule.enabled was modified", stored.Name)
		}
	}
	state := env.request(http.MethodGet, "/api/v1/state", nil)
	var stateBody stateResponse
	decodeBody(t, state, &stateBody)
	if !stateBody.BackupsPaused {
		t.Fatal("state backups_paused = false after pause-all")
	}
	pausedSetting, err := env.store.GetBackupsPaused(ctx)
	if err != nil || !pausedSetting {
		t.Fatalf("persisted backups_paused = %v, %v", pausedSetting, err)
	}

	resume := env.request(http.MethodPost, "/api/v1/backups/resume-all", nil)
	if resume.Code != http.StatusOK {
		t.Fatalf("resume status = %d: %s", resume.Code, resume.Body.String())
	}
	var resumed resumeAllResponse
	decodeBody(t, resume, &resumed)
	if resumed.Paused || resumed.AffectedCount != 1 {
		t.Fatalf("resume response = %+v", resumed)
	}
	state = env.request(http.MethodGet, "/api/v1/state", nil)
	decodeBody(t, state, &stateBody)
	if stateBody.BackupsPaused {
		t.Fatal("state backups_paused = true after resume-all")
	}
	audits, err := env.store.ListAudits(ctx, store.AuditFilter{ResourceType: "backup", Limit: 10})
	if err != nil || len(audits) < 2 {
		t.Fatalf("pause/resume audits = %+v, %v", audits, err)
	}
}

func TestRunLogAPIAndCleanup(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return clock }))
	ctx := context.Background()
	repo := env.createRepositoryViaStore("log-repo", "/srv/restic/log", "pw")
	backup := env.createBackupViaStore("log-backup", repo, t.TempDir())

	const content = "{\"message_type\":\"status\",\"percent_done\":0.5}\n{\"message_type\":\"summary\",\"snapshot_id\":\"snap-live\"}\n"
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationBackup,
				Status: core.StatusCompleted, ExitCode: 0, Output: content,
			},
			SnapshotID: "snap-live",
		}, nil
	}
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)

	logRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/log", nil)
	if logRec.Code != http.StatusOK {
		t.Fatalf("log status = %d: %s", logRec.Code, logRec.Body.String())
	}
	var logBody runLogResponse
	decodeBody(t, logRec, &logBody)
	if !logBody.Available || logBody.RunID != run.ID || logBody.Content != content || logBody.SizeBytes != len(content) {
		t.Fatalf("log body = %+v", logBody)
	}

	// A run without a stored log is available=false; missing runs are 404.
	noLog, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, Operation: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, noLog.ID, store.FinishRunParams{Status: store.RunStatusFailed}); err != nil {
		t.Fatal(err)
	}
	emptyRec := env.request(http.MethodGet, "/api/v1/runs/"+noLog.ID+"/log", nil)
	var emptyBody runLogResponse
	decodeBody(t, emptyRec, &emptyBody)
	if emptyBody.Available || emptyBody.Content != "" || emptyBody.SizeBytes != 0 || emptyBody.RunID != noLog.ID {
		t.Fatalf("empty log body = %+v", emptyBody)
	}
	if rec := env.request(http.MethodGet, "/api/v1/runs/missing/log", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing run log status = %d, want 404", rec.Code)
	}

	// Snapshot refresh cleans logs for removed snapshots and caps no-snapshot
	// failed logs at the latest 20 per backup_id.
	deadRun, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, deadRun.ID, store.FinishRunParams{
		Status: store.RunStatusCompleted, SnapshotID: "snap-dead",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutRunLog(ctx, deadRun.ID, "dead log"); err != nil {
		t.Fatal(err)
	}
	for range 22 {
		failed, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.FinishRun(ctx, failed.ID, store.FinishRunParams{Status: store.RunStatusFailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.PutRunLog(ctx, failed.ID, "failed log"); err != nil {
			t.Fatal(err)
		}
	}
	// Advance the store clock beyond the 10-minute protection window so the
	// aged runs/logs become eligible for diff cleanup.
	clock = clock.Add(time.Hour)
	env.restic.mu.Lock()
	env.restic.snapshotsOut = &core.SnapshotsResult{
		CommandResult: core.CommandResult{Operation: core.OperationSnapshots, Status: core.StatusCompleted, ExitCode: 0},
		Snapshots:     []core.Snapshot{{ID: "snap-live"}},
	}
	env.restic.mu.Unlock()
	if rec := env.request(http.MethodGet, "/api/v1/repos/"+repo.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("snapshots refresh status = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetRunLog(ctx, deadRun.ID); err == nil {
		t.Fatal("dead snapshot run log was not cleaned up")
	}
	if _, err := env.store.GetRunLog(ctx, run.ID); err != nil {
		t.Fatalf("live snapshot run log was removed: %v", err)
	}
	logs, err := env.store.ListRunLogs(ctx, 500)
	if err != nil {
		t.Fatal(err)
	}
	failedLogs := 0
	for _, entry := range logs {
		if entry.Content == "failed log" {
			failedLogs++
		}
	}
	if failedLogs != store.DefaultNoSnapshotRunLogRetention {
		t.Fatalf("retained failed logs = %d, want %d", failedLogs, store.DefaultNoSnapshotRunLogRetention)
	}
}

func TestRunLogLargeOutputWarnsWithoutTruncating(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	repo := env.createRepositoryViaStore("large-log-repo", "/srv/restic/large-log", "pw")
	backup := env.createBackupViaStore("large-log-backup", repo, t.TempDir())
	content := strings.Repeat("x", store.RunLogSizeWarnThreshold+1024)
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationBackup,
				Status: core.StatusCompleted, ExitCode: 0, Output: content,
			},
			SnapshotID: "snap-large",
		}, nil
	}
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	var accepted runResponse
	decodeBody(t, start, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	stored, err := env.store.GetRunLog(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("GetRunLog() error = %v", err)
	}
	if stored.Content != content || stored.SizeBytes != len(content) {
		t.Fatalf("stored log was truncated: size=%d want=%d", stored.SizeBytes, len(content))
	}
	logOutput := logs.String()
	if !strings.Contains(logOutput, `msg="run log exceeds 256KB threshold"`) ||
		!strings.Contains(logOutput, "run_id="+run.ID) ||
		!strings.Contains(logOutput, "backup_id="+backup.ID) ||
		!strings.Contains(logOutput, "bytes="+strconv.Itoa(len(content))) {
		t.Fatalf("missing structured warn in logs: %s", logOutput)
	}
}
