package restserver

import (
	"context"
	"strings"
)

// ChainAuthenticator checks run-scoped ephemeral tokens first and falls back
// to the persistent RepoToken authenticator. Every authentication failure from
// either store collapses to ErrUnauthenticated so callers cannot tell whether
// a token was unknown, expired, revoked, malformed or meant for another store.
type ChainAuthenticator struct {
	ephemeral  *EphemeralTokenStore
	persistent Authenticator
}

// NewChainAuthenticator composes an EphemeralTokenStore with the persistent
// authenticator (typically *StoreAdapter). Either may be nil; a nil store is
// simply skipped.
func NewChainAuthenticator(ephemeral *EphemeralTokenStore, persistent Authenticator) *ChainAuthenticator {
	return &ChainAuthenticator{ephemeral: ephemeral, persistent: persistent}
}

// Authenticate validates credentials against the ephemeral store first and
// then the persistent store. Internal errors and nil principals are collapsed
// into ErrUnauthenticated and no credential material appears in any error.
func (c *ChainAuthenticator) Authenticate(ctx context.Context, credentials Credentials) (*Principal, error) {
	if c == nil || strings.TrimSpace(credentials.Password) == "" {
		return nil, ErrUnauthenticated
	}
	if c.ephemeral != nil {
		if principal, err := c.ephemeral.Authenticate(ctx, credentials); err == nil && principal != nil {
			return principal, nil
		}
	}
	if c.persistent != nil {
		if principal, err := c.persistent.Authenticate(ctx, credentials); err == nil && principal != nil {
			return principal, nil
		}
	}
	return nil, ErrUnauthenticated
}

var _ Authenticator = (*ChainAuthenticator)(nil)
