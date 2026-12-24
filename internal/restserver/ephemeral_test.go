package restserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// testClock is a concurrency-safe injectable clock for deterministic expiry
// tests without sleeps.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{now: start}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func TestEphemeralTokenStoreIssueAndAuthenticate(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := newTestClock(start)
	store := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	ctx := context.Background()

	readWrite, err := store.Issue("run-1", "agent-1", "repo-1", "prod", false, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue(read-write) error = %v", err)
	}
	if !strings.HasPrefix(readWrite, EphemeralTokenPrefix) {
		t.Fatalf("issued token = %q, want prefix %q", readWrite, EphemeralTokenPrefix)
	}
	if len(readWrite) <= len(EphemeralTokenPrefix) {
		t.Fatalf("issued token %q has no random suffix", readWrite)
	}

	appendOnly, err := store.Issue("run-2", "agent-2", "repo-2", "staging", true, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue(append-only) error = %v", err)
	}
	if readWrite == appendOnly {
		t.Fatal("two issued tokens are identical")
	}

	tests := []struct {
		name       string
		token      string
		repoID     string
		appendOnly bool
	}{
		{name: "read-write", token: readWrite, repoID: "repo-1", appendOnly: false},
		{name: "append-only", token: appendOnly, repoID: "repo-2", appendOnly: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			principal, err := store.Authenticate(ctx, Credentials{Username: "agent", Password: tc.token})
			if err != nil {
				t.Fatalf("Authenticate() error = %v", err)
			}
			if principal == nil {
				t.Fatal("Authenticate() principal = nil")
			}
			if principal.RepoID != tc.repoID {
				t.Fatalf("RepoID = %q, want %q", principal.RepoID, tc.repoID)
			}
			if principal.AppendOnly != tc.appendOnly {
				t.Fatalf("AppendOnly = %t, want %t", principal.AppendOnly, tc.appendOnly)
			}
			if principal.TokenID == "" {
				t.Fatal("TokenID = empty")
			}
			rendered := fmt.Sprintf("%+v", principal)
			if strings.Contains(rendered, tc.token) || strings.Contains(rendered, tc.token[:len(EphemeralTokenPrefix)]) {
				t.Fatalf("principal exposes token material: %q", rendered)
			}
		})
	}

	// Username is advisory; only the password token decides access.
	principal, err := store.Authenticate(ctx, Credentials{Username: "anything", Password: readWrite})
	if err != nil || principal == nil || principal.RepoID != "repo-1" {
		t.Fatalf("Authenticate(advisory username) = %+v, %v", principal, err)
	}

	invalid := map[string]string{
		"empty":          "",
		"whitespace":     "   ",
		"unknown prefix": "drey_rp_" + strings.Repeat("a", 43),
		"unknown token":  "drey_ep_" + strings.Repeat("a", 43),
		"append suffix":  readWrite + "x",
		"truncated":      readWrite[:len(readWrite)-1],
	}
	for name, token := range invalid {
		t.Run("invalid/"+name, func(t *testing.T) {
			principal, err := store.Authenticate(ctx, Credentials{Password: token})
			if !errors.Is(err, ErrUnauthenticated) || err != ErrUnauthenticated {
				t.Fatalf("Authenticate() error = %v, want exact ErrUnauthenticated", err)
			}
			if principal != nil {
				t.Fatalf("Authenticate() = %+v, want nil principal", principal)
			}
		})
	}

	// Only SHA-256 hashes are retained in memory: the plaintext must not appear
	// in the map keys or in any stored record field.
	store.mu.Lock()
	defer store.mu.Unlock()
	for hash, record := range store.tokens {
		if hash != hashEphemeralToken(readWrite) && hash != hashEphemeralToken(appendOnly) {
			t.Fatalf("unexpected map key %q", hash)
		}
		for _, value := range []string{hash, record.hash, record.runID, record.agentID, record.repoID, record.repoName} {
			for _, plaintext := range []string{readWrite, appendOnly} {
				if strings.Contains(value, plaintext) {
					t.Fatalf("stored value %q contains plaintext token", value)
				}
			}
		}
	}
	if _, ok := store.tokens[readWrite]; ok {
		t.Fatal("plaintext token used as map key")
	}
}

func TestEphemeralTokenStoreIssueValidation(t *testing.T) {
	t.Parallel()
	store := NewEphemeralTokenStore()
	tests := map[string]struct {
		runID, agentID, repoID, repoName string
		ttl                              time.Duration
	}{
		"empty run id":    {"", "agent", "repo", "prod", time.Minute},
		"blank run id":    {"   ", "agent", "repo", "prod", time.Minute},
		"empty agent id":  {"run", "", "repo", "prod", time.Minute},
		"empty repo id":   {"run", "agent", "", "prod", time.Minute},
		"empty repo name": {"run", "agent", "repo", "", time.Minute},
		"zero ttl":        {"run", "agent", "repo", "prod", 0},
		"negative ttl":    {"run", "agent", "repo", "prod", -time.Second},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			token, err := store.Issue(tc.runID, tc.agentID, tc.repoID, tc.repoName, false, tc.ttl)
			if err == nil {
				t.Fatalf("Issue() token = %q, want error", token)
			}
			if token != "" {
				t.Fatalf("Issue() token = %q, want empty", token)
			}
		})
	}
	if store.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 after rejected issues", store.Len())
	}

	var nilStore *EphemeralTokenStore
	if token, err := nilStore.Issue("run", "agent", "repo", "prod", false, time.Minute); err == nil || token != "" {
		t.Fatalf("nil Issue() = %q, %v, want error", token, err)
	}
	if principal, err := nilStore.Authenticate(context.Background(), Credentials{Password: "x"}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("nil Authenticate() = %+v, %v, want ErrUnauthenticated", principal, err)
	}
	if got := nilStore.RevokeByRun("run"); got != 0 {
		t.Fatalf("nil RevokeByRun() = %d, want 0", got)
	}
	if got := nilStore.RevokeByAgent("agent"); got != 0 {
		t.Fatalf("nil RevokeByAgent() = %d, want 0", got)
	}
	if got := nilStore.Cleanup(time.Now()); got != 0 {
		t.Fatalf("nil Cleanup() = %d, want 0", got)
	}
	if got := nilStore.Len(); got != 0 {
		t.Fatalf("nil Len() = %d, want 0", got)
	}
}

func TestEphemeralTokenStoreZeroValue(t *testing.T) {
	t.Parallel()
	var store EphemeralTokenStore
	token, err := store.Issue("run-1", "agent-1", "repo-1", "prod", true, time.Minute)
	if err != nil {
		t.Fatalf("zero-value Issue() error = %v", err)
	}
	principal, err := store.Authenticate(context.Background(), Credentials{Password: token})
	if err != nil || principal == nil || principal.RepoID != "repo-1" || !principal.AppendOnly {
		t.Fatalf("zero-value Authenticate() = %+v, %v", principal, err)
	}
}

func TestEphemeralTokenStoreRevocation(t *testing.T) {
	t.Parallel()
	store := NewEphemeralTokenStore()
	ctx := context.Background()

	issue := func(runID, agentID, repoID string) string {
		t.Helper()
		token, err := store.Issue(runID, agentID, repoID, "repo-"+repoID, false, time.Hour)
		if err != nil {
			t.Fatalf("Issue(%q, %q) error = %v", runID, agentID, err)
		}
		return token
	}
	run1Agent1 := issue("run-1", "agent-1", "repo-1")
	run1Agent2 := issue("run-1", "agent-2", "repo-2")
	run2Agent1 := issue("run-2", "agent-1", "repo-1")
	run2Agent2 := issue("run-2", "agent-2", "repo-2")

	assertAuth := func(token string, wantOK bool) {
		t.Helper()
		principal, err := store.Authenticate(ctx, Credentials{Password: token})
		if wantOK {
			if err != nil || principal == nil {
				t.Fatalf("Authenticate() = %+v, %v, want success", principal, err)
			}
			return
		}
		if err != ErrUnauthenticated || principal != nil {
			t.Fatalf("Authenticate() = %+v, %v, want ErrUnauthenticated", principal, err)
		}
	}

	if got := store.RevokeByRun("run-1"); got != 2 {
		t.Fatalf("RevokeByRun(run-1) = %d, want 2", got)
	}
	assertAuth(run1Agent1, false)
	assertAuth(run1Agent2, false)
	assertAuth(run2Agent1, true)
	assertAuth(run2Agent2, true)
	if got := store.RevokeByRun("run-1"); got != 0 {
		t.Fatalf("second RevokeByRun(run-1) = %d, want 0", got)
	}
	if got := store.RevokeByRun(""); got != 0 {
		t.Fatalf("RevokeByRun(empty) = %d, want 0", got)
	}

	if got := store.RevokeByAgent("agent-1"); got != 1 {
		t.Fatalf("RevokeByAgent(agent-1) = %d, want 1", got)
	}
	assertAuth(run2Agent1, false)
	assertAuth(run2Agent2, true)
	if got := store.RevokeByAgent("agent-1"); got != 0 {
		t.Fatalf("second RevokeByAgent(agent-1) = %d, want 0", got)
	}
	if got := store.RevokeByAgent("  "); got != 0 {
		t.Fatalf("RevokeByAgent(blank) = %d, want 0", got)
	}
	assertAuth(run2Agent2, true)

	if got := store.RevokeByAgent("agent-2"); got != 1 {
		t.Fatalf("RevokeByAgent(agent-2) = %d, want 1", got)
	}
	assertAuth(run2Agent2, false)
	if store.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 after all tokens revoked", store.Len())
	}
}

func TestEphemeralTokenStoreExpiryAndCleanup(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := newTestClock(start)
	store := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	ctx := context.Background()

	issue := func(runID string, ttl time.Duration) string {
		t.Helper()
		token, err := store.Issue(runID, "agent-1", "repo-1", "prod", false, ttl)
		if err != nil {
			t.Fatalf("Issue(%q, %v) error = %v", runID, ttl, err)
		}
		return token
	}
	short := issue("run-short", 10*time.Second)
	medium := issue("run-medium", 30*time.Second)
	long := issue("run-long", 2*time.Minute)

	// Just before expiry the token is still valid.
	clock.Advance(9 * time.Second)
	if principal, err := store.Authenticate(ctx, Credentials{Password: short}); err != nil || principal == nil {
		t.Fatalf("short token before expiry = %+v, %v", principal, err)
	}

	// Exactly at expiry the token is already invalid; the failed auth also
	// prunes expired entries lazily.
	clock.Advance(1 * time.Second)
	if principal, err := store.Authenticate(ctx, Credentials{Password: short}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("short token at expiry = %+v, %v, want ErrUnauthenticated", principal, err)
	}
	if got := store.Len(); got != 2 {
		t.Fatalf("Len() after short expiry = %d, want 2", got)
	}

	// Cleanup at the medium boundary removes only the expired token.
	clock.Advance(20 * time.Second)
	if got := store.Cleanup(clock.Now()); got != 1 {
		t.Fatalf("Cleanup(medium expiry) = %d, want 1", got)
	}
	if got := store.Cleanup(clock.Now()); got != 0 {
		t.Fatalf("second Cleanup() = %d, want 0", got)
	}
	if got := store.Len(); got != 1 {
		t.Fatalf("Len() after medium cleanup = %d, want 1", got)
	}
	if principal, err := store.Authenticate(ctx, Credentials{Password: medium}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("medium token after expiry = %+v, %v, want ErrUnauthenticated", principal, err)
	}
	if principal, err := store.Authenticate(ctx, Credentials{Password: long}); err != nil || principal == nil {
		t.Fatalf("long token before expiry = %+v, %v", principal, err)
	}

	// Issue prunes expired tokens automatically as well.
	clock.Advance(90 * time.Second) // long token now exactly expires
	replacement := issue("run-new", time.Minute)
	if got := store.Len(); got != 1 {
		t.Fatalf("Len() after Issue pruned expired tokens = %d, want 1", got)
	}
	if principal, err := store.Authenticate(ctx, Credentials{Password: long}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("long token at expiry = %+v, %v, want ErrUnauthenticated", principal, err)
	}
	if principal, err := store.Authenticate(ctx, Credentials{Password: replacement}); err != nil || principal == nil {
		t.Fatalf("replacement token = %+v, %v", principal, err)
	}

	// Zero-time Cleanup falls back to the injected clock.
	clock.Advance(time.Minute)
	if got := store.Cleanup(time.Time{}); got != 1 {
		t.Fatalf("Cleanup(zero) = %d, want 1", got)
	}
}

func TestEphemeralTokenStoreLenPrunesExpired(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := newTestClock(start)
	store := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	if _, err := store.Issue("run-expired", "agent-1", "repo-1", "prod", false, 10*time.Second); err != nil {
		t.Fatalf("Issue(expired) error = %v", err)
	}
	if _, err := store.Issue("run-live", "agent-1", "repo-1", "prod", false, time.Minute); err != nil {
		t.Fatalf("Issue(live) error = %v", err)
	}
	clock.Advance(10 * time.Second)
	if got := store.Len(); got != 1 {
		t.Fatalf("Len() after expiry = %d, want 1 (Len must prune expired tokens)", got)
	}
	store.mu.Lock()
	live := len(store.tokens)
	store.mu.Unlock()
	if live != 1 {
		t.Fatalf("stored token count = %d, want 1 after Len pruned expired entries", live)
	}
}

func TestEphemeralTokenStoreConcurrentAccess(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := newTestClock(start)
	store := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	ctx := context.Background()

	const (
		uniqueWorkers = 16
		sharedWorkers = 16
		iterations    = 40
	)
	errCh := make(chan error, uniqueWorkers*iterations*2)
	var wg sync.WaitGroup

	for w := 0; w < uniqueWorkers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			agentID := fmt.Sprintf("agent-unique-%d", w)
			runID := fmt.Sprintf("run-unique-%d", w)
			for i := 0; i < iterations; i++ {
				appendOnly := i%2 == 0
				token, err := store.Issue(runID, agentID, fmt.Sprintf("repo-%d", w), "prod", appendOnly, time.Hour)
				if err != nil {
					errCh <- fmt.Errorf("issue unique: %w", err)
					return
				}
				principal, err := store.Authenticate(ctx, Credentials{Password: token})
				if err != nil {
					errCh <- fmt.Errorf("auth unique: %w", err)
					return
				}
				if principal.RepoID != fmt.Sprintf("repo-%d", w) || principal.AppendOnly != appendOnly {
					errCh <- fmt.Errorf("unique principal mismatch: %+v", principal)
					return
				}
				if i%7 == 0 {
					store.RevokeByRun(runID)
				}
				if i%11 == 0 {
					store.RevokeByAgent(agentID)
				}
				if i%13 == 0 {
					store.Cleanup(clock.Now())
				}
			}
		}(w)
	}

	for w := 0; w < sharedWorkers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				token, err := store.Issue("shared-run", "shared-agent", "repo-shared", "prod", true, time.Hour)
				if err != nil {
					errCh <- fmt.Errorf("issue shared: %w", err)
					return
				}
				principal, err := store.Authenticate(ctx, Credentials{Password: token})
				if err != nil && !errors.Is(err, ErrUnauthenticated) {
					errCh <- fmt.Errorf("auth shared: %w", err)
					return
				}
				if err == nil && (principal == nil || principal.RepoID != "repo-shared" || !principal.AppendOnly) {
					errCh <- fmt.Errorf("shared principal mismatch: %+v", principal)
					return
				}
				if i%3 == 0 {
					store.RevokeByRun("shared-run")
				}
				if i%5 == 0 {
					store.RevokeByAgent("shared-agent")
				}
				_ = store.Len()
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}
