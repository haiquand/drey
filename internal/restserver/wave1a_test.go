package restserver

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type wave1aImplFixedStatusHandler struct{ status int }

func (h wave1aImplFixedStatusHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(h.status)
}

func TestWave1AImplSnapshotMutationCallbackOnlyOnSuccessfulSnapshotWrites(t *testing.T) {
	t.Parallel()
	handler := wave1aImplFixedStatusHandler{status: http.StatusOK}
	factory := &fakeFactory{handlers: map[bool]http.Handler{true: handler}}
	var mutated []string
	env := newTestEnv(t, func(o *Options) {
		o.HandlerFactory = factory
		o.OnSnapshotMutation = func(repoID string) { mutated = append(mutated, repoID) }
	})

	cases := []struct {
		name       string
		method     string
		target     string
		wantCalled bool
	}{
		{"POST snapshot", http.MethodPost, "/rest/" + testRepoName + "/snapshots/" + validBlobID, true},
		{"DELETE snapshot", http.MethodDelete, "/rest/" + testRepoName + "/snapshots/" + validBlobID, true},
		{"POST snapshot list", http.MethodPost, "/rest/" + testRepoName + "/snapshots/", true},
		{"GET snapshot", http.MethodGet, "/rest/" + testRepoName + "/snapshots/" + validBlobID, false},
		{"POST data", http.MethodPost, "/rest/" + testRepoName + "/data/" + validBlobID, false},
		{"DELETE locks", http.MethodDelete, "/rest/" + testRepoName + "/locks/" + validBlobID, false},
		{"DELETE config", http.MethodDelete, "/rest/" + testRepoName + "/config", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(mutated)
			rec := request(t, env.handler, tc.method, tc.target, rwToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			called := len(mutated) > before
			if called != tc.wantCalled {
				t.Fatalf("callback called = %v, want %v (mutated=%v)", called, tc.wantCalled, mutated)
			}
			if called && mutated[len(mutated)-1] != "repo-id" {
				t.Fatalf("callback repo id = %q, want repo-id", mutated[len(mutated)-1])
			}
		})
	}

	// Non-2xx results never invoke the callback.
	failing := newTestEnv(t, func(o *Options) {
		o.HandlerFactory = &fakeFactory{handlers: map[bool]http.Handler{true: wave1aImplFixedStatusHandler{status: http.StatusInternalServerError}}}
		o.OnSnapshotMutation = func(repoID string) { mutated = append(mutated, repoID) }
	})
	before := len(mutated)
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		rec := request(t, failing.handler, method, "/rest/"+testRepoName+"/snapshots/"+validBlobID, rwToken)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s failure status = %d, want 500", method, rec.Code)
		}
	}
	if len(mutated) != before {
		t.Fatalf("callback invoked on failure: %v", mutated)
	}
}

func TestWave1AImplStoreAdapterTouchesRepoTokenLastUsedThrottled(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepository(t, s, testRepoName, t.TempDir())
	tokenPlaintext := createTestToken(t, s, repository.ID, "agent-touch", true)
	token, err := s.VerifyRepoToken(ctx, tokenPlaintext)
	if err != nil {
		t.Fatalf("VerifyRepoToken() error = %v", err)
	}
	if token.LastUsedAt != nil {
		t.Fatalf("new token LastUsedAt = %v, want nil", token.LastUsedAt)
	}
	clock := newTestClock(time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC))
	adapter := NewStoreAdapter(s, WithStoreAdapterClock(clock.Now))

	waitLastUsed := func(want time.Time) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			got, err := s.GetRepoToken(ctx, token.ID)
			if err != nil {
				t.Fatalf("GetRepoToken() error = %v", err)
			}
			if got.LastUsedAt != nil && got.LastUsedAt.Equal(want) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		got, _ := s.GetRepoToken(ctx, token.ID)
		t.Fatalf("LastUsedAt = %v, want %v", got.LastUsedAt, want)
	}

	if _, err := adapter.Authenticate(ctx, Credentials{Password: tokenPlaintext}); err != nil {
		t.Fatalf("Authenticate(first) error = %v", err)
	}
	waitLastUsed(clock.Now())

	// Second use within 60s is throttled.
	clock.Advance(30 * time.Second)
	if _, err := adapter.Authenticate(ctx, Credentials{Password: tokenPlaintext}); err != nil {
		t.Fatalf("Authenticate(second) error = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	got, err := s.GetRepoToken(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(clock.Now().Add(-30*time.Second)) {
		t.Fatalf("LastUsedAt after throttled use = %v, want first timestamp", got.LastUsedAt)
	}

	// After 60s the timestamp refreshes.
	clock.Advance(31 * time.Second)
	if _, err := adapter.Authenticate(ctx, Credentials{Password: tokenPlaintext}); err != nil {
		t.Fatalf("Authenticate(third) error = %v", err)
	}
	waitLastUsed(clock.Now())
}

func TestWave1AImplEphemeralTokenNeverTouchesPersistentRepoToken(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepository(t, s, testRepoName, t.TempDir())
	persistentPlaintext := createTestToken(t, s, repository.ID, "agent", true)
	persistent, err := s.VerifyRepoToken(ctx, persistentPlaintext)
	if err != nil {
		t.Fatal(err)
	}
	ephemeral := NewEphemeralTokenStore()
	ephemeralToken, err := ephemeral.Issue("run-1", "agent-1", repository.ID, testRepoName, true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	chain := NewChainAuthenticator(ephemeral, NewStoreAdapter(s))
	if _, err := chain.Authenticate(ctx, Credentials{Password: ephemeralToken}); err != nil {
		t.Fatalf("Authenticate(ephemeral) error = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	got, err := s.GetRepoToken(ctx, persistent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastUsedAt != nil {
		t.Fatalf("ephemeral auth touched persistent token last_used_at = %v", got.LastUsedAt)
	}
}
