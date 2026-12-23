package restserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/haiquand/drey/internal/store"
)

const (
	// repoTokenTouchThrottle is the minimum interval between last_used_at
	// updates for one repository token.
	repoTokenTouchThrottle = time.Minute
	// repoTokenTouchTimeout bounds the detached database write.
	repoTokenTouchTimeout = 5 * time.Second
)

// StoreAdapterOption configures a StoreAdapter.
type StoreAdapterOption func(*StoreAdapter)

// WithStoreAdapterClock injects the clock used for token last_used_at
// throttling. It exists for deterministic tests; production uses time.Now.
func WithStoreAdapterClock(now func() time.Time) StoreAdapterOption {
	return func(a *StoreAdapter) {
		if now != nil {
			a.now = now
		}
	}
}

// WithStoreAdapterLogger sets the logger used for swallowed refresh errors.
func WithStoreAdapterLogger(logger *slog.Logger) StoreAdapterOption {
	return func(a *StoreAdapter) {
		if logger != nil {
			a.logger = logger
		}
	}
}

// StoreAdapter implements Authenticator and RepoStore on top of internal/store.
//
// It is the only bridge between the REST layer and persistence: the handler
// depends on the interfaces above, so tests can run without SQLite while
// production wires the real store here.
type StoreAdapter struct {
	store   *store.Store
	now     func() time.Time
	timeout time.Duration
	logger  *slog.Logger

	mu        sync.Mutex
	lastTouch map[string]time.Time
}

// NewStoreAdapter wraps a store.
func NewStoreAdapter(s *store.Store, opts ...StoreAdapterOption) *StoreAdapter {
	a := &StoreAdapter{
		store:     s,
		now:       time.Now,
		timeout:   repoTokenTouchTimeout,
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		lastTouch: make(map[string]time.Time),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	return a
}

// Authenticate treats the Basic Auth password as an Agent token and verifies it
// with the store's constant-time hash comparison. The username is advisory: the
// token hash alone decides which repository and mode are granted.
//
// Invalid and revoked tokens are both reported as ErrUnauthenticated, and the
// plaintext token is never included in an error or a log line.
func (a *StoreAdapter) Authenticate(ctx context.Context, credentials Credentials) (*Principal, error) {
	if strings.TrimSpace(credentials.Password) == "" {
		return nil, ErrUnauthenticated
	}
	token, err := a.store.VerifyRepoToken(ctx, credentials.Password)
	if err != nil {
		// Deliberately collapse every failure (unknown token, revoked token,
		// database error) into a single sentinel: the client learns nothing and
		// the error text carries no credential material.
		return nil, ErrUnauthenticated
	}
	a.scheduleTouch(token.ID)
	return &Principal{
		TokenID:    token.ID,
		RepoID:     token.RepoID,
		AppendOnly: token.AppendOnly,
	}, nil
}

// scheduleTouch refreshes repo_tokens.last_used_at asynchronously when the
// in-memory per-token throttle window has elapsed. It never blocks or fails
// authentication and never logs credential material.
func (a *StoreAdapter) scheduleTouch(tokenID string) {
	if a == nil || a.store == nil || tokenID == "" {
		return
	}
	nowFn := a.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	a.mu.Lock()
	if len(a.lastTouch) > 1024 {
		for id, at := range a.lastTouch {
			if now.Sub(at) >= repoTokenTouchThrottle {
				delete(a.lastTouch, id)
			}
		}
	}
	if last, ok := a.lastTouch[tokenID]; ok && now.Sub(last) < repoTokenTouchThrottle {
		a.mu.Unlock()
		return
	}
	a.lastTouch[tokenID] = now
	a.mu.Unlock()

	timeout := a.timeout
	if timeout <= 0 {
		timeout = repoTokenTouchTimeout
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				a.log().Error("repository token last_used_at update panicked")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := a.store.TouchRepoTokenLastUsed(ctx, tokenID, now); err != nil {
			a.log().Warn("repository token last_used_at update failed", "token_id", tokenID, "error", err)
		}
	}()
}

func (a *StoreAdapter) log() *slog.Logger {
	if a != nil && a.logger != nil {
		return a.logger
	}
	return slog.Default()
}

// LookupRepository resolves a repository by its unique name. A missing
// repository is reported as ErrRepositoryNotFound so the handler can answer it
// exactly like a token that belongs to another repository.
func (a *StoreAdapter) LookupRepository(ctx context.Context, name string) (*Repo, error) {
	repository, err := a.store.GetRepositoryByName(ctx, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrRepositoryNotFound
		}
		return nil, err
	}
	return &Repo{
		ID:       repository.ID,
		Name:     repository.Name,
		Type:     string(repository.Type),
		Location: repository.Location,
	}, nil
}

var (
	_ Authenticator = (*StoreAdapter)(nil)
	_ RepoStore     = (*StoreAdapter)(nil)
)
