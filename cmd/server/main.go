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
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/api"
	"github.com/haiquand/drey/internal/assets"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

type appEnv struct {
	name     string
	getenv   func(string) string
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	onListen func(addr string)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	deps := appEnv{
		name:     filepath.Base(os.Args[0]),
		getenv:   os.Getenv,
		stdin:    os.Stdin,
		stdout:   os.Stdout,
		stderr:   os.Stderr,
		onListen: nil,
	}
	cmd := NewRootCmd(deps)

	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", deps.name, err)
		os.Exit(1)
	}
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

func runServer(ctx context.Context, cfg config, app appEnv) error {
	logger := logging.NewLogger(app.stderr, cfg.logLevel, cfg.logFormat)

	resolvedKey, err := secret.ResolveKey(secret.ResolveOptions{
		DataDir: cfg.dataDir,
		DBPath:  cfg.dbPath,
		Getenv:  app.getenv,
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
	setupToken, err := api.LoadSetupTokenFromEnv(app.getenv)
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
	deps, err := newM3DependenciesWithRuntimeConfig(st, runner, bus, restHandler, setupToken, cfg.repoDir, cfg.allowInitNonemptyDir, cfg.gitopsOnly, cfg.gitopsAllowLocalRepos, cfg.defaultSourceDir, cfg.hostName, cfg.restoreUID, cfg.restoreGID, logger, hub, snapshotCache, cfg.dataDir, cfg.publicURL, cfg.hookAllowedHosts, cfg.trustedProxies, resticVersion, cfg.maxConcurrentEnv, cfg.schedulerTestTick, cfg.browseRoots...)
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
		Addr:              cfg.listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	logger.Info("drey-server starting",
		"component", "drey-server",
		"version", version.Version,
		"listen", cfg.listenAddr,
		"data_dir", cfg.dataDir,
		"db", cfg.dbPath,
		"repo_dir", cfg.repoDir,
		"gitops_dir", cfg.gitopsDir,
		"hook_allowed_hosts", string(cfg.hookAllowedHosts),
		"allow_init_nonempty_dir", cfg.allowInitNonemptyDir,
		"gitops_only", cfg.gitopsOnly,
		"gitops_allow_local_repos", cfg.gitopsAllowLocalRepos,
		"default_source_dir", cfg.defaultSourceDir,
		"host_name", cfg.hostName,
		"restore_chown_enabled", cfg.restoreUID != nil && cfg.restoreGID != nil,
		"restic", cfg.resticPath,
		"rest_prefix", restHandler.Prefix(),
		"public_url", cfg.publicURL,
		"recovered_runs", recovered,
		"key_source", string(resolvedKey.Source),
		"key_fingerprint", key.Fingerprint(),
		"setup_token_configured", setupToken != "",
	)

	if cfg.gitopsAllowLocalRepos {
		logger.Warn("local filesystem and file:// GitOps repositories are enabled; keep disabled in production",
			"env", EnvGitopsAllowLocalRepos,
		)
	}

	ln, err := net.Listen("tcp", cfg.listenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.listenAddr, err)
	}
	if app.onListen != nil {
		app.onListen(ln.Addr().String())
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
		return fmt.Errorf("listen on %s: %w", cfg.listenAddr, err)
	}
}
