package restserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// EphemeralTokenPrefix is the fixed prefix of run-scoped REST tokens minted in
// memory for remote Agent runs.
const EphemeralTokenPrefix = "drey_ep_"

const ephemeralTokenRandomBytes = 32

// ephemeralDummyHash is compared against for unknown tokens so the miss path
// costs the same comparison as a hit and does not leak token existence.
var ephemeralDummyHash = strings.Repeat("0", sha256.Size*2)

// EphemeralOption configures an EphemeralTokenStore.
type EphemeralOption func(*EphemeralTokenStore)

// WithEphemeralClock injects the clock used for token issuance and expiry. It
// exists for deterministic tests; production uses time.Now.
func WithEphemeralClock(now func() time.Time) EphemeralOption {
	return func(s *EphemeralTokenStore) {
		s.now = now
	}
}

// ephemeralTokenRecord is the in-memory state of one run-scoped token. Only the
// SHA-256 hash is kept; the plaintext is returned once by Issue and never
// stored. No field in this record is ever serialized or logged.
type ephemeralTokenRecord struct {
	hash       string
	runID      string
	agentID    string
	repoID     string
	repoName   string
	appendOnly bool
	issuedAt   time.Time
	expiresAt  time.Time
}

// EphemeralTokenStore holds short-lived REST tokens bound to a run, agent and
// repository entirely in memory. All methods are safe for concurrent use.
//
// The zero value is ready to use, but NewEphemeralTokenStore is preferred so an
// injectable clock can be supplied.
type EphemeralTokenStore struct {
	mu     sync.Mutex
	tokens map[string]*ephemeralTokenRecord
	now    func() time.Time
}

// NewEphemeralTokenStore creates an empty store.
func NewEphemeralTokenStore(opts ...EphemeralOption) *EphemeralTokenStore {
	s := &EphemeralTokenStore{tokens: make(map[string]*ephemeralTokenRecord)}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Issue mints a run-scoped token with prefix drey_ep_ and records it for ttl.
// The returned plaintext is the only copy: only its SHA-256 hash is retained.
func (s *EphemeralTokenStore) Issue(runID, agentID, repoID, repoName string, appendOnly bool, ttl time.Duration) (string, error) {
	if s == nil {
		return "", errors.New("restserver: ephemeral token store is nil")
	}
	runID = strings.TrimSpace(runID)
	agentID = strings.TrimSpace(agentID)
	repoID = strings.TrimSpace(repoID)
	repoName = strings.TrimSpace(repoName)
	switch {
	case runID == "":
		return "", errors.New("restserver: ephemeral token requires run id")
	case agentID == "":
		return "", errors.New("restserver: ephemeral token requires agent id")
	case repoID == "":
		return "", errors.New("restserver: ephemeral token requires repository id")
	case repoName == "":
		return "", errors.New("restserver: ephemeral token requires repository name")
	case ttl <= 0:
		return "", errors.New("restserver: ephemeral token ttl must be positive")
	}

	plaintext, hash, err := generateEphemeralToken()
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens == nil {
		s.tokens = make(map[string]*ephemeralTokenRecord)
	}
	now := s.clockLocked()
	s.pruneExpiredLocked(now)
	for {
		if _, exists := s.tokens[hash]; !exists {
			break
		}
		plaintext, hash, err = generateEphemeralToken()
		if err != nil {
			return "", err
		}
	}
	s.tokens[hash] = &ephemeralTokenRecord{
		hash:       hash,
		runID:      runID,
		agentID:    agentID,
		repoID:     repoID,
		repoName:   repoName,
		appendOnly: appendOnly,
		issuedAt:   now,
		expiresAt:  now.Add(ttl),
	}
	return plaintext, nil
}

// Authenticate validates a Basic Auth ephemeral token with a constant-time
// comparison. Unknown, revoked, expired or malformed tokens all return
// ErrUnauthenticated without distinguishing between them.
func (s *EphemeralTokenStore) Authenticate(_ context.Context, credentials Credentials) (*Principal, error) {
	if s == nil || credentials.Password == "" {
		return nil, ErrUnauthenticated
	}
	computed := hashEphemeralToken(credentials.Password)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockLocked()
	s.pruneExpiredLocked(now)

	record, ok := s.tokens[computed]
	if !ok {
		// Burn the comparison an existing token would cost.
		subtle.ConstantTimeCompare([]byte(ephemeralDummyHash), []byte(computed))
		return nil, ErrUnauthenticated
	}
	if subtle.ConstantTimeCompare([]byte(record.hash), []byte(computed)) != 1 {
		return nil, ErrUnauthenticated
	}
	if !now.Before(record.expiresAt) {
		delete(s.tokens, computed)
		return nil, ErrUnauthenticated
	}
	return &Principal{
		TokenID:    "ephemeral:" + record.hash[:16],
		RepoID:     record.repoID,
		AppendOnly: record.appendOnly,
	}, nil
}

// RevokeByRun immediately invalidates every ephemeral token issued for runID
// and returns how many tokens were removed.
func (s *EphemeralTokenStore) RevokeByRun(runID string) int {
	if s == nil {
		return 0
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for hash, record := range s.tokens {
		if record.runID == runID {
			delete(s.tokens, hash)
			removed++
		}
	}
	return removed
}

// RevokeByAgent immediately invalidates every ephemeral token issued for
// agentID and returns how many tokens were removed.
func (s *EphemeralTokenStore) RevokeByAgent(agentID string) int {
	if s == nil {
		return 0
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for hash, record := range s.tokens {
		if record.agentID == agentID {
			delete(s.tokens, hash)
			removed++
		}
	}
	return removed
}

// Cleanup removes tokens expired at now and returns how many were removed. A
// zero now uses the store's clock.
func (s *EphemeralTokenStore) Cleanup(now time.Time) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = s.clockLocked()
	}
	return s.pruneExpiredLocked(now)
}

// Len reports how many unexpired tokens are currently held. It is intended for
// diagnostics and tests.
func (s *EphemeralTokenStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(s.clockLocked())
	return len(s.tokens)
}

func (s *EphemeralTokenStore) clockLocked() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *EphemeralTokenStore) pruneExpiredLocked(now time.Time) int {
	removed := 0
	for hash, record := range s.tokens {
		if !now.Before(record.expiresAt) {
			delete(s.tokens, hash)
			removed++
		}
	}
	return removed
}

func generateEphemeralToken() (plaintext, hash string, err error) {
	random := make([]byte, ephemeralTokenRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return "", "", fmt.Errorf("restserver: generate ephemeral token: %w", err)
	}
	plaintext = EphemeralTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	return plaintext, hashEphemeralToken(plaintext), nil
}

func hashEphemeralToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

var _ Authenticator = (*EphemeralTokenStore)(nil)
