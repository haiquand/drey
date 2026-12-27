// Package api implements Drey's HTTP control plane: the /api/v1 JSON API that
// the web UI and operators use to manage repositories, Agent tokens, backups and
// runs, plus the SSE stream that reports run progress.
//
// Security rules enforced here:
//   - Repository passwords are never returned: every repository DTO reports the
//     constant mask "***", regardless of whether a password is stored.
//   - Agent tokens are returned exactly once, in the response to
//     POST /api/v1/repos/{id}/tokens. Listings only expose the prefix and a
//     fingerprint.
//   - Once the owner account is initialized, every /api/v1 request requires
//     either the HttpOnly drey_session cookie or an `Authorization: Bearer`
//     owner session / drey_pat_ personal access token, including the SSE stream.
//     Query-parameter tokens are not accepted, so tokens never end up in
//     access/proxy logs; browser clients consume SSE with a fetch-based reader
//     that sends the cookie.
//   - Mutating /api/v1 requests authenticated only by cookie are protected by
//     Go's http.CrossOriginProtection. Bearer/PAT requests, safe methods,
//     /hooks/*, /rest/* and the Agent WebSocket are never blocked.
//   - Nothing in this package logs request headers or bodies, so credentials
//     cannot leak through the access log.
//
// The package depends on internal/store and a narrow Restic interface (satisfied
// by *core.Runner) and never imports a transport-specific package. Mounting the
// restic REST backend (/rest/...) is the caller's job: only cmd/server does it.
package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/store"
)

const (
	// MaxRequestBodyBytes bounds every JSON request body.
	MaxRequestBodyBytes = 1 << 20
	// apiPrefix is the base path of the JSON control plane.
	apiPrefix = "/api/v1"
	// DefaultShutdownTimeout bounds how long Close waits for background runs.
	DefaultShutdownTimeout = 20 * time.Second
	// defaultRunListLimit is used when GET /api/v1/runs has no limit.
	defaultRunListLimit = store.DefaultRunListLimit
	// maxRunListLimit caps the client-provided run list limit.
	maxRunListLimit = 500
	// runPersistTimeout bounds the final status write of a background run.
	runPersistTimeout = 10 * time.Second
	// ssePollInterval is how often a late SSE subscriber re-checks the stored
	// run status, so a stream never hangs on events it missed.
	ssePollInterval = 250 * time.Millisecond
	// maskedPassword is the only password value this API ever renders.
	maskedPassword = "***"
	// MaxConcurrentSnapshotDumps bounds concurrent streaming restic dump
	// downloads from /snapshots/{snapId}/file. Excess requests get 429.
	MaxConcurrentSnapshotDumps = 3
)

// Restic is the subset of *core.Runner used by the control plane. It is an
// interface so tests can run without a restic binary.
type Restic interface {
	Init(ctx context.Context, repo core.Repository, opts core.InitOptions) (*core.InitResult, error)
	VerifyExisting(ctx context.Context, repo core.Repository, options ...core.VerifyOptions) (*core.VerifyResult, error)
	Snapshots(ctx context.Context, repo core.Repository, opts core.SnapshotsOptions) (*core.SnapshotsResult, error)
	Backup(ctx context.Context, repo core.Repository, opts core.BackupOptions) (*core.BackupResult, error)
	Check(ctx context.Context, repo core.Repository, opts core.CheckOptions) (*core.CheckResult, error)
	Copy(ctx context.Context, opts core.CopyOptions) (*core.CopyResult, error)
	KeyPasswd(ctx context.Context, repo core.Repository, opts core.KeyPasswdOptions) (*core.KeyPasswdResult, error)
}

var _ Restic = (*core.Runner)(nil)

// InvalidateFunc drops cached protocol state for a repository, e.g. the
// restserver handler cache. It is called after a repository is created, renamed,
// moved or deleted.
type InvalidateFunc func(name string)

// Config configures a Server.
type Config struct {
	// Store is the persistence layer (required).
	Store *store.Store
	// Restic runs restic commands (required); *core.Runner satisfies it.
	Restic Restic
	// Events is the run event bus. A fresh bus is created when nil.
	Events *core.EventBus
	// InvalidateRepository evicts cached restserver handlers. Optional.
	InvalidateRepository InvalidateFunc
	// Jobs starts and resolves job runs. Optional in lightweight
	// embedders; cmd/server wires the real engine.
	Jobs JobRuntime
	// Schedules receives hot schedule changes. Optional until the scheduler starts.
	Schedules ScheduleNotifier
	// Hooks performs synchronous hook tests. Optional.
	Hooks HookTester
	// GitSyncs executes GitOps plans and applies triggered by HTTP or webhooks.
	// Optional: when nil, plan/apply endpoints report that GitOps is unavailable.
	GitSyncs GitSyncEngine
	// SyncWorkspaceCleaner removes a deleted sync's Git working tree. Optional.
	SyncWorkspaceCleaner SyncWorkspaceCleaner
	// Syncs receives hot GitOps poller changes after sync create/update/delete.
	Syncs SyncNotifier
	// PublicURL is the optional public base URL used to render webhook URLs.
	PublicURL string
	// AgentHub manages remote Agent WebSocket connections and remote runs.
	// Optional: when nil, backups run on the Server host.
	AgentHub *agenthub.Hub
	// SnapshotCache caches per-repository snapshot counts and latest snapshot
	// data. A fresh cache with core.DefaultSnapshotCacheTTL is created when nil.
	SnapshotCache *core.SnapshotCache
	// RepoDir is the default directory for managed local repositories. It is
	// exposed by GET /api/v1/state for the init preflight UI.
	RepoDir string
	// DataDir is Drey's data directory (DREY_DATA_DIR). Source validation uses
	// it to reject self-backups that contain Drey state.
	DataDir string
	// AllowInitNonemptyDir allows declarative repository onboarding to run
	// restic init on an existing non-empty directory that is not a restic
	// repository, provided the caller confirms the repository name. It is
	// loaded from DREY_ALLOW_INIT_NONEMPTY_DIR / --allow-init-nonempty-dir.
	AllowInitNonemptyDir bool
	// GitOpsOnly enables strict GitOps-only mode (DREY_GITOPS_ONLY=true):
	// direct mutating API/UI writes to repositories, sources, and backups
	// return 403 gitops_only_mode, and GitOps syncs auto-apply when
	// conflict-free.
	GitOpsOnly bool
	// BrowseRoots optionally restricts GET /api/v1/fs/tree to these absolute
	// directories (DREY_BROWSE_ROOTS). Empty defaults to "/".
	BrowseRoots []string
	// DefaultSourceDir is the default starting directory for GET /api/v1/fs/tree
	// when no path query parameter is given (DREY_DEFAULT_SOURCE_DIR). Empty
	// defaults to "/".
	DefaultSourceDir string
	// RestoreUID and RestoreGID optionally set the numeric UID/GID applied
	// recursively after a successful restore (DREY_RESTORE_UID / DREY_RESTORE_GID).
	// Both must be set to positive integers to enable ownership updates.
	RestoreUID *int
	RestoreGID *int
	// Version is reported by GET /api/v1/version.
	Version string
	// SpecVersion is the OpenAPI info.version. Defaults to "1.0.0" so the
	// generated document (and its golden file) does not change with the build.
	SpecVersion string
	// SetupToken optionally gates first-run owner setup. It is loaded by the
	// caller from DREY_SETUP_TOKEN and only kept here as a SHA-256 hash.
	SetupToken string
	// TrustedProxies lists the peers allowed to assert X-Forwarded-Proto.
	// Empty/nil preserves the loopback-only default so tests remain backward
	// compatible without injecting trusted configuration.
	TrustedProxies []netip.Prefix
	// Logger receives operational logs. A discard logger is used when nil.
	Logger *slog.Logger
	// ShutdownTimeout bounds Close. Defaults to DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
	// SnapshotRefreshInterval enables the low-frequency silent background
	// refresh of cached repository snapshot lists. Zero disables it (tests).
	SnapshotRefreshInterval time.Duration
	// MaxConcurrentBackupsEnv carries the parsed DREY_MAX_CONCURRENT_BACKUPS
	// override. Non-nil locks the limit to *value and disables UI changes.
	MaxConcurrentBackupsEnv *int
	// ResticVersion is the startup-probed restic version string.
	ResticVersion string
	// HookAllowedHosts is the effective DREY_HOOK_ALLOWED_HOSTS policy.
	HookAllowedHosts hooks.AllowedHosts
}

// Server is the control plane handler.
type Server struct {
	store                *store.Store
	restic               Restic
	events               *core.EventBus
	invalidate           InvalidateFunc
	jobs                 JobRuntime
	schedules            ScheduleNotifier
	hooks                HookTester
	gitSyncs             GitSyncEngine
	syncCleanup          SyncWorkspaceCleaner
	syncs                SyncNotifier
	publicURL            string
	webhookDeliveries    *webhookDeliveryCache
	webhookNow           func() time.Time
	agents               *agenthub.Hub
	snapshotCache        *core.SnapshotCache
	snapshotLoads        *snapshotFlightGroup
	repoDir              string
	dataDir              string
	dumpSem              chan struct{}
	allowInitNonemptyDir bool
	gitopsOnly           bool
	browseRoots          []string
	browseRootsReal      []string
	browseRootsExplicit  bool
	defaultSourceDir     string
	restoreUID           *int
	restoreGID           *int
	// chownFn is injected only in tests before serving requests and is immutable
	// at runtime.
	chownFn              restoreChownFunc
	version              string
	specVersion          string
	setupTokenHash       [32]byte
	setupTokenConfigured bool
	trustedProxies       []netip.Prefix
	crossOrigin          *http.CrossOriginProtection
	loginLimiter         *loginRateLimiter
	authMu               sync.Mutex
	logger               *slog.Logger
	shutdownTimeout      time.Duration
	backupLimiter        *core.BackupLimiter
	maxConcurrentEnv     *int
	resticVersion        string
	startedAt            time.Time
	hookAllowedHosts     hooks.AllowedHosts
	notificationHooks    *hooks.Dispatcher

	routerOnce sync.Once
	router     http.Handler
	humaAPI    huma.API

	baseCtx   context.Context
	cancelAll context.CancelFunc

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	closed  bool
	wg      sync.WaitGroup
}

// New validates the configuration and returns a Server.
func New(cfg Config) (*Server, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("api: Config.Store is required")
	case cfg.Restic == nil:
		return nil, errors.New("api: Config.Restic is required")
	}
	if cfg.Events == nil {
		cfg.Events = core.NewEventBus()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = DefaultShutdownTimeout
	}
	if cfg.SpecVersion == "" {
		cfg.SpecVersion = "1.0.0"
	}
	if cfg.SnapshotCache == nil {
		cfg.SnapshotCache = core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, time.Now)
	}
	browseRoots, browseRootsReal, browseRootsExplicit, err := normalizeBrowseRoots(cfg.BrowseRoots)
	if err != nil {
		return nil, fmt.Errorf("api: %w", err)
	}
	defaultSourceDir, err := NormalizeDefaultSourceDir(cfg.DefaultSourceDir)
	if err != nil {
		return nil, fmt.Errorf("api: %w", err)
	}
	restoreUID, restoreGID, err := validateRestoreOwnerConfig(cfg.RestoreUID, cfg.RestoreGID)
	if err != nil {
		return nil, fmt.Errorf("api: %w", err)
	}
	for _, prefix := range cfg.TrustedProxies {
		if !prefix.IsValid() {
			return nil, fmt.Errorf("api: invalid trusted proxy prefix %q", prefix.String())
		}
	}
	if cfg.MaxConcurrentBackupsEnv == nil {
		if raw := strings.TrimSpace(os.Getenv("DREY_MAX_CONCURRENT_BACKUPS")); raw != "" {
			value, parseErr := strconv.Atoi(raw)
			if parseErr != nil || value < store.MinMaxConcurrentBackups || value > store.MaxMaxConcurrentBackups {
				return nil, fmt.Errorf("DREY_MAX_CONCURRENT_BACKUPS must be an integer between %d and %d, got %q",
					store.MinMaxConcurrentBackups, store.MaxMaxConcurrentBackups, raw)
			}
			cfg.MaxConcurrentBackupsEnv = &value
		}
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	setupHash := hashSetupToken(cfg.SetupToken)
	resticVersion := strings.TrimSpace(cfg.ResticVersion)
	if resticVersion == "" {
		resticVersion = "unknown"
	}
	hookMode := cfg.HookAllowedHosts
	if hookMode != hooks.AllowedHostsExternal && hookMode != hooks.AllowedHostsLoopback {
		if provider, ok := cfg.Hooks.(interface{ AllowedHosts() hooks.AllowedHosts }); ok {
			if provided := provider.AllowedHosts(); provided == hooks.AllowedHostsLoopback || provided == hooks.AllowedHostsExternal {
				hookMode = provided
			}
		}
	}
	if hookMode != hooks.AllowedHostsExternal && hookMode != hooks.AllowedHostsLoopback {
		if envMode, ok := hooks.AllowedHostsFromEnv(nil); ok {
			hookMode = envMode
		} else {
			hookMode = hooks.AllowedHostsExternal
		}
	}
	limiterLimit := 0
	if cfg.MaxConcurrentBackupsEnv != nil {
		limiterLimit = *cfg.MaxConcurrentBackupsEnv
	} else {
		storedLimit, limitErr := cfg.Store.GetMaxConcurrentBackups(context.Background())
		if limitErr != nil {
			return nil, fmt.Errorf("api: load max concurrent backups: %w", limitErr)
		}
		limiterLimit = storedLimit
	}
	var maxConcurrentEnv *int
	if cfg.MaxConcurrentBackupsEnv != nil {
		value := *cfg.MaxConcurrentBackupsEnv
		maxConcurrentEnv = &value
	}
	srv := &Server{
		store:                cfg.Store,
		restic:               cfg.Restic,
		events:               cfg.Events,
		invalidate:           cfg.InvalidateRepository,
		jobs:                 cfg.Jobs,
		schedules:            cfg.Schedules,
		hooks:                cfg.Hooks,
		gitSyncs:             cfg.GitSyncs,
		syncCleanup:          cfg.SyncWorkspaceCleaner,
		syncs:                cfg.Syncs,
		publicURL:            strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/"),
		webhookDeliveries:    newWebhookDeliveryCache(webhookDeliveryTTL, webhookDeliveryMaxSize),
		webhookNow:           time.Now,
		agents:               cfg.AgentHub,
		snapshotCache:        cfg.SnapshotCache,
		snapshotLoads:        newSnapshotFlightGroup(),
		repoDir:              cfg.RepoDir,
		dataDir:              cfg.DataDir,
		dumpSem:              make(chan struct{}, MaxConcurrentSnapshotDumps),
		allowInitNonemptyDir: cfg.AllowInitNonemptyDir,
		gitopsOnly:           cfg.GitOpsOnly,
		browseRoots:          browseRoots,
		browseRootsReal:      browseRootsReal,
		browseRootsExplicit:  browseRootsExplicit,
		defaultSourceDir:     defaultSourceDir,
		restoreUID:           restoreUID,
		restoreGID:           restoreGID,
		chownFn:              defaultRestoreChown,
		version:              cfg.Version,
		specVersion:          cfg.SpecVersion,
		setupTokenHash:       setupHash,
		setupTokenConfigured: cfg.SetupToken != "",
		trustedProxies:       append([]netip.Prefix(nil), cfg.TrustedProxies...),
		crossOrigin:          http.NewCrossOriginProtection(),
		loginLimiter:         newLoginRateLimiter(loginRateLimit, loginRateWindow),
		logger:               cfg.Logger,
		shutdownTimeout:      cfg.ShutdownTimeout,
		backupLimiter:        core.NewBackupLimiter(limiterLimit),
		maxConcurrentEnv:     maxConcurrentEnv,
		resticVersion:        resticVersion,
		startedAt:            time.Now(),
		hookAllowedHosts:     hookMode,
		notificationHooks: hooks.NewDispatcher(nil,
			hooks.WithAllowedHosts(hookMode),
			hooks.WithTimeout(10*time.Second),
			hooks.WithLogger(cfg.Logger)),
		baseCtx:   baseCtx,
		cancelAll: cancel,
		cancels:   make(map[string]context.CancelFunc),
	}
	if cfg.SnapshotRefreshInterval > 0 {
		srv.wg.Add(1)
		go srv.snapshotRefreshLoop(cfg.SnapshotRefreshInterval)
	}
	return srv, nil
}

// Router builds the HTTP handler for /healthz, /api/v1 and the SSE stream.
// It is built once and cached, because the Huma adapter registers routes.
func (s *Server) Router() http.Handler {
	s.routerOnce.Do(func() {
		s.router = s.buildRouter()
	})
	return s.router
}

func (s *Server) buildRouter() http.Handler {
	r := chi.NewRouter()
	// accessLog is outermost so the recoverer runs inside the status recorder and
	// can see whether the response was already started.
	r.Use(s.accessLog)
	r.Use(s.recoverPanics)
	// Owner auth protects every /api/v1 path (JSON API, OpenAPI document and the
	// SSE stream). /healthz and the separately mounted /rest/ backend are not
	// affected. Cookie-authenticated mutating /api/v1 requests also pass through
	// Go's stdlib CrossOriginProtection; /hooks/* and /api/v1/agents/ws bypass it.
	r.Use(s.requireAdmin)
	r.Use(s.cookieCrossOriginProtection)
	r.Use(s.requireWritableDeclarativeMode)

	r.Get("/healthz", s.handleHealthz)
	// SSE is a streaming endpoint, not a JSON request/response operation, so it
	// stays a plain chi handler outside the Huma contract.
	r.Get(apiPrefix+"/runs/{runID}/events", s.handleRunEvents)
	// File/archive download streams a body, so it is a plain chi handler too. It
	// is still behind owner auth because it lives under /api/v1.
	r.Get(apiPrefix+"/repos/{repoID}/snapshots/{snapId}/file", s.handleDownloadSnapshotFile)
	r.Get(apiPrefix+"/repos/{repoID}/snapshots/{snapId}/archive", s.handleDownloadSnapshotFile)
	// Agent control-plane WebSocket is a plain chi handler outside the Huma JSON
	// contract. It authenticates with its own drey_ag_ Bearer token inside the Hub.
	r.Get(apiPrefix+"/agents/ws", s.handleAgentWS)
	// Inbound Git webhooks are mounted independently from /api/v1 and therefore
	// never use the admin bearer token. Each provider verifies its own signature
	// in constant time inside handleWebhook.
	r.Post("/hooks/{provider}/sync/{idOrName}", s.handleWebhook)

	config := huma.DefaultConfig("Drey control plane API", s.specVersion)
	config.OpenAPI.Info.Description = "Drey control plane. Repository passwords are always masked as *** and " +
		"Agent and API tokens are only returned once, on creation. Once the owner account is initialized, " +
		"every /api/v1 request requires the HttpOnly drey_session cookie or an Authorization: Bearer owner " +
		"session / drey_pat_ personal access token, except the public auth endpoints and this document."
	config.OpenAPIPath = apiPrefix + "/openapi"
	config.DocsPath = "/docs"
	config.SchemasPath = "" // schemas are inlined into the document
	jsonFormat := huma.Format{
		Marshal: func(w io.Writer, v any) error {
			data, err := json.Marshal(v)
			if err != nil {
				return err
			}
			_, err = w.Write(data)
			return err
		},
		// Keep rejecting unknown request fields, as the hand-written handlers did
		// before the Huma migration. Huma resolves `application/problem+json`
		// through the structured-syntax suffix, i.e. the "json" alias below.
		Unmarshal: strictJSONUnmarshal,
	}
	config.Formats = map[string]huma.Format{
		"application/json": jsonFormat,
		"json":             jsonFormat,
	}
	config.OpenAPI.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearerAuth": {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "drey_pat_ personal access token or owner session token",
			Description:  "Owner personal API token (drey_pat_) or owner session token; owner sessions are also accepted via the HttpOnly drey_session cookie.",
		},
	}
	config.OpenAPI.Security = []map[string][]string{{"bearerAuth": {}}}

	// Huma echoes request values in validation errors (errors[].value). Handlers
	// carry plaintext repository passwords, so those values must be stripped
	// before any other transformer (the schema-link transformer rewrites the
	// error body into a map) and before serialization.
	config.Transformers = append([]huma.Transformer{redactValidationValues}, config.Transformers...)

	s.humaAPI = humachi.New(r, config)
	s.registerAuthOperations(s.humaAPI)
	s.registerRunLogOperations(s.humaAPI)
	s.registerBackupPauseOperations(s.humaAPI)
	s.registerNotificationOperations(s.humaAPI)
	s.registerSystemSettingsOperations(s.humaAPI)
	s.registerSopsKeyOperations(s.humaAPI)
	s.registerOperations(s.humaAPI)
	s.registerActivityOperations(s.humaAPI)
	s.registerAllSnapshotsOperation(s.humaAPI)
	s.registerCheckOperation(s.humaAPI)
	s.registerCopyOperation(s.humaAPI)
	s.registerMaintenanceOperations(s.humaAPI)
	s.registerM3Operations(s.humaAPI)
	s.registerYAMLOperations(s.humaAPI)
	s.registerSourceOperations(s.humaAPI)
	s.registerFSOperations(s.humaAPI)
	s.registerAgentsOperations(s.humaAPI)
	s.registerGitProviderOperations(s.humaAPI)
	s.registerSyncOperations(s.humaAPI)
	s.registerAuditOperations(s.humaAPI)
	return r
}

// OpenAPIJSON returns the deterministic OpenAPI 3.1 document served at
// GET /api/v1/openapi.json. The golden test in openapi_test.go compares it with
// internal/api/openapi.json so schema drift is a test failure.
func (s *Server) OpenAPIJSON() ([]byte, error) {
	_ = s.Router() // ensure the Huma API exists
	document, err := json.MarshalIndent(s.humaAPI.OpenAPI(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(document, '\n'), nil
}

// Close cancels every background run started by this server and waits for them
// to persist their final state. It is safe to call more than once.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancels := make([]context.CancelFunc, 0, len(s.cancels))
	for _, cancel := range s.cancels {
		cancels = append(cancels, cancel)
	}
	s.mu.Unlock()

	s.cancelAll()
	for _, cancel := range cancels {
		cancel()
	}
	if closer, ok := s.gitSyncs.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	if s.notificationHooks != nil {
		_ = s.notificationHooks.Close()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(s.shutdownTimeout):
		s.logger.Warn("shutdown timeout while waiting for background runs")
	}
}

// Events returns the run event bus used by this server.
func (s *Server) Events() *core.EventBus { return s.events }

// BackupLimiter returns the shared global backup concurrency limiter.
func (s *Server) BackupLimiter() *core.BackupLimiter { return s.backupLimiter }

// SnapshotCache returns the per-repository snapshot cache used by the server.
func (s *Server) SnapshotCache() *core.SnapshotCache { return s.snapshotCache }

// --- handlers: health & version --------------------------------------------

type healthResponse struct {
	Status string `json:"status"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

type versionResponse struct {
	Component string `json:"component"`
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, versionResponse{
		Component: "drey-server",
		Version:   s.version,
		GoVersion: runtime.Version(),
	})
}

// --- shared helpers ---------------------------------------------------------

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error errorBody `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		// The response is already partially written; nothing safe to add.
		return
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: errorBody{Code: code, Message: message}})
}

// writeStoreError maps persistence errors onto HTTP responses. Store messages
// name columns, never row values, so they are safe to return for 4xx statuses.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, store.ErrBusy):
		writeError(w, http.StatusServiceUnavailable, "database_busy", "database is busy, retry later")
	case errors.Is(err, store.ErrNoSecretKey):
		writeError(w, http.StatusInternalServerError, "internal_error", "secret key is not configured")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// sanitizeSecret replaces every occurrence of the given secrets and known
// credential shapes via the unified internal/redact package.
func sanitizeSecret(text string, secrets ...[]byte) string {
	return redact.SecretsBytes(text, secrets...)
}

func (s *Server) invalidateRepo(name string) {
	if s.invalidate != nil && name != "" {
		s.invalidate(name)
	}
}

// statusRecorder captures the response status for the access log.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Written reports whether a header or body has been written already.
func (r *statusRecorder) Written() bool { return r.status != 0 }

// Flush keeps SSE streaming working through the recorder.
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Hijack lets the WebSocket upgrade take over the connection while still
// passing through the status recorder.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("api: response writer does not support hijacking")
	}
	if r.status == 0 {
		r.status = http.StatusSwitchingProtocols
	}
	return hijacker.Hijack()
}

// NewAccessLogMiddleware returns an HTTP middleware that logs requests using
// Drey's 5-level policy:
//   - ERROR: 5xx responses
//   - WARN:  401, 403, 429 responses
//   - TRACE: /healthz and static/SPA resource requests
//   - DEBUG: API (/api/*), webhook (/hooks/*), REST (/rest/*), and doc routes
//
// It deliberately never logs headers, query strings or bodies, and runs the
// request path through redact.Patterns before logging.
func NewAccessLogMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			recorder := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(recorder, r)
			status := recorder.status
			if status == 0 {
				status = http.StatusOK
			}
			level := logging.HTTPRequestLevel(r.URL.Path, status)
			if !logger.Enabled(r.Context(), level) {
				return
			}
			logger.Log(r.Context(), level, "http request",
				"method", r.Method,
				"path", redact.Patterns(r.URL.Path),
				"status", status,
				"bytes", recorder.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}

// accessLog logs method, path, status and duration using Drey's 5-level policy.
// It deliberately never logs headers, query strings or bodies, so passwords and
// tokens cannot leak.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return NewAccessLogMiddleware(s.logger)(next)
}

// recoverPanics turns a handler panic into a generic 500 response.
//
// It deliberately never logs, renders or re-panics the panic value and never
// prints a stack trace: handlers call restic while holding the plaintext
// repository password, and a panic value can embed it. Only the method and path
// reach the log, which cannot contain secrets.
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("panic while serving request (details withheld to avoid leaking secrets)",
					"method", r.Method, "path", r.URL.Path)
				if state, ok := w.(interface{ Written() bool }); ok && state.Written() {
					return
				}
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// redactValidationValues removes the request values Huma echoes back in its
// ErrorModel (errors[].value) for 400/422 responses. Error messages and the
// generated schema stay intact; only the echoed values are dropped, because a
// malformed repository request can contain the plaintext repository password.
func redactValidationValues(_ huma.Context, _ string, body any) (any, error) {
	switch model := body.(type) {
	case *huma.ErrorModel:
		clearErrorValues(model)
		return model, nil
	case huma.ErrorModel:
		clearErrorValues(&model)
		return model, nil
	default:
		return body, nil
	}
}

func clearErrorValues(model *huma.ErrorModel) {
	if model == nil {
		return
	}
	for _, detail := range model.Errors {
		if detail != nil {
			detail.Value = nil
		}
	}
}
