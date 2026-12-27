// Command drey-server runs Drey's control plane: the /api/v1 HTTP API and the
// restic REST backend at /rest/.
//
// The server owns the SQLite database, the encryption key (DREY_ENCRYPTION_KEY,
// DREY_ENCRYPTION_KEY_FILE, <data_dir>/encryption.key, or auto-generated on
// first start against a brand-new database), the restic runner and the emitted
// run events. On startup it marks runs left "running" by a previous process as
// interrupted; it never re-runs a backup and never unlocks a repository by
// itself.
//
// The restic REST backend is mounted here and only here: cmd/agent and
// cmd/desktop reach it over the network, and internal/core stays transport-free
// (make check-arch enforces both).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/assets"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

const (
	// defaultListen is the control-plane HTTP listen address. It can be
	// overridden with --listen, DREY_LISTEN_ADDR (preferred) or DREY_LISTEN.
	defaultListen = ":8000"
	// defaultDataDir is the root for Drey-owned state. It can be overridden with
	// DREY_DATA_DIR / --data-dir.
	defaultDataDir = "/var/lib/drey"
	// defaultDBPath is <DATA_DIR>/data/drey.db, overridable with DREY_DB_PATH / --db.
	defaultDBPath = defaultDataDir + "/data/drey.db"
	// defaultRepoDir is where Drey initialises managed local restic repositories.
	defaultRepoDir = defaultDataDir + "/restic-repos"
	// defaultGitopsDir is reserved for the GitOps sync working tree.
	defaultGitopsDir = defaultDataDir + "/gitops"

	defaultResticPath = "restic"
	defaultLogLevel   = logging.DefaultLevel
	defaultLogFormat  = logging.DefaultFormat
	// defaultShutdownTimeout bounds the graceful shutdown drain.
	defaultShutdownTimeout = 20 * time.Second
	// readHeaderTimeout caps how long a client may take to send headers.
	readHeaderTimeout = 10 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "drey-server:", err)
		os.Exit(1)
	}
}

// config is the resolved server configuration. Environment variables provide the
// defaults; command line flags override them.
type config struct {
	listen               string
	dataDir              string
	dbPath               string
	repoDir              string
	gitopsDir            string
	resticPath           string
	browseRoots          []string
	defaultSourceDir     string
	restoreUID           *int
	restoreGID           *int
	allowInitNonemptyDir bool
	gitopsOnly           bool
	logLevel             slog.Level
	logFormat            logging.Format
	shutdownTimeout      time.Duration
	publicURL            string
	trustedProxies       []netip.Prefix
	hookAllowedHosts     hooks.AllowedHosts
	hookAllowedHostWarn  string
	maxConcurrentEnv     *int
	schedulerTestTick    time.Duration
}

func loadConfig(args []string, getenv func(string) string) (config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := config{
		listen:           defaultListen,
		dataDir:          defaultDataDir,
		dbPath:           defaultDBPath,
		resticPath:       defaultResticPath,
		logLevel:         slog.LevelInfo,
		logFormat:        logging.FormatText,
		shutdownTimeout:  defaultShutdownTimeout,
		hookAllowedHosts: hooks.AllowedHostsExternal,
	}
	dataDirEnv := strings.TrimSpace(getenv("DREY_DATA_DIR"))
	if dataDirEnv != "" {
		cfg.dataDir = dataDirEnv
	}
	dbPathEnv := strings.TrimSpace(getenv("DREY_DB_PATH"))
	if dbPathEnv != "" {
		cfg.dbPath = dbPathEnv
	}
	// Listen address precedence: --listen flag > DREY_LISTEN_ADDR >
	// DREY_LISTEN (legacy compatibility) > :8000.
	if value := strings.TrimSpace(getenv("DREY_LISTEN_ADDR")); value != "" {
		cfg.listen = value
	} else if value := strings.TrimSpace(getenv("DREY_LISTEN")); value != "" {
		cfg.listen = value
	}
	if value := strings.TrimSpace(getenv("DREY_RESTIC_PATH")); value != "" {
		cfg.resticPath = value
	}
	publicURL, err := normalizePublicURL(getenv("DREY_PUBLIC_URL"))
	if err != nil {
		return config{}, err
	}
	cfg.publicURL = publicURL
	cfg.browseRoots = parseBrowseRoots(getenv("DREY_BROWSE_ROOTS"))
	defaultSourceDir, err := api.NormalizeDefaultSourceDir(getenv(api.EnvDefaultSourceDir))
	if err != nil {
		return config{}, err
	}
	cfg.defaultSourceDir = defaultSourceDir
	restoreUID, restoreGID, err := api.ParseRestoreOwnerEnv(getenv)
	if err != nil {
		return config{}, err
	}
	cfg.restoreUID = restoreUID
	cfg.restoreGID = restoreGID
	allowInitNonemptyDir, err := parseBoolEnv("DREY_ALLOW_INIT_NONEMPTY_DIR", getenv("DREY_ALLOW_INIT_NONEMPTY_DIR"))
	if err != nil {
		return config{}, err
	}
	cfg.allowInitNonemptyDir = allowInitNonemptyDir
	gitopsOnly, err := parseBoolEnv(api.EnvGitOpsOnly, getenv(api.EnvGitOpsOnly))
	if err != nil {
		return config{}, err
	}
	cfg.gitopsOnly = gitopsOnly
	trustedProxies, err := api.LoadTrustedProxiesFromEnv(getenv)
	if err != nil {
		return config{}, err
	}
	cfg.trustedProxies = trustedProxies
	maxConcurrentEnv, err := parseMaxConcurrentBackupsEnv(getenv("DREY_MAX_CONCURRENT_BACKUPS"))
	if err != nil {
		return config{}, err
	}
	cfg.maxConcurrentEnv = maxConcurrentEnv
	// Test-only scheduler acceleration is only honored when both the explicit
	// DREY_TEST_MODE=1 guard and a valid tick interval are present. A stray
	// tick env var alone has no effect in production.
	if strings.TrimSpace(getenv("DREY_TEST_MODE")) == "1" {
		if raw := strings.TrimSpace(getenv("DREY_SCHEDULER_TEST_TICK_INTERVAL")); raw != "" {
			parsed, parseErr := time.ParseDuration(raw)
			if parseErr != nil || parsed <= 0 {
				return config{}, fmt.Errorf("DREY_SCHEDULER_TEST_TICK_INTERVAL must be a positive duration, got %q", raw)
			}
			cfg.schedulerTestTick = parsed
		}
	}
	if raw := strings.TrimSpace(getenv(hooks.EnvAllowedHosts)); raw != "" {
		mode, ok := hooks.ParseAllowedHosts(raw)
		cfg.hookAllowedHosts = mode
		if !ok {
			cfg.hookAllowedHostWarn = fmt.Sprintf("%s=%q is not recognized; failing closed to %q", hooks.EnvAllowedHosts, raw, hooks.AllowedHostsExternal)
		}
	}
	logLevel := strings.TrimSpace(getenv(logging.EnvLevel))
	if logLevel == "" {
		logLevel = defaultLogLevel
	}
	logFormat := strings.TrimSpace(getenv(logging.EnvFormat))
	if logFormat == "" {
		logFormat = defaultLogFormat
	}

	fs := flag.NewFlagSet("drey-server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.listen, "listen", cfg.listen, "address the HTTP server listens on")
	fs.StringVar(&cfg.dataDir, "data-dir", cfg.dataDir, "root directory for Drey state (default "+defaultDataDir+")")
	fs.StringVar(&cfg.dbPath, "db", cfg.dbPath, "path of the SQLite database (default <data-dir>/data/drey.db)")
	fs.StringVar(&cfg.resticPath, "restic", cfg.resticPath, "restic binary to execute")
	fs.StringVar(&cfg.publicURL, "public-url", cfg.publicURL, "public base URL advertised to remote Agents for built-in REST repositories")
	fs.BoolVar(&cfg.allowInitNonemptyDir, "allow-init-nonempty-dir", cfg.allowInitNonemptyDir,
		"allow declarative restic init in a non-empty non-repository directory after confirm_repo_name")
	fs.StringVar(&logLevel, "log-level", logLevel, "log level (trace, verb, debug, info, warn, error)")
	fs.StringVar(&logFormat, "log-format", logFormat, "log format (text, json)")
	if err := fs.Parse(args); err != nil {
		return config{}, fmt.Errorf("parse flags: %w", err)
	}

	dbExplicit := dbPathEnv != ""
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "db" {
			dbExplicit = true
		}
	})
	if !dbExplicit {
		cfg.dbPath = filepath.Join(cfg.dataDir, "data", "drey.db")
	}
	cfg.repoDir = filepath.Join(cfg.dataDir, "restic-repos")
	cfg.gitopsDir = filepath.Join(cfg.dataDir, "gitops")

	level, err := parseLogLevel(logLevel)
	if err != nil {
		return config{}, err
	}
	cfg.logLevel = level
	format, err := parseLogFormat(logFormat)
	if err != nil {
		return config{}, err
	}
	cfg.logFormat = format

	switch {
	case strings.TrimSpace(cfg.listen) == "":
		return config{}, errors.New("listen address must not be empty")
	case strings.TrimSpace(cfg.dataDir) == "":
		return config{}, errors.New("data directory must not be empty")
	case strings.TrimSpace(cfg.dbPath) == "":
		return config{}, errors.New("database path must not be empty")
	case strings.TrimSpace(cfg.resticPath) == "":
		return config{}, errors.New("restic path must not be empty")
	}
	publicURL, err = normalizePublicURL(cfg.publicURL)
	if err != nil {
		return config{}, err
	}
	cfg.publicURL = publicURL
	return cfg, nil
}

// probeResticVersion runs `restic version` once at startup with a bounded
// timeout and returns a safe fallback when unavailable. It never blocks HTTP.
func probeResticVersion(parent context.Context, resticPath string) string {
	bin := strings.TrimSpace(resticPath)
	if bin == "" {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return "unknown"
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if firstLine == "" {
		return "unknown"
	}
	return firstLine
}

// normalizePublicURL validates the optional base URL advertised to remote
// Agents. An empty value selects relative /rest/<repo>/ URLs.
func normalizePublicURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "rest:") {
		trimmed = strings.TrimPrefix(trimmed, "rest:")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("DREY_PUBLIC_URL is not a valid URL: %v", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("DREY_PUBLIC_URL must be an http:// or https:// URL")
	}
	if parsed.Host == "" {
		return "", errors.New("DREY_PUBLIC_URL must include a host")
	}
	if parsed.User != nil {
		return "", errors.New("DREY_PUBLIC_URL must not embed credentials")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

// ensureDataDirs creates every directory Drey owns under the configured data
// directory: data/ (for the SQLite database), restic-repos/ (managed local
// repositories) and gitops/ (reserved GitOps working tree). Directories are
// created with mode 0750 (subject to the process umask).
func ensureDataDirs(cfg config) error {
	dataDir := strings.TrimSpace(cfg.dataDir)
	if dataDir == "" {
		return errors.New("data directory must not be empty")
	}
	repoDir := strings.TrimSpace(cfg.repoDir)
	if repoDir == "" {
		repoDir = filepath.Join(dataDir, "restic-repos")
	}
	gitopsDir := strings.TrimSpace(cfg.gitopsDir)
	if gitopsDir == "" {
		gitopsDir = filepath.Join(dataDir, "gitops")
	}
	dirs := []struct {
		name string
		path string
	}{
		{name: "data", path: filepath.Join(dataDir, "data")},
		{name: "repository", path: repoDir},
		{name: "gitops", path: gitopsDir},
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir.path, 0o750); err != nil {
			return fmt.Errorf("create %s directory %s: %w", dir.name, dir.path, err)
		}
	}
	return nil
}

// ensureDBDir creates the parent directory of an on-disk SQLite database. The
// in-memory DSNs used by tests and embedders are left untouched.
func ensureDBDir(path string) error {
	if path == ":memory:" || strings.Contains(path, "mode=memory") {
		return nil
	}
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create database directory %s: %w", dir, err)
	}
	return nil
}

// parseBrowseRoots parses DREY_BROWSE_ROOTS using comma separation and the
// platform list separator (filepath.SplitList), accepting either style.
func parseBrowseRoots(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var roots []string
	for _, part := range strings.Split(raw, ",") {
		for _, item := range filepath.SplitList(part) {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				roots = append(roots, trimmed)
			}
		}
	}
	return roots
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

func parseBoolEnv(name, raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean (true/false/1/0), got %q", name, raw)
	}
	return value, nil
}

func parseLogLevel(value string) (slog.Level, error) {
	return logging.ParseLevel(value)
}

func parseLogFormat(value string) (logging.Format, error) {
	return logging.ParseFormat(value)
}

// newMux mounts the restic REST backend under /rest/, the control plane API
// under its reserved prefixes, and the embedded SPA at the root. API and REST
// requests never fall through to index.html.
func newMux(apiHandler, restHandler, spaHandler http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/rest/", restHandler)
	mux.Handle("/api/", apiHandler)
	mux.Handle("/hooks/{provider}/sync/{idOrName}", apiHandler)
	mux.Handle("/healthz", apiHandler)
	mux.Handle("/openapi.json", apiHandler)
	mux.Handle("/docs", apiHandler)
	mux.Handle("/docs/", apiHandler)
	mux.Handle("/schemas", apiHandler)
	mux.Handle("/schemas/", apiHandler)
	mux.Handle("/", spaHandler)
	return mux
}

// newHandler wires the control plane and the restic REST backend together. The
// restserver handler is passed to the API so repository changes evict its cached
// protocol handlers.
func newHandler(st *store.Store, runner *core.Runner, bus *core.EventBus, restHandler *restserver.Handler, setupToken string, logger *slog.Logger) (http.Handler, *api.Server, error) {
	deps, err := newM3Dependencies(st, runner, bus, restHandler, setupToken, logger)
	if err != nil {
		return nil, nil, err
	}
	return newMux(deps.apiServer.Router(), restHandler, assets.Handler()), deps.apiServer, nil
}

// run dispatches offline CLI subcommands (fmt/lint) or starts the server and
// blocks until ctx is canceled or the listener fails.
func run(ctx context.Context, args []string, getenv func(string) string) error {
	return runWithIO(ctx, args, getenv, os.Stdin, os.Stdout)
}

func runWithIO(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout io.Writer) error {
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-version") {
		if len(args) != 1 {
			return errors.New("usage: drey-server --version")
		}
		_, err := fmt.Fprintln(stdout, version.Info("drey-server"))
		return err
	}
	if len(args) > 0 && isCLISubcommand(args[0]) {
		switch args[0] {
		case "fmt":
			return runFmtCommand(args[1:], stdin, stdout)
		case "lint":
			return runLintCommand(args[1:], stdin, stdout)
		case "healthcheck":
			return runHealthcheckCommand(ctx, args[1:], getenv)
		}
	}
	return runServer(ctx, args, getenv, nil)
}

func runServer(ctx context.Context, args []string, getenv func(string) string, onListen func(addr string)) error {
	cfg, err := loadConfig(args, getenv)
	if err != nil {
		return err
	}
	logger := logging.NewLogger(os.Stderr, cfg.logLevel, cfg.logFormat)
	if cfg.hookAllowedHostWarn != "" {
		logger.Warn(cfg.hookAllowedHostWarn)
	}

	resolvedKey, err := secret.ResolveKey(secret.ResolveOptions{
		DataDir: cfg.dataDir,
		DBPath:  cfg.dbPath,
		Getenv:  getenv,
	})
	if err != nil {
		// Errors name the variable/path and reason only, never key material.
		return err
	}
	key := resolvedKey.Key
	for _, warning := range resolvedKey.Warnings {
		logger.Warn(warning, "key_source", string(resolvedKey.Source))
	}
	if resolvedKey.Source == secret.KeySourceAutoGenerated || resolvedKey.Source == secret.KeySourceDataDirFile {
		logger.Info("encryption key stored alongside data directory; back up encryption.key with your database and prefer DREY_ENCRYPTION_KEY_FILE for separate secret storage in production",
			"key_source", string(resolvedKey.Source),
			"key_path", resolvedKey.Path,
			"key_fingerprint", key.Fingerprint(),
		)
	}
	if err := ensureDataDirs(cfg); err != nil {
		return err
	}
	if err := ensureDBDir(cfg.dbPath); err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.dbPath, store.WithSecretKey(key))
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Error("close store", "error", err)
		}
	}()

	// Startup crash recovery: close runs a previous process left running. This
	// never re-runs a backup and never unlocks a repository.
	recovered, err := api.RecoverRuns(ctx, st, logger)
	if err != nil {
		return err
	}

	// Probe restic version once at startup (bounded timeout, cached; never
	// blocks HTTP requests).
	resticVersion := probeResticVersion(ctx, cfg.resticPath)

	// Optional first-run setup gate. Only whether it is configured is logged,
	// never the token itself.
	setupToken, err := api.LoadSetupTokenFromEnv(getenv)
	if err != nil {
		return err
	}

	bus := core.NewEventBus()
	defer bus.Close()
	locker := core.NewRepoLocker()
	runner := core.NewRunner(core.RunnerConfig{ResticPath: cfg.resticPath, EventBus: bus, Locker: locker, Logger: logger})

	adapter := restserver.NewStoreAdapter(st, restserver.WithStoreAdapterLogger(logger))
	// Run-scoped ephemeral tokens are issued in memory and are kept available
	// for the Wave 3 agent Hub; ChainAuthenticator accepts both them and
	// persistent RepoToken credentials.
	ephemeral := restserver.NewEphemeralTokenStore()
	auth := restserver.NewChainAuthenticator(ephemeral, adapter)
	snapshotCache := core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, time.Now)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator:  auth,
		Repositories:   adapter,
		HandlerFactory: restserver.LocalRepoHandlerFactory{},
		OnSnapshotMutation: func(repoID string) {
			snapshotCache.Delete(repoID)
		},
	})
	if err != nil {
		return err
	}
	hub, err := agenthub.New(agenthub.Config{
		Store:         st,
		EventBus:      bus,
		Ephemeral:     ephemeral,
		Locker:        locker,
		PublicURL:     cfg.publicURL,
		ServerVersion: version.Version,
		Logger:        logger,
		SnapshotInvalidator: func(repoID string) {
			snapshotCache.Delete(repoID)
		},
	})
	if err != nil {
		return err
	}
	defer hub.Close()
	deps, err := newM3DependenciesWithRuntimeConfig(st, runner, bus, restHandler, setupToken, cfg.repoDir, cfg.allowInitNonemptyDir, cfg.gitopsOnly, cfg.defaultSourceDir, cfg.restoreUID, cfg.restoreGID, logger, hub, snapshotCache, cfg.dataDir, cfg.publicURL, cfg.hookAllowedHosts, cfg.trustedProxies, resticVersion, cfg.maxConcurrentEnv, cfg.schedulerTestTick, cfg.browseRoots...)
	if err != nil {
		return err
	}
	apiServer := deps.apiServer
	if err := deps.scheduler.Start(ctx); err != nil {
		deps.apiServer.Close()
		_ = deps.hooks.Close()
		_ = deps.runtime.Close(context.Background())
		return fmt.Errorf("start scheduler: %w", err)
	}
	if err := deps.syncPoller.Start(ctx); err != nil {
		deps.apiServer.Close()
		_ = deps.scheduler.Stop(context.Background())
		_ = deps.hooks.Close()
		_ = deps.runtime.Close(context.Background())
		return fmt.Errorf("start sync poller: %w", err)
	}
	accessLog := api.NewAccessLogMiddleware(logger)
	handler := newMux(apiServer.Router(), accessLog(restHandler), accessLog(assets.Handler()))

	server := &http.Server{
		Addr:              cfg.listen,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	logger.Info("drey-server starting",
		"component", "drey-server",
		"version", version.Version,
		"listen", cfg.listen,
		"data_dir", cfg.dataDir,
		"db", cfg.dbPath,
		"repo_dir", cfg.repoDir,
		"gitops_dir", cfg.gitopsDir,
		"hook_allowed_hosts", string(cfg.hookAllowedHosts),
		"allow_init_nonempty_dir", cfg.allowInitNonemptyDir,
		"gitops_only", cfg.gitopsOnly,
		"default_source_dir", cfg.defaultSourceDir,
		"restore_chown_enabled", cfg.restoreUID != nil && cfg.restoreGID != nil,
		"restic", cfg.resticPath,
		"rest_prefix", restHandler.Prefix(),
		"public_url", cfg.publicURL,
		"recovered_runs", recovered,
		"key_source", string(resolvedKey.Source),
		"key_fingerprint", key.Fingerprint(),
		"setup_token_configured", setupToken != "",
	)

	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.listen, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
		// Cancel background runs, stop timers, drain hook deliveries and then
		// drain in-flight HTTP requests.
		apiServer.Close()
		hub.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.shutdownTimeout)
		defer cancel()
		if err := deps.runtime.Close(shutdownCtx); err != nil {
			logger.Warn("job runtime shutdown incomplete", "error", err)
		}
		if err := deps.scheduler.Stop(shutdownCtx); err != nil {
			logger.Warn("scheduler shutdown incomplete", "error", err)
		}
		if err := deps.syncPoller.Stop(shutdownCtx); err != nil {
			logger.Warn("sync poller shutdown incomplete", "error", err)
		}
		if err := deps.hooks.Close(); err != nil {
			logger.Warn("hook dispatcher shutdown incomplete", "error", err)
		}
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		logger.Info("drey-server stopped")
		return nil
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("listen on %s: %w", cfg.listen, err)
	}
}
