package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/assets"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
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

func (stubRestic) Check(context.Context, core.Repository, core.CheckOptions) (*core.CheckResult, error) {
	return &core.CheckResult{}, nil
}

func (stubRestic) Copy(context.Context, core.CopyOptions) (*core.CopyResult, error) {
	return &core.CopyResult{}, nil
}

func (stubRestic) KeyPasswd(context.Context, core.Repository, core.KeyPasswdOptions) (*core.KeyPasswdResult, error) {
	return &core.KeyPasswdResult{}, nil
}

func TestLoadConfigDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := loadConfigArgs(nil, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	if cfg.listenAddr != defaultListenAddr || cfg.resticPath != defaultResticPath {
		t.Fatalf("defaults = %+v", cfg)
	}
	wantDB := filepath.Join(defaultDataDir, "data", "drey.db")
	if cfg.dataDir != defaultDataDir || cfg.dbPath != wantDB {
		t.Fatalf("data defaults = dir %q db %q, want %q/%q", cfg.dataDir, cfg.dbPath, defaultDataDir, wantDB)
	}
	if cfg.repoDir != filepath.Join(defaultDataDir, "restic-repos") ||
		cfg.gitopsDir != filepath.Join(defaultDataDir, "gitops") {
		t.Fatalf("reserved dirs = %q/%q", cfg.repoDir, cfg.gitopsDir)
	}
	if cfg.logLevel != slog.LevelInfo || cfg.shutdownTimeout <= 0 {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadConfigDataDirResolution(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "drey-data")
	cfg, err := loadConfigArgs([]string{"--data-dir", dataDir}, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	if cfg.dataDir != dataDir {
		t.Fatalf("dataDir = %q, want %q", cfg.dataDir, dataDir)
	}
	if want := filepath.Join(dataDir, "data", "drey.db"); cfg.dbPath != want {
		t.Fatalf("dbPath = %q, want %q", cfg.dbPath, want)
	}
	if want := filepath.Join(dataDir, "restic-repos"); cfg.repoDir != want {
		t.Fatalf("repoDir = %q, want %q", cfg.repoDir, want)
	}
	if want := filepath.Join(dataDir, "gitops"); cfg.gitopsDir != want {
		t.Fatalf("gitopsDir = %q, want %q", cfg.gitopsDir, want)
	}

	envCfg, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_DATA_DIR": dataDir}))
	if err != nil {
		t.Fatalf("loadConfigArgs(env data dir) error = %v", err)
	}
	if envCfg.dataDir != dataDir || envCfg.dbPath != filepath.Join(dataDir, "data", "drey.db") {
		t.Fatalf("env data dir config = %+v", envCfg)
	}

	explicitDB := filepath.Join(t.TempDir(), "explicit.db")
	explicit, err := loadConfigArgs([]string{"--data-dir", dataDir, "--db", explicitDB}, envMap(nil))
	if err != nil {
		t.Fatalf("loadConfigArgs(explicit db) error = %v", err)
	}
	if explicit.dbPath != explicitDB || explicit.dataDir != dataDir {
		t.Fatalf("explicit db config = %+v", explicit)
	}

	relDB, err := loadConfigArgs([]string{"--data-dir", dataDir}, envMap(map[string]string{"DREY_DB_PATH": "prod.db"}))
	if err != nil {
		t.Fatalf("loadConfigArgs(relative db) error = %v", err)
	}
	if want := filepath.Join(dataDir, "prod.db"); relDB.dbPath != want {
		t.Fatalf("relative dbPath = %q, want %q", relDB.dbPath, want)
	}

	envAbsDB, err := loadConfigArgs([]string{"--data-dir", dataDir}, envMap(map[string]string{"DREY_DB_PATH": explicitDB}))
	if err != nil {
		t.Fatalf("loadConfigArgs(env explicit db) error = %v", err)
	}
	if envAbsDB.dbPath != explicitDB {
		t.Fatalf("env explicit dbPath = %q, want %q", envAbsDB.dbPath, explicitDB)
	}
}

func TestEnsureDBDirCreatesParent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "data", "drey.db")
	if err := ensureDBDir(path); err != nil {
		t.Fatalf("ensureDBDir() error = %v", err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		t.Fatalf("database parent was not created: %v", err)
	}
	if err := ensureDBDir(":memory:"); err != nil {
		t.Fatalf("ensureDBDir(:memory:) error = %v", err)
	}
}

func assertDirCreatedWithMode(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", path)
	}
	perm := info.Mode().Perm()
	// 0750 masked by the process umask: no bits outside 0750 and owner rwx set.
	if perm&^os.FileMode(0o750) != 0 || perm&0o700 != 0o700 {
		t.Fatalf("%s mode = %04o, want 0750 within umask", path, perm)
	}
}

func TestEnsureDataDirsCreatesReservedDirectories(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "drey-data")
	cfg := config{
		dataDir:   dataDir,
		repoDir:   filepath.Join(dataDir, "restic-repos"),
		gitopsDir: filepath.Join(dataDir, "gitops"),
	}
	if err := ensureDataDirs(cfg); err != nil {
		t.Fatalf("ensureDataDirs() error = %v", err)
	}
	for _, path := range []string{
		filepath.Join(dataDir, "data"),
		cfg.repoDir,
		cfg.gitopsDir,
	} {
		assertDirCreatedWithMode(t, path)
	}
}

func TestRunServerCreatesDataDirectories(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	dataDir := filepath.Join(root, "drey-data")
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	env := envMap(map[string]string{
		secret.EnvEncryptionKey: testMasterKeyHex(),
		"DREY_DATA_DIR":         dataDir,
		"DREY_DB_PATH":          filepath.Join(root, "custom", "drey.db"),
		"DREY_LISTEN_ADDR":      "127.0.0.1:0",
		"DREY_LOG_LEVEL":        "error",
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	go func() {
		done <- runServer(ctx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
	}()
	select {
	case <-addrCh:
	case err := <-done:
		t.Fatalf("runServer() exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for server to listen")
	}
	for _, path := range []string{
		filepath.Join(dataDir, "data"),
		filepath.Join(dataDir, "restic-repos"),
		filepath.Join(dataDir, "gitops"),
	} {
		assertDirCreatedWithMode(t, path)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer() shutdown error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServer() did not shut down gracefully")
	}
}

func TestLoadConfigEnvAndFlags(t *testing.T) {
	t.Parallel()
	env := envMap(map[string]string{
		"DREY_LISTEN_ADDR": "127.0.0.1:9000",
		"DREY_DB_PATH":     "/var/lib/drey/env.db",
		"DREY_RESTIC_PATH": "/usr/bin/restic",
		"DREY_LOG_LEVEL":   "debug",
	})
	cfg, err := loadConfigArgs([]string{"--listen-addr", "127.0.0.1:9001", "--db", "/tmp/flag.db", "--restic", "/opt/restic", "--log-level", "warn"}, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	if cfg.listenAddr != "127.0.0.1:9001" || cfg.dbPath != "/tmp/flag.db" || cfg.resticPath != "/opt/restic" {
		t.Fatalf("flags must override env: %+v", cfg)
	}
	if cfg.logLevel != slog.LevelWarn {
		t.Fatalf("log level = %v, want warn", cfg.logLevel)
	}

	fromEnv, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	if fromEnv.listenAddr != "127.0.0.1:9000" || fromEnv.logLevel != slog.LevelDebug {
		t.Fatalf("env config = %+v", fromEnv)
	}
}

func TestLoadConfigInvalid(t *testing.T) {
	t.Parallel()
	tests := map[string][]string{
		"unknown flag":  {"--nope"},
		"blank listen":  {"--listen-addr", ""},
		"blank db":      {"--db", " "},
		"blank restic":  {"--restic", ""},
		"bad log level": {"--log-level", "verbose"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfigArgs(args, envMap(nil)); err == nil {
				t.Fatal("loadConfigArgs() error = nil, want error")
			}
		})
	}
}

func TestNewMuxMountsRESTAPIAndSPASeparately(t *testing.T) {
	t.Parallel()
	var apiCalls, restCalls, spaCalls int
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
	spaHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spaCalls++
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "spa:"+r.URL.Path)
	})
	mux := newMux(apiHandler, restHandler, spaHandler)

	for _, path := range []string{"/healthz", "/api/v1/version", "/openapi.json", "/docs", "/schemas/example", "/hooks/github/sync/demo"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "api:") {
			t.Fatalf("%s was not routed to the API: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/", "/repositories", "/runs", "/hooks", "/hooks/"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "spa:") {
			t.Fatalf("%s was not routed to the SPA: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/hooks/github/sync/test", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "api:") {
		t.Fatalf("webhook POST was not routed to the API: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/prod/config", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("rest route status = %d, want 204", rec.Code)
	}
	if apiCalls != 7 || restCalls != 1 || spaCalls != 5 {
		t.Fatalf("api/rest/spa calls = %d/%d/%d, want 7/1/5", apiCalls, restCalls, spaCalls)
	}
}

func TestNewHandlerServesControlPlaneAndREST(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	key, err := secret.NewKey([]byte(strings.Repeat("k", secret.KeySize)))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st := storetest.OpenContext(t, ctx, store.WithSecretKey(key))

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
	spaHandler := assets.NewHandler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<!doctype html><html><body>spa</body></html>")},
	})
	mux := newMux(apiServer.Router(), restHandler, spaHandler)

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
		{path: "/api/v1/nonexistent", status: http.StatusNotFound},
		{path: "/rest/prod/config", status: http.StatusUnauthorized, header: "WWW-Authenticate", value: `Basic realm="drey"`},
		{path: "/rest/nonexistent", status: http.StatusUnauthorized},
		{path: "/", status: http.StatusOK},
		{path: "/repositories", status: http.StatusOK},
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

	missingAPI, err := http.Get(server.URL + "/api/v1/nonexistent")
	if err != nil {
		t.Fatalf("GET missing API route: %v", err)
	}
	defer missingAPI.Body.Close()
	missingAPIBody, _ := io.ReadAll(missingAPI.Body)
	if strings.Contains(string(missingAPIBody), "spa") {
		t.Fatalf("unknown API route fell back to the SPA: %q", missingAPIBody)
	}

	for _, path := range []string{"/", "/repositories", "/hooks", "/hooks/"} {
		response, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "spa") {
			t.Fatalf("GET %s = %d %q, want the SPA index", path, response.StatusCode, body)
		}
	}
	webhookResp, err := http.Post(server.URL+"/hooks/github/sync/test", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /hooks/github/sync/test: %v", err)
	}
	webhookBody, _ := io.ReadAll(webhookResp.Body)
	webhookResp.Body.Close()
	if webhookResp.StatusCode != http.StatusNotFound || strings.Contains(string(webhookBody), "spa") {
		t.Fatalf("POST /hooks/github/sync/test = %d %q, want API 404 (not SPA)", webhookResp.StatusCode, webhookBody)
	}
	_ = runner
}

func TestRunAutoGeneratesEncryptionKeyOnBrandNewDB(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	root := t.TempDir()
	dataDir := filepath.Join(root, "drey-data")
	dbPath := filepath.Join(dataDir, "data", "drey.db")
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	env := envMap(map[string]string{
		"DREY_LISTEN_ADDR": "127.0.0.1:0",
		"DREY_DATA_DIR":    dataDir,
		"DREY_LOG_LEVEL":   "error",
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	go func() {
		done <- runServer(ctx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
	}()
	select {
	case <-addrCh:
	case err := <-done:
		t.Fatalf("runServer() exited early: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for server to listen")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer() shutdown error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for shutdown")
	}

	keyPath := filepath.Join(dataDir, secret.DefaultKeyFileName)
	raw1, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("expected generated encryption.key: %v", err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("encryption.key perm = %04o, want 0600", perm)
	}
	if len(raw1) != 65 || raw1[64] != '\n' {
		t.Fatalf("encryption.key length = %d, want 65 (64 hex + newline)", len(raw1))
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected database to exist at %s: %v", dbPath, err)
	}

	// Second start reuses the exact same encryption.key without rewriting it.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	addrCh2 := make(chan string, 1)
	done2 := make(chan error, 1)
	go func() {
		done2 <- runServer(ctx2, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh2 <- addr }})
	}()
	select {
	case <-addrCh2:
	case err := <-done2:
		t.Fatalf("second runServer() exited early: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for second server start")
	}
	cancel2()
	<-done2

	raw2, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw2) != string(raw1) {
		t.Fatal("second start changed encryption.key")
	}
}

func TestRunRejectsExistingDBWithoutEncryptionKey(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dataDir := filepath.Join(root, "drey-data")
	dbPath := filepath.Join(root, "existing.db")
	if err := os.WriteFile(dbPath, []byte("existing-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runTestCmd(context.Background(), []string{"server", "--listen-addr", "127.0.0.1:0", "--data-dir", dataDir, "--db", dbPath}, envMap(nil), strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("server error = nil, want existing DB missing key error")
	}
	if !strings.Contains(err.Error(), secret.EnvEncryptionKey) || !strings.Contains(err.Error(), secret.DefaultKeyFileName) {
		t.Fatalf("error = %v, want it to mention %s and %s", err, secret.EnvEncryptionKey, secret.DefaultKeyFileName)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, secret.DefaultKeyFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("encryption.key must not be created for existing DB, stat err = %v", statErr)
	}
}

func TestRunRejectsPlaceholderEncryptionKey(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "drey-data")
	const placeholder = "CHANGE_ME"
	err := runTestCmd(context.Background(), []string{"server", "--listen-addr", "127.0.0.1:0", "--data-dir", dataDir}, envMap(map[string]string{
		secret.EnvEncryptionKey: placeholder,
	}), strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("server error = nil, want placeholder key rejection")
	}
	if !strings.Contains(err.Error(), secret.EnvEncryptionKey) {
		t.Fatalf("error = %v, want it to name %s", err, secret.EnvEncryptionKey)
	}
	if strings.Contains(err.Error(), placeholder) {
		t.Fatalf("error leaked raw placeholder value: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, secret.DefaultKeyFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("encryption.key must not be created when env key is invalid, stat err = %v", statErr)
	}
}

func TestRunShutsDownGracefully(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	env := envMap(map[string]string{
		secret.EnvEncryptionKey: testMasterKeyHex(),
		"DREY_LISTEN_ADDR":      "127.0.0.1:0",
		"DREY_DATA_DIR":         t.TempDir(),
		"DREY_DB_PATH":          filepath.Join(t.TempDir(), "drey.db"),
		"DREY_LOG_LEVEL":        "error",
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- runServer(ctx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
	}()

	// Bind :0 and receive the actual listener address via onListen so we never
	// reserve-and-release a port that another parallel test can steal before
	// runServer finishes migrating and binds.
	var addr string
	select {
	case addr = <-addrCh:
	case err := <-done:
		t.Fatalf("runServer() exited before listening: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("runServer() did not listen within 15s")
	}

	healthClient := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(15 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("runServer() exited before becoming healthy: %v", err)
		default:
		}
		resp, err := healthClient.Get("http://" + addr + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				healthy = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !healthy {
		t.Fatal("runServer() did not become healthy within 15s")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer() error = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("runServer() did not shut down gracefully")
	}
}

func TestNewHandlerProtectsAPIPrefixWithOwnerAuth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	key, err := secret.NewKey([]byte(strings.Repeat("t", secret.KeySize)))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st := storetest.OpenContext(t, ctx, store.WithSecretKey(key))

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

	handler, _, err := newHandler(st, runner, bus, restHandler, "", logger)
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	authedClient := &http.Client{Jar: jar}
	setupReq, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/auth/setup",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	if err != nil {
		t.Fatalf("NewRequest(setup): %v", err)
	}
	setupReq.Header.Set("Content-Type", "application/json")
	setupResp, err := authedClient.Do(setupReq)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/setup: %v", err)
	}
	setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusOK {
		t.Fatalf("setup status = %d, want 200", setupResp.StatusCode)
	}

	do := func(client *http.Client, path string) int {
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest(%s): %v", path, err)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		response.Body.Close()
		return response.StatusCode
	}

	if got := do(http.DefaultClient, "/api/v1/version"); got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API status = %d, want 401", got)
	}
	if got := do(authedClient, "/api/v1/version"); got != http.StatusOK {
		t.Fatalf("authenticated API status = %d, want 200", got)
	}
	if got := do(http.DefaultClient, "/healthz"); got != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200 (health stays unauthenticated)", got)
	}
	// The restic REST backend keeps its own RepoToken Basic Auth.
	if got := do(authedClient, "/rest/example/config"); got != http.StatusUnauthorized {
		t.Fatalf("rest status = %d, want 401 (rest auth is independent)", got)
	}
}

func TestRunStartupRecoveryExposedInState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "drey.db")
	keyBytes, err := hex.DecodeString(testMasterKeyHex())
	if err != nil {
		t.Fatalf("DecodeString() error = %v", err)
	}
	key, err := secret.NewKey(keyBytes)
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}

	const repoPassword = "boot-recovery-secret-pw"
	st, err := store.Open(ctx, dbPath, store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:     "boot-repo",
		Type:     store.RepoTypeLocal,
		Location: filepath.Join(t.TempDir(), "restic-repo"),
		Origin:   store.RepoOriginAttach,
		Password: []byte(repoPassword),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	backup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name:    "boot-backup",
		RepoID:  repo.ID,
		Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}

	base := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	stale1, err := st.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: base,
	})
	if err != nil {
		t.Fatalf("CreateRun(stale1) error = %v", err)
	}
	stale2, err := st.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, Operation: "check", StartedAt: base.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun(stale2) error = %v", err)
	}
	completed, err := st.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: base.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun(completed) error = %v", err)
	}
	if _, err := st.FinishRun(ctx, completed.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun(completed) error = %v", err)
	}
	failed, err := st.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, Operation: "backup", StartedAt: base.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateRun(failed) error = %v", err)
	}
	if _, err := st.FinishRun(ctx, failed.ID, store.FinishRunParams{Status: store.RunStatusFailed, ErrorMsg: "disk full"}); err != nil {
		t.Fatalf("FinishRun(failed) error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("st.Close() error = %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	dataDir := t.TempDir()
	addrCh := make(chan string, 1)
	done := make(chan error, 1)
	env := envMap(map[string]string{
		secret.EnvEncryptionKey: testMasterKeyHex(),
		"DREY_LISTEN_ADDR":      "127.0.0.1:0",
		"DREY_DATA_DIR":         dataDir,
		"DREY_DB_PATH":          dbPath,
		"DREY_RESTIC_PATH":      "/nonexistent/restic-must-not-run",
		"DREY_LOG_LEVEL":        "error",
	})
	cfg, err := loadConfigArgs(nil, env)
	if err != nil {
		t.Fatalf("loadConfigArgs() error = %v", err)
	}
	go func() {
		done <- runServer(runCtx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
	}()

	var addr string
	select {
	case addr = <-addrCh:
	case err := <-done:
		t.Fatalf("runServer() exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for server to listen")
	}

	baseURL := "http://" + addr

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New() error = %v", err)
	}
	authedClient := &http.Client{Jar: jar}
	setupReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/auth/setup",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	if err != nil {
		t.Fatalf("NewRequest(setup) error = %v", err)
	}
	setupReq.Header.Set("Content-Type", "application/json")
	setupResp, err := authedClient.Do(setupReq)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/setup error = %v", err)
	}
	setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusOK {
		t.Fatalf("setup status = %d, want 200", setupResp.StatusCode)
	}
	var sessionToken string
	for _, cookie := range jar.Cookies(setupReq.URL) {
		if cookie.Name == api.SessionCookieName {
			sessionToken = cookie.Value
		}
	}
	if sessionToken == "" {
		t.Fatal("owner setup did not store a session cookie")
	}

	// Unauthenticated request to /api/v1/state must be rejected.
	unauthedResp, err := http.Get(baseURL + "/api/v1/state")
	if err != nil {
		t.Fatalf("unauthenticated GET /api/v1/state error = %v", err)
	}
	unauthedResp.Body.Close()
	if unauthedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthedResp.StatusCode)
	}

	// Authenticated request must return recovered state with masked secrets.
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/v1/state", nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	resp, err := authedClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/state error = %v", err)
	}
	rawBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/state status = %d, want 200: %s", resp.StatusCode, string(rawBytes))
	}

	raw := string(rawBytes)
	if strings.Contains(raw, repoPassword) || strings.Contains(raw, sessionToken) {
		t.Fatalf("state response leaked a secret")
	}

	var state struct {
		DefaultRepoDir string `json:"default_repo_dir"`
		Repositories   []struct {
			ID       string `json:"id"`
			Password string `json:"password"`
		} `json:"repositories"`
		Backups []struct {
			ID string `json:"id"`
		} `json:"backups"`
		RecentRuns []struct {
			ID         string     `json:"id"`
			Status     string     `json:"status"`
			Error      string     `json:"error"`
			FinishedAt *time.Time `json:"finished_at"`
			Cancelable bool       `json:"cancelable"`
		} `json:"recent_runs"`
		Counts struct {
			Repos       int `json:"repos"`
			Backups     int `json:"backups"`
			Runs        int `json:"runs"`
			Running     int `json:"running"`
			Interrupted int `json:"interrupted"`
			Failed      int `json:"failed"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(rawBytes, &state); err != nil {
		t.Fatalf("Unmarshal(state) error = %v", err)
	}

	if want := filepath.Join(dataDir, "restic-repos"); state.DefaultRepoDir != want {
		t.Fatalf("default_repo_dir = %q, want %q", state.DefaultRepoDir, want)
	}
	if len(state.Repositories) != 1 || state.Repositories[0].Password != "***" {
		t.Fatalf("repositories = %+v, want 1 repo with masked password", state.Repositories)
	}
	if len(state.Backups) != 1 || state.Backups[0].ID != backup.ID {
		t.Fatalf("backups = %+v, want backup %q", state.Backups, backup.ID)
	}
	if state.Counts.Repos != 1 || state.Counts.Backups != 1 || state.Counts.Runs != 4 ||
		state.Counts.Running != 0 || state.Counts.Interrupted != 2 || state.Counts.Failed != 1 {
		t.Fatalf("counts = %+v", state.Counts)
	}
	if len(state.RecentRuns) != 4 {
		t.Fatalf("recent_runs len = %d, want 4", len(state.RecentRuns))
	}

	byID := make(map[string]struct {
		Status     string
		Error      string
		FinishedAt *time.Time
		Cancelable bool
	}, len(state.RecentRuns))
	for _, r := range state.RecentRuns {
		byID[r.ID] = struct {
			Status     string
			Error      string
			FinishedAt *time.Time
			Cancelable bool
		}{r.Status, r.Error, r.FinishedAt, r.Cancelable}
	}

	for _, id := range []string{stale1.ID, stale2.ID} {
		got, ok := byID[id]
		if !ok {
			t.Fatalf("missing stale run %q in recent_runs", id)
		}
		if got.Status != string(store.RunStatusInterrupted) || got.Error == "" || got.FinishedAt == nil || got.Cancelable {
			t.Fatalf("stale run %q = %+v, want interrupted with error, finished_at, cancelable=false", id, got)
		}
	}
	if got := byID[completed.ID]; got.Status != string(store.RunStatusCompleted) {
		t.Fatalf("completed run status = %q, want completed", got.Status)
	}
	if got := byID[failed.ID]; got.Status != string(store.RunStatusFailed) {
		t.Fatalf("failed run status = %q, want failed", got.Status)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer() shutdown error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runServer() did not shut down gracefully")
	}
}
