package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestOwnerSessionProtectsAPIPrefix(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)

	// Without credentials the /api/v1 surface is challenged. The schema-only
	// OpenAPI documents are intentionally public for the /docs UI.
	for _, path := range []string{
		"/api/v1/repos",
		"/api/v1/version",
		"/api/v1/nope",
	} {
		rec := env.request(http.MethodGet, path, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", path, rec.Code)
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="drey"` {
			t.Fatalf("%s WWW-Authenticate = %q", path, got)
		}
	}

	if rec := env.requestWithToken(http.MethodGet, "/api/v1/repos", "not-the-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/repos", ownerToken); rec.Code != http.StatusOK {
		t.Fatalf("bearer session status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := env.requestWithCookie(http.MethodGet, "/api/v1/repos", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("cookie session status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// /healthz stays unauthenticated.
	if rec := env.request(http.MethodGet, "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
}

func TestOwnerSessionProtectsSSE(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)
	repository := env.createRepositoryViaStore("sse-auth", "/srv/restic/sse-auth", "p")
	run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(t.Context(), run.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	unauthed := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", nil)
	if unauthed.Code != http.StatusUnauthorized {
		t.Fatalf("unauthed SSE status = %d, want 401", unauthed.Code)
	}
	authed := env.requestWithCookie(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", ownerToken, nil)
	if authed.Code != http.StatusOK {
		t.Fatalf("authed SSE status = %d, want 200", authed.Code)
	}
	if body := authed.Body.String(); !strings.Contains(body, string("run.completed")) {
		t.Fatalf("SSE body = %q, want the terminal event", body)
	}
}

func TestResolveRequestAuthMapsOnlySessionErrorsTo401(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	env.initializeOwner(t)

	// An unknown session token is an ordinary unauthenticated request (401).
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", "drey_sess_unknown_token_value"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown session status = %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// An expired session token also maps to 401.
	expiredToken := "drey_sess_expired_token_value"
	if _, err := env.store.CreateOwnerSession(context.Background(), store.CreateOwnerSessionParams{
		TokenHash: hashOwnerSessionToken(expiredToken),
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateOwnerSession(expired) error = %v", err)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", expiredToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// A non-session store error (simulated by an already-canceled request
	// context) must surface as 500 and be logged rather than leaked or masked
	// as a 401.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transientToken := "drey_sess_transient_store_error_token"
	req := httptest.NewRequest(http.MethodGet, "/api/v1/state", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+transientToken)
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("store error status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	logged := logs.String()
	if !strings.Contains(logged, "resolve authentication") {
		t.Fatalf("store error was not logged: %s", logged)
	}
	if strings.Contains(logged, transientToken) || strings.Contains(rec.Body.String(), transientToken) {
		t.Fatalf("store error response/log leaked session token: logs=%s body=%s", logged, rec.Body.String())
	}
}

func TestAuthTokensNeverLogged(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	ownerToken := env.initializeOwner(t)

	_ = env.requestWithToken(http.MethodGet, "/api/v1/repos", "wrong-token-value-000000000")
	_ = env.requestWithToken(http.MethodGet, "/api/v1/repos", ownerToken)
	_ = env.request(http.MethodGet, "/api/v1/repos", nil)

	created := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "automation"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create API token status = %d: %s", created.Code, created.Body.String())
	}
	var token ownerAPITokenResponse
	decodeBody(t, created, &token)
	_ = env.requestWithToken(http.MethodGet, "/api/v1/state", token.Token)

	logged := logs.String()
	for _, secret := range []string{ownerToken, token.Token, "wrong-token-value"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log output leaked a token: %s", logged)
		}
	}
}
