package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

const testAdminToken = "drey-admin-token-for-tests-0123456789"

func TestLoadAdminTokenFromEnv(t *testing.T) {
	tokenFile := func(content string) func(string) (io.ReadCloser, error) {
		return func(string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(content)), nil
		}
	}

	t.Run("unset disables auth", func(t *testing.T) {
		token, err := LoadAdminTokenFromEnv(envMap(nil), nil)
		if err != nil || token != "" {
			t.Fatalf("LoadAdminTokenFromEnv() = %q, %v, want empty, nil", token, err)
		}
	})
	t.Run("inline token is trimmed", func(t *testing.T) {
		token, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminToken: "  " + testAdminToken + "\n"}), nil)
		if err != nil || token != testAdminToken {
			t.Fatalf("token = %q, %v", token, err)
		}
	})
	t.Run("file token is trimmed (bounded read)", func(t *testing.T) {
		token, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminTokenFile: "/run/secrets/drey-admin"}), tokenFile(testAdminToken+"\n"))
		if err != nil || token != testAdminToken {
			t.Fatalf("token = %q, %v", token, err)
		}
	})
	t.Run("both sources rejected", func(t *testing.T) {
		_, err := LoadAdminTokenFromEnv(envMap(map[string]string{
			EnvAdminToken:     testAdminToken,
			EnvAdminTokenFile: "/run/secrets/drey-admin",
		}), tokenFile(testAdminToken))
		if err == nil {
			t.Fatal("error = nil, want error")
		}
	})
	t.Run("short token rejected", func(t *testing.T) {
		if _, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminToken: "short"}), nil); err == nil {
			t.Fatal("error = nil, want error")
		}
	})
	t.Run("control characters rejected", func(t *testing.T) {
		if _, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminToken: testAdminToken + "\x01"}), nil); err == nil {
			t.Fatal("error = nil, want error")
		}
	})
	t.Run("oversized file rejected", func(t *testing.T) {
		_, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminTokenFile: "/run/secrets/big"}), tokenFile(strings.Repeat("a", maxAdminTokenFileBytes+1)))
		if err == nil {
			t.Fatal("error = nil, want error")
		}
	})
	t.Run("unreadable file rejected", func(t *testing.T) {
		_, err := LoadAdminTokenFromEnv(envMap(map[string]string{EnvAdminTokenFile: "/run/secrets/missing"}), func(string) (io.ReadCloser, error) {
			return nil, errors.New("permission denied")
		})
		if err == nil {
			t.Fatal("error = nil, want error")
		}
	})
}

func TestAdminTokenProtectsAPIPrefix(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config) { cfg.AdminToken = testAdminToken })

	// Without credentials the /api/v1 surface is challenged. The schema-only
	// OpenAPI documents are intentionally public for the /docs UI and covered by
	// TestDocsAndOpenAPIDocumentsStayPublicBehindAdminToken.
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
		if strings.Contains(rec.Body.String(), testAdminToken) {
			t.Fatalf("%s response leaks the token", path)
		}
	}

	// A wrong token is rejected.
	req := env.request(http.MethodGet, "/api/v1/repos", nil)
	if req.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", req.Code)
	}

	// The correct bearer token is accepted.
	authed := env.requestWithToken(http.MethodGet, "/api/v1/repos", "not-the-token")
	if authed.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", authed.Code)
	}
	authed = env.requestWithToken(http.MethodGet, "/api/v1/repos", testAdminToken)
	if authed.Code != http.StatusOK {
		t.Fatalf("authed status = %d, want 200: %s", authed.Code, authed.Body.String())
	}

	// /healthz stays unauthenticated.
	if rec := env.request(http.MethodGet, "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
}

func TestAdminTokenProtectsSSE(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config) { cfg.AdminToken = testAdminToken })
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
	authed := env.requestWithToken(http.MethodGet, "/api/v1/runs/"+run.ID+"/events", testAdminToken)
	if authed.Code != http.StatusOK {
		t.Fatalf("authed SSE status = %d, want 200", authed.Code)
	}
	if body := authed.Body.String(); !strings.Contains(body, string("run.completed")) {
		t.Fatalf("SSE body = %q, want the terminal event", body)
	}
}

func TestAdminTokenNeverLogged(t *testing.T) {
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.AdminToken = testAdminToken
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})

	_ = env.requestWithToken(http.MethodGet, "/api/v1/repos", "wrong-token-value-000000000")
	_ = env.requestWithToken(http.MethodGet, "/api/v1/repos", testAdminToken)
	_ = env.request(http.MethodGet, "/api/v1/repos", nil)

	logged := logs.String()
	if strings.Contains(logged, testAdminToken) || strings.Contains(logged, "wrong-token-value") {
		t.Fatalf("log output leaks a token: %s", logged)
	}
}
