package sync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	stdsync "sync"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/gitops/git"
	"github.com/haiquand/drey/internal/gitops/sops"
	"github.com/haiquand/drey/internal/store"
)

// Puller fetches a sync's Git working tree. *git.Puller satisfies it; tests can
// inject a local-directory implementation.
type Puller interface {
	Sync(ctx context.Context, req git.PullRequest) (git.PullResult, error)
}

// RepoInitFunc initializes a restic repository at repo.Location using the
// transient plaintext repo.Password. Wave 3 wires this to core.Runner.Init.
type RepoInitFunc func(ctx context.Context, repo core.Repository) error

// RepoVerifyFunc verifies an existing restic repository password. Wave 3 wires
// this to core.Runner.VerifyExisting.
type RepoVerifyFunc func(ctx context.Context, repo core.Repository) error

// RepoChangedFunc is invoked after a repository is created, updated or
// detached so callers can invalidate snapshot caches. repoID is the deleted or
// mutated repository's id; it remains valid after deletion when looking up the
// repository by name would no longer work.
type RepoChangedFunc func(ctx context.Context, repoName, repoID string)

// ScheduleChangedFunc is invoked after backups or jobs change so callers can
// reload the cron scheduler.
type ScheduleChangedFunc func(ctx context.Context)

// RepoInitOptionsFunc initializes a repository with explicit core.InitOptions
// (for example CopyChunkerParamsFrom).
type RepoInitOptionsFunc func(ctx context.Context, repo core.Repository, opts core.InitOptions) error

// Engine computes plans and applies GitOps convergence for git_syncs.
type Engine struct {
	store *store.Store
	now   func() time.Time

	puller                  Puller
	dataDir                 string
	allowLocalRepos         bool
	allowInitNonEmptyDir    bool
	gitopsOnly              bool
	sopsOptions             sops.Options
	logger                  *slog.Logger
	repoInitializer         RepoInitFunc
	repoInitializerWithOpts RepoInitOptionsFunc
	repoVerifier            RepoVerifyFunc
	onRepoChanged           RepoChangedFunc
	onScheduleChanged       ScheduleChangedFunc

	locksMu stdsync.Mutex
	locks   map[string]*stdsync.Mutex

	applies applyCoordinator

	lifecycleMu     stdsync.Mutex
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	lifecycleClosed bool
	refreshWG       stdsync.WaitGroup
}

// Option customises an Engine.
type Option func(*Engine)

// WithPuller sets the Git puller implementation.
func WithPuller(puller Puller) Option {
	return func(e *Engine) { e.puller = puller }
}

// WithDataDir configures a default *git.Puller rooted at dataDir when no
// explicit puller is supplied.
func WithDataDir(dataDir string) Option {
	return func(e *Engine) { e.dataDir = dataDir }
}

// WithAllowLocalRepos controls whether the default *git.Puller created when
// WithPuller is not provided accepts local filesystem paths and file:// URLs.
// It defaults to false (fail-closed).
func WithAllowLocalRepos(allow bool) Option {
	return func(e *Engine) { e.allowLocalRepos = allow }
}

// WithAllowInitNonEmptyDir controls whether non-empty non-restic repository
// directories may be initialized after exact repository-name confirmation.
func WithAllowInitNonEmptyDir(allow bool) Option {
	return func(e *Engine) { e.allowInitNonEmptyDir = allow }
}

// WithGitOpsOnly enables strict GitOps-only mode on the sync engine so pull
// and webhook triggers automatically apply conflict-free plans even when a
// sync's stored auto_apply flag is false. All safety guardrails (conflicts,
// non-empty directory warnings, delete confirmation / auto_apply_deletes, and
// managedBy protection) remain enforced.
func WithGitOpsOnly(enabled bool) Option {
	return func(e *Engine) { e.gitopsOnly = enabled }
}

// AutoApplyEnabled reports whether automated Apply is active for cfg, either
// because the sync explicitly enables auto_apply or because strict gitops_only
// mode is enabled. A nil cfg returns false.
func AutoApplyEnabled(cfg *store.GitSync, gitopsOnly bool) bool {
	if cfg == nil {
		return false
	}
	return cfg.AutoApply || gitopsOnly
}

// WithSopsOptions configures sops execution and environment lookup.
func WithSopsOptions(opts sops.Options) Option {
	return func(e *Engine) { e.sopsOptions = opts }
}

// WithLogger injects a logger used for DEBUG-level sanitized external exec
// traces in the default git puller and sops decryption. Nil disables tracing.
func WithLogger(logger *slog.Logger) Option {
	return func(e *Engine) { e.logger = logger }
}

// WithRepoInitializer configures restic init for newly initialized local or
// REST repositories.
func WithRepoInitializer(fn RepoInitFunc) Option {
	return func(e *Engine) { e.repoInitializer = fn }
}

// WithRepoInitializerWithOptions configures restic init with full
// core.InitOptions support (such as CopyChunkerParamsFrom).
func WithRepoInitializerWithOptions(fn RepoInitOptionsFunc) Option {
	return func(e *Engine) { e.repoInitializerWithOpts = fn }
}

// WithRepoVerifier configures password verification for attached local restic
// repositories.
func WithRepoVerifier(fn RepoVerifyFunc) Option {
	return func(e *Engine) { e.repoVerifier = fn }
}

// WithOnRepoChanged registers a repository mutation callback.
func WithOnRepoChanged(fn RepoChangedFunc) Option {
	return func(e *Engine) { e.onRepoChanged = fn }
}

// WithOnScheduleChanged registers a backup/job schedule mutation callback.
func WithOnScheduleChanged(fn ScheduleChangedFunc) Option {
	return func(e *Engine) { e.onScheduleChanged = fn }
}

// WithClock replaces the time source (useful for deterministic tests).
func WithClock(now func() time.Time) Option {
	return func(e *Engine) {
		if now != nil {
			e.now = now
		}
	}
}

// New creates a GitOps sync engine backed by st.
func New(st *store.Store, opts ...Option) (*Engine, error) {
	return NewEngine(st, opts...)
}

// NewEngine creates a GitOps sync engine backed by st.
func NewEngine(st *store.Store, opts ...Option) (*Engine, error) {
	if st == nil {
		return nil, errors.New("gitops sync: store is required")
	}
	engine := &Engine{
		store: st,
		now:   time.Now,
		locks: make(map[string]*stdsync.Mutex),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(engine)
		}
	}
	if engine.puller == nil && strings.TrimSpace(engine.dataDir) != "" {
		engine.puller = git.NewPuller(engine.dataDir, git.WithLogger(engine.logger), git.WithAllowLocalRepos(engine.allowLocalRepos))
	}
	engine.lifecycleCtx, engine.lifecycleCancel = context.WithCancel(context.Background())
	return engine, nil
}

func (e *Engine) lockFor(syncID string) *stdsync.Mutex {
	e.locksMu.Lock()
	defer e.locksMu.Unlock()
	if e.locks == nil {
		e.locks = make(map[string]*stdsync.Mutex)
	}
	lock := e.locks[syncID]
	if lock == nil {
		lock = &stdsync.Mutex{}
		e.locks[syncID] = lock
	}
	return lock
}

func (e *Engine) timestamp() time.Time {
	if e.now != nil {
		return e.now().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) loadSync(ctx context.Context, syncID string) (*store.GitSync, error) {
	id := strings.TrimSpace(syncID)
	if id == "" {
		return nil, fmt.Errorf("%w: sync id must not be empty", ErrValidation)
	}
	cfg, err := e.store.GetGitSyncByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("gitops sync: sync %q: %w", id, store.ErrNotFound)
		}
		return nil, err
	}
	return cfg, nil
}

func (e *Engine) persistSyncState(ctx context.Context, cfg *store.GitSync, params store.UpdateGitSyncParams) error {
	if _, err := e.store.UpdateGitSync(ctx, cfg.ID, params); err != nil {
		return fmt.Errorf("gitops sync: persist sync state: %w", err)
	}
	return nil
}

func (e *Engine) recordAudit(ctx context.Context, cfg *store.GitSync, action, trigger, actor string, status store.AuditStatus, detail map[string]any, errorMsg string, durationMs int64) error {
	if detail == nil {
		detail = map[string]any{}
	}
	if durationMs < 0 {
		durationMs = 0
	}
	if _, err := e.store.RecordAudit(ctx, store.RecordAuditParams{
		Actor:        defaultActor(actor, cfg),
		Action:       action,
		ResourceType: "git_sync",
		ResourceID:   cfg.ID,
		ResourceName: cfg.Name,
		Trigger:      trigger,
		Status:       status,
		Detail:       detail,
		ErrorMsg:     strings.TrimSpace(errorMsg),
		DurationMs:   durationMs,
	}); err != nil {
		return fmt.Errorf("gitops sync: record %s audit: %w", action, err)
	}
	return nil
}

func countDetail(counts PlanCounts) map[string]any {
	return map[string]any{
		"create":    counts.Create,
		"update":    counts.Update,
		"delete":    counts.Delete,
		"conflict":  counts.Conflict,
		"warning":   counts.Warning,
		"unchanged": counts.Unchanged,
	}
}
