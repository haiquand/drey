package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/gitops/git"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/logging"
	"github.com/spf13/pflag"
)

const (
	EnvDataDir               = "DREY_DATA_DIR"
	EnvDBPath                = "DREY_DB_PATH"
	EnvListenAddr            = "DREY_LISTEN_ADDR"
	EnvResticPath            = "DREY_RESTIC_PATH"
	EnvHostName              = core.EnvHostName
	EnvLogLevel              = logging.EnvLevel
	EnvLogFormat             = logging.EnvFormat
	EnvPublicURL             = "DREY_PUBLIC_URL"
	EnvBrowseRoots           = "DREY_BROWSE_ROOTS"
	EnvDefaultSourceDir      = api.EnvDefaultSourceDir
	EnvTrustedProxies        = api.EnvTrustedProxies
	EnvAllowInitNonemptyDir  = "DREY_ALLOW_INIT_NONEMPTY_DIR"
	EnvGitopsOnly            = api.EnvGitOpsOnly
	EnvGitopsAllowLocalRepos = git.EnvAllowLocalRepos
	EnvAllowedHosts          = hooks.EnvAllowedHosts

	EnvRestoreUID = api.EnvRestoreUID
	EnvRestoreGID = api.EnvRestoreGID

	EnvMaxConcurrentEnv = "DREY_MAX_CONCURRENT_BACKUPS"
)

const (
	flagListenAddr           = "listen-addr"
	flagDataDir              = "data-dir"
	flagDB                   = "db"
	flagRestic               = "restic"
	flagPublicURL            = "public-url"
	flagAllowInitNonemptyDir = "allow-init-nonempty-dir"
	flagLogLevel             = "log-level"
	flagLogFormat            = "log-format"
)

const (
	defaultListenAddr = ":8000"
	defaultDataDir    = "/var/lib/drey"

	defaultResticPath = "restic"
	defaultSourceDir  = "/"

	// defaultShutdownTimeout bounds the graceful shutdown drain.
	defaultShutdownTimeout = 20 * time.Second
	// readHeaderTimeout caps how long a client may take to send headers.
	readHeaderTimeout = 10 * time.Second
)

type config struct {
	listenAddr string
	dataDir    string
	repoDir    string
	gitopsDir  string
	dbPath     string
	resticPath string

	hostName         string
	publicURL        string
	trustedProxies   []netip.Prefix
	hookAllowedHosts hooks.AllowedHosts

	browseRoots      []string
	defaultSourceDir string

	restoreUID *int
	restoreGID *int

	allowInitNonemptyDir  bool
	gitopsOnly            bool
	gitopsAllowLocalRepos bool

	logLevel  slog.Level
	logFormat logging.Format

	shutdownTimeout time.Duration

	maxConcurrentEnv *int

	schedulerTestTick time.Duration
}

func defaultConfig() config {
	return config{
		listenAddr: defaultListenAddr,
		dataDir:    defaultDataDir,
		resticPath: defaultResticPath,

		defaultSourceDir: defaultSourceDir,

		hookAllowedHosts: hooks.AllowedHostsExternal,

		shutdownTimeout: defaultShutdownTimeout,

		logLevel:  slog.LevelInfo,
		logFormat: logging.DefaultFormat,
	}
}

func registerServerFlags(fs *pflag.FlagSet) {
	fs.String(flagListenAddr, defaultListenAddr, "address the HTTP server listens on")
	fs.String(flagDataDir, defaultDataDir, "root directory for Drey state")
	fs.String(flagDB, "", "path of the SQLite database (default <data-dir>/data/drey.db)")
	fs.String(flagRestic, defaultResticPath, "restic binary to execute")
	fs.String(flagPublicURL, "", "public base URL advertised to remote Agents for built-in REST repositories")
	fs.Bool(flagAllowInitNonemptyDir, false, "allow declarative restic init in a non-empty non-repository directory after confirm_repo_name")
	fs.String(flagLogLevel, logging.DefaultLevel, "log level (trace, verb, debug, info, warn, error)")
	fs.String(flagLogFormat, logging.DefaultFormat, "log format (text, json)")
}

// loadConfigWithFlags merges defaultConfig -> getenv -> changed flags in fs,
// derives dependent paths, and validates all fields without touching disk.
// Each stage aggregates its own errors via errors.Join and stops before the
// next stage when any error occurs (invalid ENV fails fast before flags).
func loadConfigWithFlags(fs *pflag.FlagSet, getenv func(string) string) (config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	cfg := defaultConfig()

	if err := applyEnv(&cfg, getenv); err != nil {
		return config{}, err
	}
	if err := applyFlags(&cfg, fs); err != nil {
		return config{}, err
	}
	if err := finalizeAndValidate(&cfg); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// loadConfigArgs parses args using a fresh silent FlagSet and calls loadConfigWithFlags.
// Primarily used by unit tests.
func loadConfigArgs(args []string, getenv func(string) string) (config, error) {
	fs := pflag.NewFlagSet("drey-server", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)

	registerServerFlags(fs)
	if err := fs.Parse(args); err != nil {
		return config{}, fmt.Errorf("parse flags: %w", err)
	}

	return loadConfigWithFlags(fs, getenv)
}

func setStringFlag(fs *pflag.FlagSet, name string, dst *string) error {
	// if !fs.Changed(name) -> return false, nil; else GetString -> *dst
	if !fs.Changed(name) {
		return nil
	}
	v, err := fs.GetString(name)
	if err != nil {
		return err
	}

	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("--%s must not be empty", name)
	}
	*dst = v

	return nil
}

func setBoolFlag(fs *pflag.FlagSet, name string, dst *bool) error {
	// if !fs.Changed(name) -> return false, nil; else GetBool -> *dst
	if !fs.Changed(name) {
		return nil
	}
	v, err := fs.GetBool(name)
	if err != nil {
		return err
	}
	*dst = v

	return nil
}

func setParsedFlag[T any](fs *pflag.FlagSet, name string, dst *T, parse func(string) (T, error)) error {
	if !fs.Changed(name) {
		return nil
	}

	raw, err := fs.GetString(name)
	if err != nil {
		return err
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("--%s must not be empty", name)
	}

	v, err := parse(trimmed)
	if err != nil {
		return fmt.Errorf("--%s %w", name, err)
	}

	*dst = v
	return nil
}

func setStringEnv(getenv func(string) string, name string, dst *string) bool {
	if v := strings.TrimSpace(getenv(name)); v != "" {
		*dst = v
		return true
	}

	return false
}

func setParsedEnv[T any](getenv func(string) string, name string, dst *T, parse func(string) (T, error)) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}

	v, err := parse(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	*dst = v
	return nil
}

func applyEnv(cfg *config, getenv func(string) string) error {
	var errs []error

	setStringEnv(getenv, EnvListenAddr, &cfg.listenAddr)
	setStringEnv(getenv, EnvDataDir, &cfg.dataDir)
	setStringEnv(getenv, EnvResticPath, &cfg.resticPath)
	errs = append(errs, setParsedEnv(getenv, EnvHostName, &cfg.hostName, validateHostName))
	errs = append(errs, setParsedEnv(getenv, EnvDBPath, &cfg.dbPath, validateDBPath))
	errs = append(errs, setParsedEnv(getenv, EnvDefaultSourceDir, &cfg.defaultSourceDir, api.NormalizeDefaultSourceDir))
	errs = append(errs, setParsedEnv(getenv, EnvLogLevel, &cfg.logLevel, logging.ParseLevel))
	errs = append(errs, setParsedEnv(getenv, EnvLogFormat, &cfg.logFormat, logging.ParseFormat))
	errs = append(errs, setParsedEnv(getenv, EnvPublicURL, &cfg.publicURL, normalizePublicURL))
	errs = append(errs, setParsedEnv(getenv, EnvBrowseRoots, &cfg.browseRoots, parseBrowseRoots))
	errs = append(errs, setParsedEnv(getenv, EnvAllowInitNonemptyDir, &cfg.allowInitNonemptyDir, parseBool))
	errs = append(errs, setParsedEnv(getenv, EnvGitopsOnly, &cfg.gitopsOnly, parseBool))
	errs = append(errs, setParsedEnv(getenv, EnvGitopsAllowLocalRepos, &cfg.gitopsAllowLocalRepos, parseBool))
	errs = append(errs, setParsedEnv(getenv, EnvTrustedProxies, &cfg.trustedProxies, api.ParseTrustedProxies))
	errs = append(errs, setParsedEnv(getenv, EnvAllowedHosts, &cfg.hookAllowedHosts, hooks.ParseAllowedHosts))
	errs = append(errs, setParsedEnv(getenv, EnvMaxConcurrentEnv, &cfg.maxConcurrentEnv, parseMaxConcurrentBackupsEnv))

	restoreUID, restoreGID, err := api.ParseRestoreOwnerEnv(getenv)
	if err != nil {
		errs = append(errs, err)
	} else {
		cfg.restoreGID = restoreGID
		cfg.restoreUID = restoreUID
	}

	// Test-only scheduler acceleration is only honored when both the explicit
	// DREY_TEST_MODE=1 guard and a valid tick interval are present. A stray
	// tick env var alone has no effect in production.
	if strings.TrimSpace(getenv("DREY_TEST_MODE")) == "1" {
		if raw := strings.TrimSpace(getenv("DREY_SCHEDULER_TEST_TICK_INTERVAL")); raw != "" {
			parsed, parseErr := time.ParseDuration(raw)
			if parseErr != nil || parsed <= 0 {
				errs = append(errs, fmt.Errorf("DREY_SCHEDULER_TEST_TICK_INTERVAL must be a positive duration, got %q", raw))
			} else {
				cfg.schedulerTestTick = parsed
			}
		}
	}

	return errors.Join(errs...)
}

func applyFlags(cfg *config, fs *pflag.FlagSet) (err error) {
	var errs []error

	errs = append(errs, setStringFlag(fs, flagListenAddr, &cfg.listenAddr))
	errs = append(errs, setStringFlag(fs, flagDataDir, &cfg.dataDir))
	errs = append(errs, setParsedFlag(fs, flagDB, &cfg.dbPath, validateDBPath))
	errs = append(errs, setStringFlag(fs, flagRestic, &cfg.resticPath))

	errs = append(errs, setBoolFlag(fs, flagAllowInitNonemptyDir, &cfg.allowInitNonemptyDir))

	errs = append(errs, setParsedFlag(fs, flagPublicURL, &cfg.publicURL, normalizePublicURL))
	errs = append(errs, setParsedFlag(fs, flagLogLevel, &cfg.logLevel, logging.ParseLevel))
	errs = append(errs, setParsedFlag(fs, flagLogFormat, &cfg.logFormat, logging.ParseFormat))

	return errors.Join(errs...)
}

func finalizeAndValidate(cfg *config) error {
	switch {
	case strings.TrimSpace(cfg.listenAddr) == "":
		return errors.New("listen address must not be empty")
	case strings.TrimSpace(cfg.dataDir) == "":
		return errors.New("data directory must not be empty")
	case strings.TrimSpace(cfg.resticPath) == "":
		return errors.New("restic path must not be empty")
	}

	if cfg.dbPath == "" {
		cfg.dbPath = filepath.Join(cfg.dataDir, "data", "drey.db")
	} else {
		DBPath, err := validateDBPath(cfg.dbPath)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(DBPath) {
			DBPath = filepath.Join(cfg.dataDir, DBPath)
		}
		cfg.dbPath = DBPath
	}

	if cfg.repoDir == "" {
		cfg.repoDir = filepath.Join(cfg.dataDir, "restic-repos")
	}

	if cfg.gitopsDir == "" {
		cfg.gitopsDir = filepath.Join(cfg.dataDir, "gitops")
	}

	return nil
}

//
// Utils
//

func parseBool(raw string) (bool, error) {
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("must be a boolean (true/false/1/0), got %q", raw)
	}
	return value, nil
}

// normalizePublicURL validates the optional base URL advertised to remote
// Agents. An empty value selects relative /rest/<repo>/ URLs.
func normalizePublicURL(raw string) (string, error) {
	if after, ok := strings.CutPrefix(raw, "rest:"); ok {
		raw = after
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("is not a valid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("must be an http:// or https:// URL")
	}
	if parsed.Host == "" {
		return "", errors.New("must include a host")
	}
	if parsed.User != nil {
		return "", errors.New("must not embed credentials")
	}
	return strings.TrimRight(raw, "/"), nil
}

// parseBrowseRoots parses DREY_BROWSE_ROOTS using comma separation and the
// platform list separator (filepath.SplitList), accepting either style.
func parseBrowseRoots(raw string) ([]string, error) {
	var roots []string
	for _, part := range strings.Split(raw, ",") {
		for _, item := range filepath.SplitList(part) {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				roots = append(roots, trimmed)
			}
		}
	}
	return roots, nil
}

func parseMaxConcurrentBackupsEnv(raw string) (*int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < 1 || value > 16 {
		return nil, fmt.Errorf("DREY_MAX_CONCURRENT_BACKUPS must be an integer between 1 and 16, got %q", raw)
	}
	return &value, nil
}

func validateDBPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == ":memory:" || strings.HasPrefix(trimmed, "file:") {
		return "", errors.New("database path must be a filesystem path (SQLite :memory: and file: URIs are not supported)")
	}
	return trimmed, nil
}

func validateHostName(raw string) (string, error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", errors.New("must not contain control characters")
		}
	}
	return raw, nil
}
