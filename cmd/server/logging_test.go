package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
		cfg, err := loadConfig(nil, envMap(map[string]string{"DREY_LOG_LEVEL": raw}))
		if err != nil {
			t.Fatalf("loadConfig(DREY_LOG_LEVEL=%q) error = %v", raw, err)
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
		cfg, err := loadConfig(nil, envMap(map[string]string{"DREY_LOG_FORMAT": raw}))
		if err != nil {
			t.Fatalf("loadConfig(DREY_LOG_FORMAT=%q) error = %v", raw, err)
		}
		if cfg.logFormat != want {
			t.Fatalf("DREY_LOG_FORMAT=%q got %q, want %q", raw, cfg.logFormat, want)
		}
	}

	// Flags override environment.
	cfg, err := loadConfig([]string{"--log-level", "verb", "--log-format", "json"}, envMap(map[string]string{
		"DREY_LOG_LEVEL":  "error",
		"DREY_LOG_FORMAT": "text",
	}))
	if err != nil {
		t.Fatalf("loadConfig(flags) error = %v", err)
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
			if _, err := loadConfig(tc.args, envMap(tc.env)); err == nil {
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
	err := runServer(context.Background(), nil, envMap(map[string]string{
		secret.EnvMasterKey: key,
		"DREY_DATA_DIR":     filepath.Join(root, "data"),
		"DREY_LISTEN":       "127.0.0.1:0",
		"DREY_LOG_FORMAT":   "invalid-format",
	}), nil)
	if err == nil || !strings.Contains(err.Error(), "log format") {
		t.Fatalf("runServer(invalid format) error = %v, want log format error", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("error leaked master key")
	}
	_ = io.Discard
	_ = time.Second
}
