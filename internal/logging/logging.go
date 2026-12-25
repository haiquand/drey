// Package logging centralizes Drey's 5-level slog configuration (error, warn,
// info, debug, trace/verb), output format selection (text, json), and HTTP
// access-log level classification. It imports only the Go standard library so
// cmd/server, cmd/agent, and internal packages can share it without violating
// architecture boundaries.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// LevelTrace is the most verbose log level, used for high-frequency probes and
// transport details such as /healthz, static assets, WSS ping/pong heartbeats,
// and SSE event broadcast details.
const LevelTrace = slog.LevelDebug - 4

const (
	// EnvLevel is the environment variable configuring the minimum log level.
	EnvLevel = "DREY_LOG_LEVEL"
	// EnvFormat is the environment variable configuring the log output format.
	EnvFormat = "DREY_LOG_FORMAT"

	// DefaultLevel is the default minimum log level.
	DefaultLevel = "info"
	// DefaultFormat is the default log output format.
	DefaultFormat = "text"
)

// Format identifies the slog output handler format.
type Format string

const (
	// FormatText emits slog key=value text records.
	FormatText Format = "text"
	// FormatJSON emits structured JSON records.
	FormatJSON Format = "json"
)

// ParseLevel parses DREY_LOG_LEVEL / --log-level values case-insensitively with
// whitespace trimming. "verb" is accepted as an alias for "trace".
func ParseLevel(value string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "trace", "verb":
		return LevelTrace, nil
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (want trace, verb, debug, info, warn or error)", value)
	}
}

// LevelName returns the canonical lowercase name for level.
func LevelName(level slog.Level) string {
	switch {
	case level <= LevelTrace:
		return "trace"
	case level <= slog.LevelDebug:
		return "debug"
	case level < slog.LevelWarn:
		return "info"
	case level < slog.LevelError:
		return "warn"
	default:
		return "error"
	}
}

// ParseFormat parses DREY_LOG_FORMAT / --log-format values case-insensitively
// with whitespace trimming. Empty input resolves to FormatText.
func ParseFormat(value string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "text":
		return FormatText, nil
	case "json":
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("unknown log format %q (want text or json)", value)
	}
}

// replaceLevelAttr renders LevelTrace as "TRACE" instead of "DEBUG-4".
func replaceLevelAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.LevelKey {
		if lvl, ok := a.Value.Any().(slog.Level); ok && lvl <= LevelTrace {
			a.Value = slog.StringValue("TRACE")
		}
	}
	return a
}

// NewHandler creates a text or JSON slog.Handler configured with level and
// readable TRACE level labels.
func NewHandler(w io.Writer, level slog.Level, format Format) slog.Handler {
	if w == nil {
		w = io.Discard
	}
	opts := &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceLevelAttr,
	}
	if format == FormatJSON {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

// NewLogger creates a *slog.Logger configured with level and format.
func NewLogger(w io.Writer, level slog.Level, format Format) *slog.Logger {
	return slog.New(NewHandler(w, level, format))
}

// Trace emits a log record at LevelTrace when logger is non-nil.
func Trace(ctx context.Context, logger *slog.Logger, msg string, args ...any) {
	if logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	logger.Log(ctx, LevelTrace, msg, args...)
}

// IsTraceHTTPPath reports whether an HTTP request path belongs to the TRACE
// access-log bucket (/healthz and static/SPA assets outside API, webhook,
// REST backend, and OpenAPI/doc/schema routes).
func IsTraceHTTPPath(path string) bool {
	if path == "/healthz" {
		return true
	}
	switch {
	case path == "/api" || strings.HasPrefix(path, "/api/"),
		path == "/hooks" || strings.HasPrefix(path, "/hooks/"),
		path == "/rest" || strings.HasPrefix(path, "/rest/"),
		path == "/openapi.json",
		path == "/docs" || strings.HasPrefix(path, "/docs/"),
		path == "/schemas" || strings.HasPrefix(path, "/schemas/"):
		return false
	default:
		return true
	}
}

// HTTPRequestLevel classifies an HTTP access-log record according to Drey's
// 5-level logging policy:
//   - ERROR: 5xx responses
//   - WARN:  401, 403, 429 responses
//   - TRACE: /healthz and static/SPA resource requests
//   - DEBUG: API (/api/*), webhook (/hooks/*), REST (/rest/*), and doc routes
func HTTPRequestLevel(path string, status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status == 401 || status == 403 || status == 429:
		return slog.LevelWarn
	case IsTraceHTTPPath(path):
		return LevelTrace
	default:
		return slog.LevelDebug
	}
}
