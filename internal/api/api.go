// Package api implements Drey's HTTP control plane: the /api/v1 JSON API that
// the web UI and operators use to manage repositories, Agent tokens, plans and
// runs, plus the SSE stream that reports run progress.
//
// Security rules enforced here:
//   - Repository passwords are never returned: every repository DTO reports the
//     constant mask "***", regardless of whether a password is stored.
//   - Agent tokens are returned exactly once, in the response to
//     POST /api/v1/repos/{id}/tokens. Listings only expose the prefix and a
//     fingerprint.
//   - Nothing in this package logs request headers or bodies, so credentials
//     cannot leak through the access log.
//
// The package depends on internal/store and a narrow Restic interface (satisfied
// by *core.Runner) and never imports a transport-specific package. Mounting the
// restic REST backend (/rest/...) is the caller's job: only cmd/server does it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

const (
	// MaxRequestBodyBytes bounds every JSON request body.
	MaxRequestBodyBytes = 1 << 20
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
)

// Restic is the subset of *core.Runner used by the control plane. It is an
// interface so tests can run without a restic binary.
type Restic interface {
	Init(ctx context.Context, repo core.Repository, opts core.InitOptions) (*core.InitResult, error)
	VerifyExisting(ctx context.Context, repo core.Repository, options ...core.VerifyOptions) (*core.VerifyResult, error)
	Snapshots(ctx context.Context, repo core.Repository, opts core.SnapshotsOptions) (*core.SnapshotsResult, error)
	Backup(ctx context.Context, repo core.Repository, opts core.BackupOptions) (*core.BackupResult, error)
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
	// Version is reported by GET /api/v1/version.
	Version string
	// Logger receives operational logs. A discard logger is used when nil.
	Logger *slog.Logger
	// ShutdownTimeout bounds Close. Defaults to DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
}

// Server is the control plane handler.
type Server struct {
	store           *store.Store
	restic          Restic
	events          *core.EventBus
	invalidate      InvalidateFunc
	version         string
	logger          *slog.Logger
	shutdownTimeout time.Duration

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
	baseCtx, cancel := context.WithCancel(context.Background())
	return &Server{
		store:           cfg.Store,
		restic:          cfg.Restic,
		events:          cfg.Events,
		invalidate:      cfg.InvalidateRepository,
		version:         cfg.Version,
		logger:          cfg.Logger,
		shutdownTimeout: cfg.ShutdownTimeout,
		baseCtx:         baseCtx,
		cancelAll:       cancel,
		cancels:         make(map[string]context.CancelFunc),
	}, nil
}

// Router builds the chi router serving /healthz and /api/v1.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	// accessLog is outermost so the recoverer runs inside the status recorder and
	// can see whether the response was already started.
	r.Use(s.accessLog)
	r.Use(s.recoverPanics)
	r.Get("/healthz", s.handleHealthz)
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/version", s.handleVersion)

		r.Get("/repos", s.handleListRepositories)
		r.Post("/repos", s.handleCreateRepository)
		r.Get("/repos/{repoID}", s.handleGetRepository)
		r.Patch("/repos/{repoID}", s.handleUpdateRepository)
		r.Delete("/repos/{repoID}", s.handleDeleteRepository)
		r.Get("/repos/{repoID}/snapshots", s.handleListSnapshots)
		r.Get("/repos/{repoID}/tokens", s.handleListTokens)
		r.Post("/repos/{repoID}/tokens", s.handleCreateToken)
		r.Delete("/repos/{repoID}/tokens/{tokenID}", s.handleRevokeToken)

		r.Get("/plans", s.handleListPlans)
		r.Post("/plans", s.handleCreatePlan)
		r.Get("/plans/{planID}", s.handleGetPlan)
		r.Patch("/plans/{planID}", s.handleUpdatePlan)
		r.Delete("/plans/{planID}", s.handleDeletePlan)
		r.Post("/plans/{planID}/backup", s.handleStartBackup)

		r.Get("/runs", s.handleListRuns)
		r.Get("/runs/{runID}", s.handleGetRun)
		r.Post("/runs/{runID}/cancel", s.handleCancelRun)
		r.Get("/runs/{runID}/events", s.handleRunEvents)
	})
	return r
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
	case errors.Is(err, store.ErrNoSecretKey):
		writeError(w, http.StatusInternalServerError, "internal_error", "secret key is not configured")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

// sanitizeSecret replaces every occurrence of the given secrets with the mask.
// Core sanitizes its own errors, but the API also sanitizes anything it renders
// or persists (restic stderr, run error messages, summary JSON) as defence in
// depth: a plaintext password must never leave this package.
func sanitizeSecret(text string, secrets ...[]byte) string {
	out := text
	for _, value := range secrets {
		if len(value) == 0 {
			continue
		}
		out = strings.ReplaceAll(out, string(value), maskedPassword)
	}
	return out
}

// writeResticError reports a restic failure caused by the request payload (for
// example a wrong password during attach).
func writeResticError(w http.ResponseWriter, err error, secrets ...[]byte) {
	writeResticErrorStatus(w, http.StatusUnprocessableEntity, err, secrets...)
}

// writeResticErrorStatus reports a restic failure with an explicit status.
func writeResticErrorStatus(w http.ResponseWriter, status int, err error, secrets ...[]byte) {
	message := strings.TrimSpace(sanitizeSecret(err.Error(), secrets...))
	if message == "" {
		message = "restic operation failed"
	}
	writeError(w, status, "restic_error", message)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	// Reject a second JSON document so trailing garbage cannot be ignored.
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON body: unexpected trailing data")
	}
	return nil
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

// accessLog logs method, path, status and duration. It deliberately never logs
// headers, query strings or bodies, so passwords and tokens cannot leak.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"bytes", recorder.bytes,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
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

func parseIntQuery(r *http.Request, key string, fallback, min, max int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	if value < min || value > max {
		return 0, fmt.Errorf("%s must be between %d and %d", key, min, max)
	}
	return value, nil
}
