package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/secret"
)

func TestLoadConfigLogLevelAndFormat(t *testing.T) {
	t.Parallel()
	cases := map[string]slog.Level{
		"trace":   logging.LevelTrace,
		" TRACE ": logging.LevelTrace,
		"verb":    logging.LevelTrace,
		" Verb ":  logging.LevelTrace,
		"debug":   slog.LevelDebug,
		"info":    slog.LevelInfo,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
	}
	for raw, want := range cases {
		cfg, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_LOG_LEVEL": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(DREY_LOG_LEVEL=%q) error = %v", raw, err)
		}
		if cfg.logLevel != want {
			t.Fatalf("DREY_LOG_LEVEL=%q got %v, want %v", raw, cfg.logLevel, want)
		}
	}

	formatCases := map[string]logging.Format{
		"":       logging.FormatText,
		"text":   logging.FormatText,
		" TEXT ": logging.FormatText,
		"json":   logging.FormatJSON,
		" Json ": logging.FormatJSON,
	}
	for raw, want := range formatCases {
		cfg, err := loadConfigArgs(nil, envMap(map[string]string{"DREY_LOG_FORMAT": raw}))
		if err != nil {
			t.Fatalf("loadConfigArgs(DREY_LOG_FORMAT=%q) error = %v", raw, err)
		}
		if cfg.logFormat != want {
			t.Fatalf("DREY_LOG_FORMAT=%q got %q, want %q", raw, cfg.logFormat, want)
		}
	}

	// Flags override environment.
	cfg, err := loadConfigArgs([]string{"--log-level", "verb", "--log-format", "json"}, envMap(map[string]string{
		"DREY_LOG_LEVEL":  "error",
		"DREY_LOG_FORMAT": "text",
	}))
	if err != nil {
		t.Fatalf("loadConfigArgs(flags) error = %v", err)
	}
	if cfg.logLevel != logging.LevelTrace || cfg.logFormat != logging.FormatJSON {
		t.Fatalf("flag override got level=%v format=%q, want trace/json", cfg.logLevel, cfg.logFormat)
	}

	// Invalid values fail startup safely.
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"invalid level env", map[string]string{"DREY_LOG_LEVEL": "verbose"}, nil},
		{"invalid level flag", nil, []string{"--log-level", "loud"}},
		{"invalid format env", map[string]string{"DREY_LOG_FORMAT": "yaml"}, nil},
		{"invalid format flag", nil, []string{"--log-format", "xml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadConfigArgs(tc.args, envMap(tc.env)); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		})
	}
}

func TestMuxAccessLogLevelsAndJSONFormat(t *testing.T) {
	t.Parallel()

	runScenario := func(level slog.Level) []map[string]any {
		var buf bytes.Buffer
		logger := logging.NewLogger(&buf, level, logging.FormatJSON)
		mw := api.NewAccessLogMiddleware(logger)

		apiHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/unauth":
				w.WriteHeader(http.StatusUnauthorized)
			case "/api/v1/forbidden":
				w.WriteHeader(http.StatusForbidden)
			case "/api/v1/limited":
				w.WriteHeader(http.StatusTooManyRequests)
			case "/api/v1/boom":
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		restHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		spaHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		mux := newMux(apiHandler, restHandler, spaHandler)

		paths := []string{
			"/healthz",
			"/",
			"/_app/immutable/entry.js",
			"/api/v1/state",
			"/rest/prod/config",
			"/hooks/github/sync/demo",
			"/api/v1/unauth",
			"/api/v1/forbidden",
			"/api/v1/limited",
			"/api/v1/boom",
		}
		for _, p := range paths {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		}
		var entries []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("invalid JSON line %q: %v", line, err)
			}
			entries = append(entries, entry)
		}
		return entries
	}

	// INFO: zero 2xx/3xx HTTP request logs and zero /healthz/static logs.
	infoEntries := runScenario(slog.LevelInfo)
	if len(infoEntries) != 4 {
		t.Fatalf("INFO emitted %d entries, want 4 (401/403/429/500): %+v", len(infoEntries), infoEntries)
	}
	for _, e := range infoEntries {
		path := e["path"].(string)
		lvl := e["level"].(string)
		switch path {
		case "/api/v1/unauth", "/api/v1/forbidden", "/api/v1/limited":
			if lvl != "WARN" {
				t.Fatalf("path %s level = %s, want WARN", path, lvl)
			}
		case "/api/v1/boom":
			if lvl != "ERROR" {
				t.Fatalf("path %s level = %s, want ERROR", path, lvl)
			}
		default:
			t.Fatalf("unexpected INFO access log entry: %+v", e)
		}
	}

	// DEBUG: adds /api/v1/state, /rest/prod/config, /hooks/github/sync/demo; still excludes /healthz and static.
	debugEntries := runScenario(slog.LevelDebug)
	debugPaths := make(map[string]string, len(debugEntries))
	for _, e := range debugEntries {
		debugPaths[e["path"].(string)] = e["level"].(string)
	}
	for _, wantDebug := range []string{"/api/v1/state", "/rest/prod/config", "/hooks/github/sync/demo"} {
		if debugPaths[wantDebug] != "DEBUG" {
			t.Fatalf("DEBUG level missing/wrong for %s: %+v", wantDebug, debugPaths)
		}
	}
	for _, wantHidden := range []string{"/healthz", "/", "/_app/immutable/entry.js"} {
		if _, exists := debugPaths[wantHidden]; exists {
			t.Fatalf("DEBUG unexpectedly logged %s: %+v", wantHidden, debugPaths)
		}
	}

	// TRACE: includes /healthz and static assets as TRACE.
	traceEntries := runScenario(logging.LevelTrace)
	tracePaths := make(map[string]string, len(traceEntries))
	for _, e := range traceEntries {
		tracePaths[e["path"].(string)] = e["level"].(string)
	}
	for _, wantTrace := range []string{"/healthz", "/", "/_app/immutable/entry.js"} {
		if tracePaths[wantTrace] != "TRACE" {
			t.Fatalf("TRACE level missing/wrong for %s: %+v", wantTrace, tracePaths)
		}
	}
}

func TestRunServerRejectsInvalidLogFormatWithoutLeakingMasterKey(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	key := testMasterKeyHex()
	_, err := loadConfigArgs(nil, envMap(map[string]string{
		secret.EnvEncryptionKey: key,
		"DREY_DATA_DIR":         filepath.Join(root, "data"),
		"DREY_LISTEN_ADDR":      "127.0.0.1:0",
		"DREY_LOG_FORMAT":       "invalid-format",
	}))
	if err == nil || !strings.Contains(err.Error(), "log format") {
		t.Fatalf("loadConfigArgs(invalid format) error = %v, want log format error", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("error leaked master key")
	}
}

// Not parallel: redirects process os.Stderr to capture runServer startup logs.
func TestRunServerLogsKeyMetadataWithoutPlaintext(t *testing.T) {
	captureRunLogs := func(dataDir string) string {
		t.Helper()
		origStderr := os.Stderr
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = w
		var buf bytes.Buffer
		readDone := make(chan struct{})
		go func() {
			defer close(readDone)
			_, _ = io.Copy(&buf, r)
		}()

		ctx, cancel := context.WithCancel(context.Background())
		addrCh := make(chan string, 1)
		done := make(chan error, 1)
		env := envMap(map[string]string{
			"DREY_DATA_DIR":    dataDir,
			"DREY_LISTEN_ADDR": "127.0.0.1:0",
			"DREY_LOG_LEVEL":   "info",
			"DREY_LOG_FORMAT":  "json",
		})
		cfg, cfgErr := loadConfigArgs(nil, env)
		if cfgErr != nil {
			cancel()
			_ = w.Close()
			os.Stderr = origStderr
			<-readDone
			_ = r.Close()
			t.Fatalf("loadConfigArgs() error = %v", cfgErr)
		}
		go func() {
			done <- runServer(ctx, cfg, appEnv{name: "drey-server", getenv: env, onListen: func(addr string) { addrCh <- addr }})
		}()
		select {
		case <-addrCh:
		case runErr := <-done:
			cancel()
			_ = w.Close()
			os.Stderr = origStderr
			<-readDone
			_ = r.Close()
			t.Fatalf("runServer() exited early: %v", runErr)
		case <-time.After(15 * time.Second):
			cancel()
			_ = w.Close()
			os.Stderr = origStderr
			<-readDone
			_ = r.Close()
			t.Fatal("timed out waiting for runServer to listen")
		}
		cancel()
		if runErr := <-done; runErr != nil {
			_ = w.Close()
			os.Stderr = origStderr
			<-readDone
			_ = r.Close()
			t.Fatalf("runServer() shutdown error = %v", runErr)
		}
		_ = w.Close()
		os.Stderr = origStderr
		<-readDone
		_ = r.Close()
		return buf.String()
	}

	dataDir := filepath.Join(t.TempDir(), "drey-data")
	keyPath := filepath.Join(dataDir, secret.DefaultKeyFileName)

	// 1. Fresh start auto-generates encryption.key and logs only metadata.
	firstLogs := captureRunLogs(dataDir)
	rawKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile(encryption.key) error = %v", err)
	}
	keyHex := strings.TrimSpace(string(rawKey))
	if strings.Contains(firstLogs, keyHex) {
		t.Fatal("first-start logs leaked plaintext encryption key")
	}
	if !strings.Contains(firstLogs, `"key_source":"auto_generated"`) ||
		!strings.Contains(firstLogs, `"key_path":`) ||
		!strings.Contains(firstLogs, `"key_fingerprint":"`) {
		t.Fatalf("first-start logs missing expected key metadata:\n%s", firstLogs)
	}

	// 2. Permissive 0644 key file emits WARN without blocking and reuses key.
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	secondLogs := captureRunLogs(dataDir)
	if strings.Contains(secondLogs, keyHex) {
		t.Fatal("restart logs leaked plaintext encryption key")
	}
	if !strings.Contains(secondLogs, `"level":"WARN"`) || !strings.Contains(secondLogs, "0600") {
		t.Fatalf("expected permissive mode WARN in restart logs:\n%s", secondLogs)
	}
	if !strings.Contains(secondLogs, `"key_source":"data_dir_file"`) {
		t.Fatalf("restart logs missing key_source=data_dir_file:\n%s", secondLogs)
	}
}
