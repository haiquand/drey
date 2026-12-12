package restserver

import (
	"context"
	"errors"
	"strings"

	"github.com/haiquand/drey/internal/store"
)

// StoreAdapter implements Authenticator and RepoStore on top of internal/store.
//
// It is the only bridge between the REST layer and persistence: the handler
// depends on the interfaces above, so tests can run without SQLite while
// production wires the real store here.
type StoreAdapter struct {
	store *store.Store
}

// NewStoreAdapter wraps a store.
func NewStoreAdapter(s *store.Store) *StoreAdapter {
	return &StoreAdapter{store: s}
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
	return &Principal{
		TokenID:    token.ID,
		RepoID:     token.RepoID,
		AppendOnly: token.AppendOnly,
	}, nil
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
