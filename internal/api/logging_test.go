package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/store"
)

func parseJSONLogLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		out = append(out, entry)
	}
	return out
}

func TestAccessLogDefaultInfoZeroNoise(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
	})
	for i := 0; i < 5; i++ {
		if rec := env.request(http.MethodGet, "/healthz", nil); rec.Code != http.StatusOK {
			t.Fatalf("healthz status = %d", rec.Code)
		}
	}
	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	if rec := env.request(http.MethodGet, "/api/v1/repos", nil); rec.Code != http.StatusOK {
		t.Fatalf("repos status = %d", rec.Code)
	}
	entries := parseJSONLogLines(t, logs.String())
	for _, e := range entries {
		if e["msg"] == "http request" {
			t.Fatalf("default INFO emitted http request log: %+v", e)
		}
	}
}

func TestAccessLogStatusLevelsAndPathRedaction(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, logging.LevelTrace, logging.FormatJSON)
	})
	const pat = "drey_pat_secret_path_leak_test_1234"
	const agToken = "drey_ag_secret_path_leak_test_5678"
	const rpToken = "drey_rp_secret_path_leak_test_9012"
	const epToken = "drey_ep_secret_path_leak_test_3456"

	// Trigger healthz (TRACE), normal API (DEBUG), secret-shaped path (redacted).
	if rec := env.request(http.MethodGet, "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	if rec := env.request(http.MethodGet, "/api/v1/version", nil); rec.Code != http.StatusOK {
		t.Fatalf("version status = %d", rec.Code)
	}
	for _, secretPath := range []string{
		"/api/v1/" + pat,
		"/api/v1/" + agToken,
		"/api/v1/" + rpToken,
		"/api/v1/" + epToken,
	} {
		_ = env.request(http.MethodGet, secretPath, nil)
	}

	raw := logs.String()
	for _, s := range []string{pat, agToken, rpToken, epToken} {
		if strings.Contains(raw, s) {
			t.Fatalf("TRACE logs leaked secret %q:\n%s", s, raw)
		}
	}

	entries := parseJSONLogLines(t, raw)
	var sawHealthzTrace, sawVersionDebug bool
	for _, e := range entries {
		if e["msg"] != "http request" {
			continue
		}
		if e["path"] == "/healthz" && e["level"] == "TRACE" {
			sawHealthzTrace = true
		}
		if e["path"] == "/api/v1/version" && e["level"] == "DEBUG" {
			sawVersionDebug = true
		}
	}
	if !sawHealthzTrace {
		t.Fatalf("missing TRACE /healthz entry:\n%s", raw)
	}
	if !sawVersionDebug {
		t.Fatalf("missing DEBUG /api/v1/version entry:\n%s", raw)
	}
}

func TestWebhookVerificationFailureLogsWarnWithoutSecret(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
	})
	const webhookSecret = "super-secret-webhook-signing-value"
	syncCfg := newWebhookTestSync(t, env, "log-webhook-sync", "main", webhookSecret, false, true)
	req := httptest.NewRequest(http.MethodPost, "/hooks/github/sync/"+syncCfg.ID, strings.NewReader(`{"ref":"refs/heads/main"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	raw := logs.String()
	if strings.Contains(raw, webhookSecret) || strings.Contains(raw, "deadbeef") {
		t.Fatalf("webhook failure log leaked secret/signature:\n%s", raw)
	}
	entries := parseJSONLogLines(t, raw)
	var sawWebhookWarn, sawHTTPWarn bool
	for _, e := range entries {
		if e["msg"] == "webhook verification failed" && e["level"] == "WARN" {
			sawWebhookWarn = true
		}
		if e["msg"] == "http request" && e["level"] == "WARN" && e["status"] == float64(401) {
			sawHTTPWarn = true
		}
	}
	if !sawWebhookWarn || !sawHTTPWarn {
		t.Fatalf("expected webhook WARN and HTTP 401 WARN, got:\n%s", raw)
	}
}

func TestSSEEventBroadcastLoggedAtTraceWithoutMessage(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, logging.LevelTrace, logging.FormatJSON)
	})
	repo := env.createRepositoryViaStore("sse-trace-repo", "/srv/restic/sse-trace", "repo-pw")
	run, err := env.store.CreateRun(context.Background(), store.CreateRunParams{
		RepoID:    repo.ID,
		Operation: string(core.OperationBackup),
	})
	if err != nil {
		t.Fatalf("CreateRun error = %v", err)
	}
	const sensitiveMsg = "password=super-secret-inline-value"
	srv := httptest.NewServer(env.server.Router())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/runs/"+run.ID+"/events", nil)
	done := make(chan struct{})
	var statusCode int
	var reqErr error
	go func() {
		defer close(done)
		var resp *http.Response
		resp, reqErr = http.DefaultClient.Do(req)
		if reqErr == nil {
			statusCode = resp.StatusCode
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
	}()
	// Give the handler time to subscribe, then publish a terminal event.
	time.Sleep(100 * time.Millisecond)
	env.events.Publish(core.Event{
		RunID:   run.ID,
		Type:    core.EventRunCompleted,
		Status:  core.StatusCompleted,
		Message: sensitiveMsg,
	})
	<-done
	if reqErr != nil || statusCode != http.StatusOK {
		t.Fatalf("SSE request failed: err=%v status=%d", reqErr, statusCode)
	}

	raw := logs.String()
	if strings.Contains(raw, sensitiveMsg) || strings.Contains(raw, "super-secret-inline-value") {
		t.Fatalf("TRACE SSE log leaked event message:\n%s", raw)
	}
	entries := parseJSONLogLines(t, raw)
	found := false
	for _, e := range entries {
		if e["msg"] == "sse event sent" && e["level"] == "TRACE" && e["event_type"] == "run.completed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected TRACE sse event sent log:\n%s", raw)
	}
}

func TestLifecycleEventsLoggedAtInfo(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
	})
	// Pause & resume globally.
	if rec := env.request(http.MethodPost, "/api/v1/backups/pause-all", nil); rec.Code != http.StatusOK {
		t.Fatalf("pause-all status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodPost, "/api/v1/backups/resume-all", nil); rec.Code != http.StatusOK {
		t.Fatalf("resume-all status = %d: %s", rec.Code, rec.Body.String())
	}
	// Check repo.
	repo := env.createRepositoryViaStore("lifecycle-log-repo", "/srv/restic/lifecycle-log", "pw")
	if rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/check", map[string]any{"subset": "10%"}); rec.Code != http.StatusOK {
		t.Fatalf("check status = %d: %s", rec.Code, rec.Body.String())
	}
	// Unlock repo.
	if rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/unlock", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("unlock status = %d: %s", rec.Code, rec.Body.String())
	}

	entries := parseJSONLogLines(t, logs.String())
	wantMsgs := map[string]bool{
		"check started":   false,
		"check finished":  false,
		"unlock started":  false,
		"unlock finished": false,
	}
	var sawPauseAudit, sawResumeAudit bool
	for _, e := range entries {
		msg, _ := e["msg"].(string)
		lvl, _ := e["level"].(string)
		if _, ok := wantMsgs[msg]; ok && lvl == "INFO" {
			wantMsgs[msg] = true
		}
		if msg == "audit event" && lvl == "INFO" {
			if e["action"] == "backups.pause_all" {
				sawPauseAudit = true
			}
			if e["action"] == "backups.resume_all" {
				sawResumeAudit = true
			}
		}
	}
	for msg, seen := range wantMsgs {
		if !seen {
			t.Fatalf("missing INFO lifecycle log %q:\n%s", msg, logs.String())
		}
	}
	if !sawPauseAudit || !sawResumeAudit {
		t.Fatalf("missing INFO pause/resume audit logs:\n%s", logs.String())
	}
}

func TestRedactionRedlineAtTraceAndDebug(t *testing.T) {
	t.Parallel()
	secrets := []string{
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"drey_pat_abcdef1234567890",
		"drey_ag_abcdef1234567890",
		"drey_rp_abcdef1234567890",
		"drey_ep_abcdef1234567890",
		"restic-super-secret-password",
		"AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ",
		"webhook-signing-secret-xyz",
		"Bearer drey_pat_authheader999",
	}
	raw := strings.Join([]string{
		"DREY_ENCRYPTION_KEY=" + secrets[0],
		"pat=" + secrets[1],
		"ag=" + secrets[2],
		"rp=" + secrets[3],
		"ep=" + secrets[4],
		"RESTIC_PASSWORD=" + secrets[5],
		"SOPS_AGE_KEY=" + secrets[6],
		"WEBHOOK_SECRET=" + secrets[7],
		"Authorization: " + secrets[8],
	}, "\n")
	cleaned := redact.Patterns(raw)
	for _, s := range secrets {
		if strings.Contains(cleaned, s) {
			t.Fatalf("redact.Patterns leaked secret %q in:\n%s", s, cleaned)
		}
	}
	if !strings.Contains(cleaned, redact.Mask) {
		t.Fatalf("expected mask marker in redacted output: %s", cleaned)
	}
}

type failingSSEWriter struct {
	header http.Header
	code   int
}

func (w *failingSSEWriter) Header() http.Header         { return w.header }
func (w *failingSSEWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *failingSSEWriter) Flush()                      {}
func (w *failingSSEWriter) Write(_ []byte) (int, error) { return 0, errors.New("broken pipe") }

func TestSSEWriteFailureDoesNotLogSent(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, logging.LevelTrace, logging.FormatJSON)
	})
	repo := env.createRepositoryViaStore("sse-fail-repo", "/srv/restic/sse-fail", "pw")
	run, err := env.store.CreateRun(context.Background(), store.CreateRunParams{
		RepoID:    repo.ID,
		Operation: string(core.OperationBackup),
	})
	if err != nil {
		t.Fatalf("CreateRun error = %v", err)
	}
	if _, err := env.store.FinishRun(context.Background(), run.ID, store.FinishRunParams{
		Status: store.RunStatusCompleted,
	}); err != nil {
		t.Fatalf("FinishRun error = %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("runID", run.ID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	w := &failingSSEWriter{header: make(http.Header)}
	env.server.handleRunEvents(w, req)

	if strings.Contains(logs.String(), `"msg":"sse event sent"`) {
		t.Fatalf("failed SSE write must not log sse event sent:\n%s", logs.String())
	}
}

func TestWebhookErrorLogsRedactSecrets(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelError, logging.FormatJSON)
	})
	const webhookSecret = "drey_pat_webhook_decrypt_should_never_leak"
	syncCfg := newWebhookTestSync(t, env, "log-webhook-err-sync", "main", webhookSecret, false, true)
	if err := env.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/hooks/github/sync/"+syncCfg.ID, strings.NewReader(`{"ref":"refs/heads/main"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	raw := logs.String()
	if strings.Contains(raw, webhookSecret) || strings.Contains(raw, "deadbeef") {
		t.Fatalf("webhook error log leaked secret/signature:\n%s", raw)
	}
	entries := parseJSONLogLines(t, raw)
	var sawErr bool
	for _, e := range entries {
		if e["msg"] == "webhook sync lookup failed" && e["level"] == "ERROR" {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatalf("expected ERROR webhook sync lookup failed:\n%s", raw)
	}
}
