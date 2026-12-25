package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestParseLevel(t *testing.T) {
	t.Parallel()
	cases := map[string]slog.Level{
		"trace":     LevelTrace,
		" TRACE ":   LevelTrace,
		"verb":      LevelTrace,
		" Verb\t":   LevelTrace,
		"debug":     slog.LevelDebug,
		"DEBUG":     slog.LevelDebug,
		"info":      slog.LevelInfo,
		" Info ":    slog.LevelInfo,
		"warn":      slog.LevelWarn,
		"WARN":      slog.LevelWarn,
		"warning":   slog.LevelWarn,
		"error":     slog.LevelError,
		" Error\n":  slog.LevelError,
	}
	for raw, want := range cases {
		got, err := ParseLevel(raw)
		if err != nil {
			t.Fatalf("ParseLevel(%q) error = %v", raw, err)
		}
		if got != want {
			t.Fatalf("ParseLevel(%q) = %v, want %v", raw, got, want)
		}
	}

	for _, bad := range []string{"", "verbose", "loud", "notice", "fatal", "all"} {
		if _, err := ParseLevel(bad); err == nil {
			t.Fatalf("ParseLevel(%q) error = nil, want error", bad)
		}
	}
}

func TestLevelName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		level slog.Level
		want  string
	}{
		{LevelTrace - 1, "trace"},
		{LevelTrace, "trace"},
		{slog.LevelDebug, "debug"},
		{slog.LevelInfo, "info"},
		{slog.LevelWarn, "warn"},
		{slog.LevelError, "error"},
		{slog.LevelError + 4, "error"},
	}
	for _, tc := range cases {
		if got := LevelName(tc.level); got != tc.want {
			t.Fatalf("LevelName(%v) = %q, want %q", tc.level, got, tc.want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	t.Parallel()
	cases := map[string]Format{
		"":       FormatText,
		"   ":    FormatText,
		"text":   FormatText,
		" TEXT ": FormatText,
		"json":   FormatJSON,
		" JSON\n": FormatJSON,
	}
	for raw, want := range cases {
		got, err := ParseFormat(raw)
		if err != nil {
			t.Fatalf("ParseFormat(%q) error = %v", raw, err)
		}
		if got != want {
			t.Fatalf("ParseFormat(%q) = %q, want %q", raw, got, want)
		}
	}

	for _, bad := range []string{"yaml", "logfmt", "xml", "pretty"} {
		if _, err := ParseFormat(bad); err == nil {
			t.Fatalf("ParseFormat(%q) error = nil, want error", bad)
		}
	}
}

func TestNewLoggerFormatsAndTraceLabel(t *testing.T) {
	t.Parallel()

	var textBuf bytes.Buffer
	textLogger := NewLogger(&textBuf, LevelTrace, FormatText)
	Trace(context.Background(), textLogger, "heartbeat ping", "nonce", "n1")
	textLogger.Debug("api debug")
	textLogger.Info("lifecycle info")
	textOut := textBuf.String()
	for _, want := range []string{"level=TRACE", `msg="heartbeat ping"`, "level=DEBUG", "level=INFO"} {
		if !strings.Contains(textOut, want) {
			t.Fatalf("text output missing %q:\n%s", want, textOut)
		}
	}
	if strings.Contains(textOut, "DEBUG-4") {
		t.Fatalf("text output exposed raw DEBUG-4 label:\n%s", textOut)
	}

	var jsonBuf bytes.Buffer
	jsonLogger := NewLogger(&jsonBuf, LevelTrace, FormatJSON)
	Trace(context.Background(), jsonLogger, "sse event sent", "event_type", "run.progress")
	jsonLogger.Warn("auth failed")
	lines := strings.Split(strings.TrimSpace(jsonBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON log lines, got %d:\n%s", len(lines), jsonBuf.String())
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshal line 1: %v", err)
	}
	if first["level"] != "TRACE" || first["msg"] != "sse event sent" || first["event_type"] != "run.progress" {
		t.Fatalf("unexpected TRACE JSON record: %+v", first)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal line 2: %v", err)
	}
	if second["level"] != "WARN" || second["msg"] != "auth failed" {
		t.Fatalf("unexpected WARN JSON record: %+v", second)
	}
}

func TestHTTPRequestLevel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path   string
		status int
		want   slog.Level
	}{
		{"/healthz", 200, LevelTrace},
		{"/", 200, LevelTrace},
		{"/_app/immutable/app.js", 200, LevelTrace},
		{"/favicon.ico", 304, LevelTrace},
		{"/repositories", 200, LevelTrace},
		{"/api/v1/state", 200, slog.LevelDebug},
		{"/api/v1/backups", 201, slog.LevelDebug},
		{"/api/v1/missing", 404, slog.LevelDebug},
		{"/hooks/github/sync/demo", 202, slog.LevelDebug},
		{"/rest/prod/config", 200, slog.LevelDebug},
		{"/openapi.json", 200, slog.LevelDebug},
		{"/docs", 200, slog.LevelDebug},
		{"/schemas/bundle.json", 200, slog.LevelDebug},
		{"/api/v1/state", 401, slog.LevelWarn},
		{"/api/v1/auth/tokens", 403, slog.LevelWarn},
		{"/api/v1/auth/login", 429, slog.LevelWarn},
		{"/hooks/github/sync/demo", 401, slog.LevelWarn},
		{"/rest/prod/config", 401, slog.LevelWarn},
		{"/healthz", 503, slog.LevelError},
		{"/api/v1/repos", 500, slog.LevelError},
		{"/api/v1/repos/x/snapshots", 502, slog.LevelError},
		{"/", 500, slog.LevelError},
	}
	for _, tc := range cases {
		if got := HTTPRequestLevel(tc.path, tc.status); got != tc.want {
			t.Fatalf("HTTPRequestLevel(%q, %d) = %v, want %v", tc.path, tc.status, got, tc.want)
		}
	}
}
