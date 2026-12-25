package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/logging"
)

const (
	defaultResticPath = "restic"
	defaultLogLevel   = logging.DefaultLevel
	defaultLogFormat  = logging.DefaultFormat
	defaultHeartbeat  = 30 * time.Second
)

func parseLogLevel(value string) (slog.Level, error) {
	return logging.ParseLevel(value)
}

func logLevelName(level slog.Level) string {
	return logging.LevelName(level)
}

func parseLogFormat(value string) (logging.Format, error) {
	return logging.ParseFormat(value)
}

// config is the resolved drey-agent configuration. It holds secret material
// (the agent token) in memory only; Format/String/GoString always redact it.
type config struct {
	ServerURL          *url.URL
	Token              string
	TokenFile          string
	TokenFileMode      os.FileMode
	TokenFileWarning   string
	ResticPath         string
	InsecureSkipVerify bool
	LogLevel           slog.Level
	LogFormat          logging.Format
	ShowVersion        bool
}

func (c config) String() string {
	server := ""
	if c.ServerURL != nil {
		server = c.ServerURL.Redacted()
	}
	format := c.LogFormat
	if format == "" {
		format = logging.FormatText
	}
	return fmt.Sprintf("config{server:%q restic:%q insecure_skip_verify:%t log_level:%s log_format:%s token:***}", server, c.ResticPath, c.InsecureSkipVerify, logLevelName(c.LogLevel), format)
}

func (c config) GoString() string { return c.String() }

// Format ensures %v/%+v/%#v never prints the agent token.
func (c config) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, c.String())
}

// loadConfig resolves flags and environment variables. Environment variables
// provide defaults; an explicit CLI flag for one token source overrides the
// environment value of the other source, while setting both sources at the
// same tier is rejected as mutually exclusive. Error messages never include
// token values.
func loadConfig(args []string, getenv func(string) string) (config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := config{
		ResticPath: defaultResticPath,
		LogLevel:   slog.LevelInfo,
		LogFormat:  logging.FormatText,
	}
	serverRaw := strings.TrimSpace(getenv("DREY_SERVER_URL"))
	token := strings.TrimSpace(getenv("DREY_AGENT_TOKEN"))
	tokenFile := strings.TrimSpace(getenv("DREY_AGENT_TOKEN_FILE"))
	logLevelRaw := strings.TrimSpace(getenv(logging.EnvLevel))
	if logLevelRaw == "" {
		logLevelRaw = defaultLogLevel
	}
	logFormatRaw := strings.TrimSpace(getenv(logging.EnvFormat))
	if logFormatRaw == "" {
		logFormatRaw = defaultLogFormat
	}
	if value := strings.TrimSpace(getenv("RESTIC_BIN")); value != "" {
		cfg.ResticPath = value
	}

	fs := flag.NewFlagSet("drey-agent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&serverRaw, "server", serverRaw, "drey-server base URL (http/https/ws/wss)")
	fs.StringVar(&token, "token", token, "agent bearer token (drey_ag_...)")
	fs.StringVar(&tokenFile, "token-file", tokenFile, "path to a file containing the agent bearer token")
	fs.StringVar(&cfg.ResticPath, "restic-bin", cfg.ResticPath, "restic binary to execute")
	fs.BoolVar(&cfg.InsecureSkipVerify, "insecure-skip-verify", cfg.InsecureSkipVerify, "skip TLS certificate verification for wss://")
	fs.StringVar(&logLevelRaw, "log-level", logLevelRaw, "log level (trace, verb, debug, info, warn, error)")
	fs.StringVar(&logFormatRaw, "log-format", logFormatRaw, "log format (text, json)")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return config{}, errors.New("usage: drey-agent --server URL (--token TOKEN | --token-file PATH) [--restic-bin PATH] [--insecure-skip-verify]")
		}
		return config{}, fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("unexpected positional arguments: %d", fs.NArg())
	}
	level, err := parseLogLevel(logLevelRaw)
	if err != nil {
		return config{}, err
	}
	cfg.LogLevel = level
	format, err := parseLogFormat(logFormatRaw)
	if err != nil {
		return config{}, err
	}
	cfg.LogFormat = format

	if cfg.ShowVersion {
		return cfg, nil
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["token"] && visited["token-file"] {
		return config{}, errors.New("--token and --token-file are mutually exclusive")
	}
	if visited["token"] {
		tokenFile = ""
	} else if visited["token-file"] {
		token = ""
	}

	token = strings.TrimSpace(token)
	tokenFile = strings.TrimSpace(tokenFile)

	serverURL, err := normalizeServerURL(serverRaw)
	if err != nil {
		return config{}, err
	}
	cfg.ServerURL = serverURL

	if token != "" && tokenFile != "" {
		return config{}, errors.New("agent token and token-file are mutually exclusive")
	}
	switch {
	case tokenFile != "":
		if err := loadTokenFile(&cfg, tokenFile); err != nil {
			return config{}, err
		}
	case token != "":
		if err := validateToken(token); err != nil {
			return config{}, err
		}
		cfg.Token = token
	default:
		return config{}, errors.New("agent token is required (use --token/DREY_AGENT_TOKEN or --token-file/DREY_AGENT_TOKEN_FILE)")
	}
	if strings.TrimSpace(cfg.ResticPath) == "" {
		return config{}, errors.New("--restic-bin must not be empty")
	}
	return cfg, nil
}

func validateToken(token string) error {
	if strings.TrimSpace(token) == "" {
		return errors.New("agent token must not be empty")
	}
	for _, r := range token {
		if r <= ' ' || r == 0x7f {
			return errors.New("agent token must not contain whitespace or control characters")
		}
	}
	return nil
}

func loadTokenFile(cfg *config, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("read token file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("token file %s is not a regular file", path)
	}
	cfg.TokenFile = path
	cfg.TokenFileMode = info.Mode().Perm()
	if cfg.TokenFileMode&0o077 != 0 {
		cfg.TokenFileWarning = fmt.Sprintf("token file %s has overly permissive mode %04o; restrict it to 0600", path, cfg.TokenFileMode)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read token file %s: %w", path, err)
	}
	token := strings.TrimSpace(string(data))
	if err := validateToken(token); err != nil {
		if token == "" {
			return fmt.Errorf("token file %s is empty", path)
		}
		return fmt.Errorf("token file %s contains an invalid token: %v", path, err)
	}
	cfg.Token = token
	return nil
}

// resticScrubEnv returns explicit empty overrides for agent credentials so
// internal/core's buildResticEnv drops inherited entries before spawning
// restic. The child process must never see DREY_AGENT_TOKEN or the token-file
// path in its environment.
func resticScrubEnv() []string {
	return []string{
		"DREY_AGENT_TOKEN=",
		"DREY_AGENT_TOKEN_FILE=",
	}
}

// isLoopbackHost reports whether host is a loopback name or IP literal.
func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	trimmed = strings.TrimPrefix(strings.TrimSuffix(trimmed, "]"), "[")
	if ip := net.ParseIP(trimmed); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// isPlaintextRemoteServer reports whether the configured server URL results in
// an unencrypted ws:// connection to a non-loopback host. Local loopback
// development is exempt; remote plaintext connections get a startup WARN.
func isPlaintextRemoteServer(server *url.URL) bool {
	if server == nil {
		return false
	}
	scheme := strings.ToLower(server.Scheme)
	if scheme != "http" && scheme != "ws" {
		return false
	}
	return !isLoopbackHost(server.Hostname())
}

func normalizeServerURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("--server (DREY_SERVER_URL) is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		// Do not echo the raw URL: it may contain embedded credentials.
		return nil, errors.New("--server is not a valid URL")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return nil, fmt.Errorf("--server scheme must be http, https, ws or wss, got %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("--server URL must include a host")
	}
	if u.User != nil {
		return nil, errors.New("--server URL must not embed credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("--server URL must not include a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

// wsEndpoint derives the control-plane WebSocket endpoint from the configured
// server URL while preserving any reverse-proxy base path.
func wsEndpoint(server *url.URL) string {
	if server == nil {
		return ""
	}
	scheme := "ws"
	if server.Scheme == "https" || server.Scheme == "wss" {
		scheme = "wss"
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   server.Host,
		Path:   strings.TrimRight(server.Path, "/") + "/api/v1/agents/ws",
	}
	return u.String()
}

// restBaseURL maps the configured server URL to its HTTP(S) equivalent,
// preserving any base path for relative /rest/<repo>/ resolution.
func restBaseURL(server *url.URL) *url.URL {
	if server == nil {
		return nil
	}
	scheme := "http"
	if server.Scheme == "https" || server.Scheme == "wss" {
		scheme = "https"
	}
	return &url.URL{
		Scheme: scheme,
		Host:   server.Host,
		Path:   strings.TrimRight(server.Path, "/"),
	}
}
