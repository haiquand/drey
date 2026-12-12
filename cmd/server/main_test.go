package main

import (
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func testMasterKeyHex() string {
	raw := make([]byte, secret.KeySize)
	for i := range raw {
		raw[i] = byte(0x30 + i)
	}
	return hex.EncodeToString(raw)
}

// stubRestic satisfies api.Restic; the routing tests never run a command.
type stubRestic struct{}

func (stubRestic) Init(context.Context, core.Repository, core.InitOptions) (*core.InitResult, error) {
	return &core.InitResult{}, nil
}

func (stubRestic) VerifyExisting(context.Context, core.Repository, ...core.VerifyOptions) (*core.VerifyResult, error) {
	return &core.VerifyResult{}, nil
}

func (stubRestic) Snapshots(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
	return &core.SnapshotsResult{}, nil
}

func (stubRestic) Backup(context.Context, core.Repository, core.BackupOptions) (*core.BackupResult, error) {
	return &core.BackupResult{}, nil
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.listen != defaultListen || cfg.dbPath != defaultDBPath || cfg.resticPath != defaultResticPath {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.logLevel != slog.LevelInfo || cfg.shutdownTimeout <= 0 {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadConfigEnvAndFlags(t *testing.T) {
	env := envMap(map[string]string{
		"DREY_LISTEN":      "127.0.0.1:9000",
		"DREY_DB_PATH":     "/var/lib/drey/env.db",
		"DREY_RESTIC_PATH": "/usr/bin/restic",
		"DREY_LOG_LEVEL":   "debug",
	})
	cfg, err := loadConfig([]string{"-listen", "127.0.0.1:9001", "-db", "/tmp/flag.db", "-restic", "/opt/restic", "-log-level", "warn"}, env)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.listen != "127.0.0.1:9001" || cfg.dbPath != "/tmp/flag.db" || cfg.resticPath != "/opt/restic" {
		t.Fatalf("flags must override env: %+v", cfg)
	}
	if cfg.logLevel != slog.LevelWarn {
		t.Fatalf("log level = %v, want warn", cfg.logLevel)
	}

	fromEnv, err := loadConfig(nil, env)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if fromEnv.listen != "127.0.0.1:9000" || fromEnv.logLevel != slog.LevelDebug {
		t.Fatalf("env config = %+v", fromEnv)
	}
}

func TestLoadConfigInvalid(t *testing.T) {
	tests := map[string][]string{
		"unknown flag":  {"-nope"},
		"blank listen":  {"-listen", ""},
		"blank db":      {"-db", " "},
		"blank restic":  {"-restic", ""},
		"bad log level": {"-log-level", "verbose"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(args, envMap(nil)); err == nil {
				t.Fatal("loadConfig() error = nil, want error")
			}
		})
	}
}

func TestNewMuxMountsRESTUnderRestOnly(t *testing.T) {
	var apiCalls, restCalls int
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "api:"+r.URL.Path)
	})
	restHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restCalls++
		if r.URL.Path != "/rest/prod/config" {
			t.Errorf("rest handler saw path %q, want the full mount path", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux := newMux(apiHandler, restHandler)

	for _, path := range []string{"/healthz", "/api/v1/version", "/"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "api:") {
			t.Fatalf("%s was not routed to the API: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/prod/config", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("rest route status = %d, want 204", rec.Code)
	}
	if apiCalls != 3 || restCalls != 1 {
		t.Fatalf("api/rest calls = %d/%d, want 3/1", apiCalls, restCalls)
	}
}

func TestNewHandlerServesControlPlaneAndREST(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte(strings.Repeat("k", secret.KeySize)))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator:  adapter,
		Repositories:   adapter,
		HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("restserver.New() error = %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// The API is built with a stub runner: this test only checks the wiring.
	apiServer, err := newAPIServerWithStub(st, bus, restHandler, logger)
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}
	mux := newMux(apiServer.Router(), restHandler)

	server := httptest.NewServer(mux)
	defer server.Close()

	cases := []struct {
		path   string
		status int
		header string
		value  string
	}{
		{path: "/healthz", status: http.StatusOK},
		{path: "/api/v1/version", status: http.StatusOK},
		{path: "/api/v1/repos", status: http.StatusOK},
		{path: "/rest/prod/config", status: http.StatusUnauthorized, header: "WWW-Authenticate", value: `Basic realm="drey"`},
	}
	for _, tc := range cases {
		response, err := http.Get(server.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s error = %v", tc.path, err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("GET %s status = %d, want %d", tc.path, response.StatusCode, tc.status)
		}
		if tc.header != "" && response.Header.Get(tc.header) != tc.value {
			t.Fatalf("GET %s header %s = %q, want %q", tc.path, tc.header, response.Header.Get(tc.header), tc.value)
		}
	}
	_ = runner
}

func TestRunRequiresMasterKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := run(ctx, []string{"-listen", "127.0.0.1:0", "-db", filepath.Join(t.TempDir(), "drey.db")}, envMap(nil))
	if err == nil {
		t.Fatal("run() error = nil, want a master key error")
	}
	if !strings.Contains(err.Error(), secret.EnvMasterKey) {
		t.Fatalf("error = %v, want it to name %s", err, secret.EnvMasterKey)
	}
}

func TestRunShutsDownGracefully(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	// Let the server open the store, recover runs and start listening, then ask
	// for a graceful shutdown.
	time.AfterFunc(500*time.Millisecond, cancel)

	env := envMap(map[string]string{
		secret.EnvMasterKey: testMasterKeyHex(),
		"DREY_LISTEN":       "127.0.0.1:0",
		"DREY_DB_PATH":      filepath.Join(t.TempDir(), "drey.db"),
		"DREY_LOG_LEVEL":    "error",
	})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, nil, env)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run() did not shut down gracefully")
	}
}

func TestNewHandlerProtectsAPIPrefixWithAdminToken(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte(strings.Repeat("t", secret.KeySize)))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	bus := core.NewEventBus()
	defer bus.Close()
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus})
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator:  adapter,
		Repositories:   adapter,
		HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("restserver.New() error = %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const adminToken = "cmd-server-admin-token-0123456789"

	handler, _, err := newHandler(st, runner, bus, restHandler, adminToken, logger)
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	do := func(path, token string) int {
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest(%s): %v", path, err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		response.Body.Close()
		return response.StatusCode
	}

	if got := do("/api/v1/version", ""); got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API status = %d, want 401", got)
	}
	if got := do("/api/v1/version", adminToken); got != http.StatusOK {
		t.Fatalf("authenticated API status = %d, want 200", got)
	}
	if got := do("/healthz", ""); got != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200 (health stays unauthenticated)", got)
	}
	// The restic REST backend keeps its own RepoToken Basic Auth.
	if got := do("/rest/example/config", adminToken); got != http.StatusUnauthorized {
		t.Fatalf("rest status = %d, want 401 (rest auth is independent)", got)
	}
}
