package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLoadConfigLogLevel(t *testing.T) {
	baseEnv := map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_log_level_token",
	}

	cfg, err := loadConfig(nil, mapEnv(baseEnv))
	if err != nil {
		t.Fatalf("loadConfig(default log level) error = %v", err)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("default LogLevel = %v, want info", cfg.LogLevel)
	}
	if !strings.Contains(cfg.String(), "log_level:info") {
		t.Fatalf("config String missing log level: %s", cfg.String())
	}

	cases := map[string]slog.Level{
		"trace":   logging.LevelTrace,
		" TRACE ": logging.LevelTrace,
		"verb":    logging.LevelTrace,
		" Verb ":  logging.LevelTrace,
		"debug":   slog.LevelDebug,
		" DEBUG ": slog.LevelDebug,
		"Info":    slog.LevelInfo,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
		"ERROR":   slog.LevelError,
	}
	for raw, want := range cases {
		env := map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:8000",
			"DREY_AGENT_TOKEN": "drey_ag_log_level_token",
			"DREY_LOG_LEVEL":   raw,
		}
		cfg, err := loadConfig(nil, mapEnv(env))
		if err != nil {
			t.Fatalf("loadConfig(DREY_LOG_LEVEL=%q) error = %v", raw, err)
		}
		if cfg.LogLevel != want {
			t.Fatalf("DREY_LOG_LEVEL=%q LogLevel = %v, want %v", raw, cfg.LogLevel, want)
		}
	}

	// Flag overrides env.
	cfg, err = loadConfig([]string{"--log-level", "debug"}, mapEnv(map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_log_level_token",
		"DREY_LOG_LEVEL":   "error",
	}))
	if err != nil {
		t.Fatalf("loadConfig(--log-level) error = %v", err)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("flag LogLevel = %v, want debug", cfg.LogLevel)
	}

	// Log format env and flag override.
	if cfg.LogFormat != logging.FormatText {
		t.Fatalf("default LogFormat = %q, want text", cfg.LogFormat)
	}
	cfg, err = loadConfig(nil, mapEnv(map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_log_level_token",
		"DREY_LOG_FORMAT":  " JSON ",
	}))
	if err != nil {
		t.Fatalf("loadConfig(DREY_LOG_FORMAT=json) error = %v", err)
	}
	if cfg.LogFormat != logging.FormatJSON {
		t.Fatalf("LogFormat = %q, want json", cfg.LogFormat)
	}
	cfg, err = loadConfig([]string{"--log-format", "text"}, mapEnv(map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_log_level_token",
		"DREY_LOG_FORMAT":  "json",
	}))
	if err != nil {
		t.Fatalf("loadConfig(--log-format) error = %v", err)
	}
	if cfg.LogFormat != logging.FormatText {
		t.Fatalf("flag LogFormat = %q, want text", cfg.LogFormat)
	}
	_, err = loadConfig(nil, mapEnv(map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_secret_should_not_leak",
		"DREY_LOG_FORMAT":  "xml",
	}))
	if err == nil || !strings.Contains(err.Error(), "log format") || strings.Contains(err.Error(), "drey_ag_secret_should_not_leak") {
		t.Fatalf("invalid log format error = %v", err)
	}

	// Invalid level returns a clear error and never leaks the token.
	_, err = loadConfig(nil, mapEnv(map[string]string{
		"DREY_SERVER_URL":  "http://127.0.0.1:8000",
		"DREY_AGENT_TOKEN": "drey_ag_secret_should_not_leak",
		"DREY_LOG_LEVEL":   "verbose",
	}))
	if err == nil || !strings.Contains(err.Error(), "log level") || !strings.Contains(err.Error(), "verbose") {
		t.Fatalf("invalid log level error = %v, want clear log level error", err)
	}
	if strings.Contains(err.Error(), "drey_ag_secret_should_not_leak") {
		t.Fatalf("invalid log level error leaked token: %v", err)
	}
}

func TestRunRespectsDREYLogLevel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("error suppresses startup info", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(ctx, nil, mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:1",
			"DREY_AGENT_TOKEN": "drey_ag_error_level_token",
			"DREY_LOG_LEVEL":   "error",
			"RESTIC_BIN":       "restic",
		}), &stdout, &stderr)
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
		if strings.Contains(stderr.String(), "drey-agent starting") {
			t.Fatalf("error log level still emitted startup INFO log: %s", stderr.String())
		}
	})

	t.Run("debug includes info startup", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(ctx, nil, mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:1",
			"DREY_AGENT_TOKEN": "drey_ag_debug_level_token",
			"DREY_LOG_LEVEL":   "debug",
			"RESTIC_BIN":       "restic",
		}), &stdout, &stderr)
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
		if !strings.Contains(stderr.String(), "drey-agent starting") {
			t.Fatalf("debug log level missing startup log: %s", stderr.String())
		}
	})

	t.Run("invalid level rejects startup", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(ctx, nil, mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:1",
			"DREY_AGENT_TOKEN": "drey_ag_invalid_level_token",
			"DREY_LOG_LEVEL":   "loud",
			"RESTIC_BIN":       "restic",
		}), &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "log level") {
			t.Fatalf("run(invalid level) error = %v, want log level error", err)
		}
	})

	t.Run("json format emits structured startup line", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(ctx, nil, mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:1",
			"DREY_AGENT_TOKEN": "drey_ag_json_startup_secret",
			"DREY_LOG_LEVEL":   "verb",
			"DREY_LOG_FORMAT":  "json",
			"RESTIC_BIN":       "restic",
		}), &stdout, &stderr)
		if err != nil {
			t.Fatalf("run(json) error = %v", err)
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stderr.String())), &entry); err != nil {
			t.Fatalf("expected valid JSON startup log, got %q: %v", stderr.String(), err)
		}
		if entry["level"] != "INFO" || entry["msg"] != "drey-agent starting" {
			t.Fatalf("unexpected startup JSON record: %+v", entry)
		}
		if strings.Contains(stderr.String(), "drey_ag_json_startup_secret") {
			t.Fatalf("JSON startup log leaked token: %s", stderr.String())
		}
	})

	t.Run("invalid format rejects startup", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(ctx, nil, mapEnv(map[string]string{
			"DREY_SERVER_URL":  "http://127.0.0.1:1",
			"DREY_AGENT_TOKEN": "drey_ag_invalid_format_secret",
			"DREY_LOG_FORMAT":  "yaml",
			"RESTIC_BIN":       "restic",
		}), &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "log format") || strings.Contains(err.Error(), "drey_ag_invalid_format_secret") {
			t.Fatalf("run(invalid format) error = %v", err)
		}
	})
}

func TestAgentClientInjectsDebugLoggerIntoRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns helper process")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-restic.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '[]\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := config{
		ServerURL:  mustURL(t, "http://127.0.0.1:1"),
		Token:      "drey_ag_runner_logger_token",
		ResticPath: script,
		LogLevel:   slog.LevelDebug,
	}
	client := newAgentClient(cfg, logger, defaultAgentOptions())
	defer client.Close()

	_, err := client.runner.Snapshots(context.Background(), core.Repository{
		Location: filepath.Join(dir, "repo"),
		Password: "restic-runner-password",
	}, core.SnapshotsOptions{})
	if err != nil {
		t.Fatalf("runner.Snapshots() error = %v", err)
	}
	text := logs.String()
	for _, want := range []string{`"msg":"exec.start"`, `"msg":"exec.done"`, `"exit_code":0`} {
		if !strings.Contains(text, want) {
			t.Fatalf("runner debug logs missing %s:\n%s", want, text)
		}
	}
	for _, secret := range []string{"drey_ag_runner_logger_token", "restic-runner-password"} {
		if strings.Contains(text, secret) {
			t.Fatalf("runner debug logs leaked %q:\n%s", secret, text)
		}
	}
	// Ensure log lines are valid JSON.
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
	}
}
