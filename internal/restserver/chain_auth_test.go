package restserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type staticAuthenticator struct {
	mu        sync.Mutex
	principal *Principal
	password  string
	err       error
	calls     int
}

func (a *staticAuthenticator) Authenticate(_ context.Context, credentials Credentials) (*Principal, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.err != nil {
		return nil, a.err
	}
	if a.principal == nil {
		return nil, nil
	}
	if a.password != "" && credentials.Password != a.password {
		return nil, ErrUnauthenticated
	}
	copied := *a.principal
	return &copied, nil
}

func (a *staticAuthenticator) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func TestChainAuthenticatorEphemeralFirstAndFallback(t *testing.T) {
	t.Parallel()
	clock := newTestClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	ephemeral := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	ephemeralToken, err := ephemeral.Issue("run-1", "agent-1", "repo-ep", "prod", true, time.Minute)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	persistent := &staticAuthenticator{
		password: "drey_persistent_token",
		principal: &Principal{
			TokenID:    "persist-1",
			RepoID:     "repo-persist",
			AppendOnly: false,
		},
	}
	chain := NewChainAuthenticator(ephemeral, persistent)
	ctx := context.Background()

	principal, err := chain.Authenticate(ctx, Credentials{Username: "agent", Password: ephemeralToken})
	if err != nil {
		t.Fatalf("Authenticate(ephemeral) error = %v", err)
	}
	if principal.RepoID != "repo-ep" || !principal.AppendOnly {
		t.Fatalf("ephemeral principal = %+v", principal)
	}
	if got := persistent.callCount(); got != 0 {
		t.Fatalf("persistent authenticator calls = %d, want 0 for valid ephemeral token", got)
	}

	principal, err = chain.Authenticate(ctx, Credentials{Password: "drey_persistent_token"})
	if err != nil {
		t.Fatalf("Authenticate(persistent) error = %v", err)
	}
	if principal.RepoID != "repo-persist" || principal.AppendOnly {
		t.Fatalf("persistent principal = %+v", principal)
	}
	if got := persistent.callCount(); got != 1 {
		t.Fatalf("persistent authenticator calls = %d, want 1", got)
	}

	// Unknown tokens fall through both stores and still collapse to the exact
	// unauthenticated sentinel.
	if principal, err := chain.Authenticate(ctx, Credentials{Password: "unknown-token"}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("Authenticate(unknown) = %+v, %v, want exact ErrUnauthenticated", principal, err)
	}

	failing := &staticAuthenticator{err: errors.New("sqlite: disk I/O error /secret/path")}
	chainWithFailure := NewChainAuthenticator(ephemeral, failing)
	_, err = chainWithFailure.Authenticate(ctx, Credentials{Password: "unknown-token"})
	if err != ErrUnauthenticated {
		t.Fatalf("Authenticate(persistent failure) error = %v, want exact ErrUnauthenticated", err)
	}
	if strings.Contains(err.Error(), "sqlite") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks internal failure: %v", err)
	}

	// A store returning (nil, nil) is an authentication failure, not success.
	nilPrincipal := &staticAuthenticator{}
	chainWithNil := NewChainAuthenticator(ephemeral, nilPrincipal)
	if principal, err := chainWithNil.Authenticate(ctx, Credentials{Password: "unknown-token"}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("Authenticate(nil principal) = %+v, %v, want exact ErrUnauthenticated", principal, err)
	}
}

func TestChainAuthenticatorDegenerateInputs(t *testing.T) {
	t.Parallel()
	clock := newTestClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	ephemeral := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	token, err := ephemeral.Issue("run-1", "agent-1", "repo-1", "prod", false, time.Minute)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	ctx := context.Background()

	var nilChain *ChainAuthenticator
	if principal, err := nilChain.Authenticate(ctx, Credentials{Password: token}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("nil chain Authenticate() = %+v, %v", principal, err)
	}

	both := NewChainAuthenticator(nil, nil)
	if principal, err := both.Authenticate(ctx, Credentials{Password: token}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("empty chain Authenticate() = %+v, %v", principal, err)
	}

	ephemeralOnly := NewChainAuthenticator(ephemeral, nil)
	if principal, err := ephemeralOnly.Authenticate(ctx, Credentials{Password: token}); err != nil || principal == nil || principal.RepoID != "repo-1" {
		t.Fatalf("ephemeral-only Authenticate() = %+v, %v", principal, err)
	}

	persistent := &staticAuthenticator{password: "persistent", principal: &Principal{TokenID: "p", RepoID: "repo-p"}}
	persistentOnly := NewChainAuthenticator(nil, persistent)
	if principal, err := persistentOnly.Authenticate(ctx, Credentials{Password: "persistent"}); err != nil || principal == nil || principal.RepoID != "repo-p" {
		t.Fatalf("persistent-only Authenticate() = %+v, %v", principal, err)
	}

	chain := NewChainAuthenticator(ephemeral, persistent)
	for _, password := range []string{"", "   ", "\t\n"} {
		before := persistent.callCount()
		if principal, err := chain.Authenticate(ctx, Credentials{Password: password}); err != ErrUnauthenticated || principal != nil {
			t.Fatalf("Authenticate(%q) = %+v, %v, want exact ErrUnauthenticated", password, principal, err)
		}
		if got := persistent.callCount(); got != before {
			t.Fatalf("persistent authenticator called for empty password")
		}
	}
}

func TestChainAuthenticatorExpiryAndRevocation(t *testing.T) {
	t.Parallel()
	clock := newTestClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	ephemeral := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	persistent := &staticAuthenticator{}
	chain := NewChainAuthenticator(ephemeral, persistent)
	ctx := context.Background()

	expiring, err := ephemeral.Issue("run-expire", "agent-1", "repo-1", "prod", false, 10*time.Second)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if principal, err := chain.Authenticate(ctx, Credentials{Password: expiring}); err != nil || principal == nil {
		t.Fatalf("Authenticate(before expiry) = %+v, %v", principal, err)
	}
	clock.Advance(10 * time.Second)
	if principal, err := chain.Authenticate(ctx, Credentials{Password: expiring}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("Authenticate(at expiry) = %+v, %v, want exact ErrUnauthenticated", principal, err)
	}

	byRun, err := ephemeral.Issue("run-revoke", "agent-1", "repo-1", "prod", true, time.Hour)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if got := ephemeral.RevokeByRun("run-revoke"); got != 1 {
		t.Fatalf("RevokeByRun() = %d, want 1", got)
	}
	if principal, err := chain.Authenticate(ctx, Credentials{Password: byRun}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("Authenticate(revoked by run) = %+v, %v, want exact ErrUnauthenticated", principal, err)
	}

	byAgent, err := ephemeral.Issue("run-revoke-2", "agent-2", "repo-1", "prod", false, time.Hour)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if got := ephemeral.RevokeByAgent("agent-2"); got != 1 {
		t.Fatalf("RevokeByAgent() = %d, want 1", got)
	}
	if principal, err := chain.Authenticate(ctx, Credentials{Password: byAgent}); err != ErrUnauthenticated || principal != nil {
		t.Fatalf("Authenticate(revoked by agent) = %+v, %v, want exact ErrUnauthenticated", principal, err)
	}
}

func TestEphemeralTokenHandlerAntiEnumeration(t *testing.T) {
	t.Parallel()
	clock := newTestClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	ephemeral := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	prodToken, err := ephemeral.Issue("run-1", "agent-1", "repo-prod", "prod", true, time.Hour)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	persistentToken := "drey_persistent_other_token"
	persistentAuth := &fakeAuthenticator{tokens: map[string]*Principal{
		persistentToken: {TokenID: "persistent-1", RepoID: "repo-other", AppendOnly: false},
	}}
	repos := &fakeRepoStore{repos: map[string]*Repo{
		"prod":  {ID: "repo-prod", Name: "prod", Type: RepoTypeLocal, Location: "/srv/restic/prod"},
		"other": {ID: "repo-other", Name: "other", Type: RepoTypeLocal, Location: "/srv/restic/other"},
	}}
	backend := &recordingHandler{id: "backend"}
	factory := &fakeFactory{handlers: map[bool]http.Handler{true: backend, false: backend}}
	handler, err := New(Options{
		Authenticator:  NewChainAuthenticator(ephemeral, persistentAuth),
		Repositories:   repos,
		HandlerFactory: factory,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	// Authorized ephemeral token reaches the local repository backend.
	rec := request(t, handler, http.MethodGet, "/rest/prod/config", prodToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized ephemeral status = %d, want 200", rec.Code)
	}
	if got := backend.last(t); got.auth != "" || got.proxyAuth != "" {
		t.Fatalf("credentials reached backend: %+v", got)
	}
	if got := factory.callCount(); got != 1 {
		t.Fatalf("factory calls = %d, want 1", got)
	}

	// Cross-repo access with a valid ephemeral token is a 404 identical to an
	// unknown repository and to a persistent token belonging to another repo.
	crossRepo := request(t, handler, http.MethodGet, "/rest/other/config", prodToken)
	unknownRepo := request(t, handler, http.MethodGet, "/rest/missing/config", prodToken)
	foreignPersistent := request(t, handler, http.MethodGet, "/rest/prod/config", persistentToken)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"cross-repo ephemeral": crossRepo,
		"unknown repository":   unknownRepo,
		"foreign persistent":   foreignPersistent,
	} {
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", name, rec.Code)
		}
		if rec.Body.String() != "Not Found\n" {
			t.Fatalf("%s body = %q, want %q", name, rec.Body.String(), "Not Found\n")
		}
		if rec.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("%s must not challenge the client", name)
		}
	}
	if err := compareHeaders(crossRepo.Header(), unknownRepo.Header(), foreignPersistent.Header()); err != nil {
		t.Fatalf("anti-enumeration 404 headers differ: %v", err)
	}
	if got := factory.callCount(); got != 1 {
		t.Fatalf("factory calls after rejected cross-repo = %d, want 1", got)
	}

	// Persistent token still works through ChainAuthenticator for its repo.
	rec = request(t, handler, http.MethodGet, "/rest/other/config", persistentToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("persistent token status = %d, want 200", rec.Code)
	}

	// Failed authentication always yields 401 before any repository lookup.
	expiring, err := ephemeral.Issue("run-expire", "agent-1", "repo-prod", "prod", true, 10*time.Second)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if rec := request(t, handler, http.MethodGet, "/rest/prod/config", expiring); rec.Code != http.StatusOK {
		t.Fatalf("expiring token before expiry status = %d, want 200", rec.Code)
	}
	clock.Advance(10 * time.Second)

	lookupsBefore := repos.lookupCount()
	unauthorized := map[string]string{
		"expired ephemeral": expiring,
		"unknown ephemeral": "drey_ep_" + strings.Repeat("a", 43),
		"unknown token":     "not-a-token",
		"empty token":       "",
	}
	for name, token := range unauthorized {
		t.Run(name, func(t *testing.T) {
			rec := request(t, handler, http.MethodGet, "/rest/prod/config", token)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="drey"` {
				t.Fatalf("WWW-Authenticate = %q", got)
			}
			if rec.Body.String() != "Unauthorized\n" {
				t.Fatalf("body = %q", rec.Body.String())
			}
		})
	}
	if got := repos.lookupCount(); got != lookupsBefore {
		t.Fatalf("repository lookups = %d, want %d for unauthenticated requests", got, lookupsBefore)
	}

	// Revocation takes effect immediately.
	ephemeral.RevokeByRun("run-1")
	if rec := request(t, handler, http.MethodGet, "/rest/prod/config", prodToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked ephemeral status = %d, want 401", rec.Code)
	}
	// RevokeByAgent is independent of RevokeByRun: issue a fresh token under a
	// different run for the same agent and verify agent revocation kills it.
	agentToken, err := ephemeral.Issue("run-2", "agent-1", "repo-prod", "prod", true, time.Hour)
	if err != nil {
		t.Fatalf("Issue(run-2) error = %v", err)
	}
	if rec := request(t, handler, http.MethodGet, "/rest/prod/config", agentToken); rec.Code != http.StatusOK {
		t.Fatalf("fresh agent token status = %d, want 200", rec.Code)
	}
	if got := ephemeral.RevokeByAgent("agent-1"); got != 1 {
		t.Fatalf("RevokeByAgent(agent-1) = %d, want 1", got)
	}
	if rec := request(t, handler, http.MethodGet, "/rest/prod/config", agentToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("agent-revoked fresh ephemeral status = %d, want 401", rec.Code)
	}
}

func TestEphemeralTokenAppendOnlyDeleteSemantics(t *testing.T) {
	t.Parallel()
	repositoryDir := filepath.Join(t.TempDir(), "restic-repository")
	repository := &Repo{ID: "repo-prod", Name: testRepoName, Type: RepoTypeLocal, Location: repositoryDir}

	clock := newTestClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	ephemeral := NewEphemeralTokenStore(WithEphemeralClock(clock.Now))
	appendToken, err := ephemeral.Issue("run-append", "agent-1", repository.ID, repository.Name, true, time.Hour)
	if err != nil {
		t.Fatalf("Issue(append) error = %v", err)
	}
	readWriteToken, err := ephemeral.Issue("run-rw", "agent-1", repository.ID, repository.Name, false, time.Hour)
	if err != nil {
		t.Fatalf("Issue(read-write) error = %v", err)
	}

	env := newTestEnv(t, func(o *Options) {
		o.Authenticator = NewChainAuthenticator(ephemeral, nil)
		o.Repositories = &fakeRepoStore{repos: map[string]*Repo{testRepoName: repository}}
		o.HandlerFactory = LocalRepoHandlerFactory{}
	})

	// Plant real repository files so overwrite/delete attempts are exercised
	// against existing objects rather than missing paths.
	configPath := filepath.Join(repositoryDir, "config")
	dataPath := filepath.Join(repositoryDir, "data", validBlobID[:2], validBlobID)
	snapshotPath := filepath.Join(repositoryDir, "snapshots", validBlobID)
	keysPath := filepath.Join(repositoryDir, "keys", validBlobID)
	indexPath := filepath.Join(repositoryDir, "index", validBlobID)
	const (
		originalConfig   = "original repository config\n"
		originalData     = "original data blob\n"
		originalSnapshot = "original snapshot blob\n"
		originalKeys     = "original key blob\n"
		originalIndex    = "original index blob\n"
	)
	plant := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("MkdirAll(%s) error = %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", path, err)
		}
	}
	plant(configPath, originalConfig)
	plant(dataPath, originalData)
	plant(snapshotPath, originalSnapshot)
	plant(keysPath, originalKeys)
	plant(indexPath, originalIndex)
	assertFile := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%s) error = %v", path, err)
		}
		if string(got) != want {
			t.Fatalf("file %s contents = %q, want %q", path, got, want)
		}
	}
	requestWithBody := func(method, target, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.SetBasicAuth("agent", token)
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		return rec
	}

	// POST overwrite attempts against existing config and blob objects must be
	// refused with 403 and must leave the original bytes intact.
	overwriteTargets := []struct {
		name    string
		target  string
		path    string
		content string
	}{
		{name: "config", target: "/rest/" + testRepoName + "/config", path: configPath, content: originalConfig},
		{name: "data blob", target: "/rest/" + testRepoName + "/data/" + validBlobID, path: dataPath, content: originalData},
	}
	for _, target := range overwriteTargets {
		t.Run("append-only POST overwrite "+target.name, func(t *testing.T) {
			rec := requestWithBody(http.MethodPost, target.target, appendToken, "overwritten content\n")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body %q)", rec.Code, rec.Body.String())
			}
			assertFile(target.path, target.content)
		})
	}

	// PUT is unsupported by the restic REST protocol: both append-only and
	// full-access tokens get 405 and existing object bytes stay intact.
	for _, target := range overwriteTargets {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "append-only", token: appendToken},
			{name: "full-access", token: readWriteToken},
		} {
			t.Run(tc.name+" PUT "+target.name, func(t *testing.T) {
				rec := requestWithBody(http.MethodPut, target.target, tc.token, "overwritten content\n")
				if rec.Code != http.StatusMethodNotAllowed {
					t.Fatalf("status = %d, want 405 (body %q)", rec.Code, rec.Body.String())
				}
				assertFile(target.path, target.content)
			})
		}
	}

	// Forbidden DELETEs must leave the planted files intact.
	forbiddenDeletes := []struct {
		name    string
		target  string
		path    string
		content string
	}{
		{name: "append-only snapshot delete", target: "/rest/" + testRepoName + "/snapshots/" + validBlobID, path: snapshotPath, content: originalSnapshot},
		{name: "append-only data delete", target: "/rest/" + testRepoName + "/data/" + validBlobID, path: dataPath, content: originalData},
		{name: "append-only keys delete", target: "/rest/" + testRepoName + "/keys/" + validBlobID, path: keysPath, content: originalKeys},
		{name: "append-only index delete", target: "/rest/" + testRepoName + "/index/" + validBlobID, path: indexPath, content: originalIndex},
		{name: "append-only config delete", target: "/rest/" + testRepoName + "/config", path: configPath, content: originalConfig},
	}
	for _, tc := range forbiddenDeletes {
		t.Run(tc.name, func(t *testing.T) {
			rec := request(t, env.handler, http.MethodDelete, tc.target, appendToken)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body %q)", rec.Code, rec.Body.String())
			}
			assertFile(tc.path, tc.content)
		})
	}

	// Read-write ephemeral tokens are also served in global append-only mode:
	// destructive DELETEs outside locks/ remain forbidden and files stay intact.
	rwDeletes := []struct {
		name    string
		target  string
		path    string
		content string
	}{
		{name: "read-write snapshot delete forbidden", target: "/rest/" + testRepoName + "/snapshots/" + validBlobID, path: snapshotPath, content: originalSnapshot},
		{name: "read-write data delete forbidden", target: "/rest/" + testRepoName + "/data/" + validBlobID, path: dataPath, content: originalData},
		{name: "read-write config delete forbidden", target: "/rest/" + testRepoName + "/config", path: configPath, content: originalConfig},
	}
	for _, tc := range rwDeletes {
		t.Run(tc.name, func(t *testing.T) {
			rec := request(t, env.handler, http.MethodDelete, tc.target, readWriteToken)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body %q)", rec.Code, rec.Body.String())
			}
			assertFile(tc.path, tc.content)
		})
	}

	// Append-only tokens can create and delete lock files for `restic unlock`:
	// locks/ must not be blocked with 403.
	server := httptest.NewServer(env.handler)
	defer server.Close()
	lockPath, lockID, err := plantStaleLock(t, server.URL, testRepoName, repositoryDir, appendToken)
	if err != nil {
		t.Fatalf("plantStaleLock(append ephemeral POST) error = %v", err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("planted lock file missing: %v", err)
	}
	if rec := request(t, env.handler, http.MethodDelete, "/rest/"+testRepoName+"/locks/"+lockID, appendToken); rec.Code != http.StatusOK {
		t.Fatalf("append-only lock delete status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(lockPath); err == nil {
		t.Fatalf("lock %s still exists after delete", lockID)
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat lock file: %v", err)
	}
	// PUT on locks/ behaves identically for append-only and full-access tokens.
	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "append-only", token: appendToken},
		{name: "full-access", token: readWriteToken},
	} {
		t.Run("locks PUT "+tc.name, func(t *testing.T) {
			rec := requestWithBody(http.MethodPut, "/rest/"+testRepoName+"/locks/"+validBlobID, tc.token, "lock overwrite\n")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405 (body %q)", rec.Code, rec.Body.String())
			}
		})
	}

	// Revoking the ephemeral token immediately blocks further lock deletes.
	ephemeral.RevokeByRun("run-append")
	if rec := request(t, env.handler, http.MethodDelete, "/rest/"+testRepoName+"/locks/"+lockID, appendToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked append token lock delete status = %d, want 401", rec.Code)
	}
}

func TestResticEphemeralTokenIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping restic integration test in -short mode")
	}
	t.Parallel()
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic binary not found in PATH; skipping CLI integration test")
	}
	requireResticVersion(t, resticBin)

	repositoryDir := filepath.Join(t.TempDir(), "restic-repository")
	const repositoryPassword = "integration-repository-password"

	s := openTestStore(t)
	repository := createTestRepository(t, s, testRepoName, repositoryDir)
	persistentToken := createTestToken(t, s, repository.ID, "persistent", false)

	ephemeral := NewEphemeralTokenStore()
	readWriteToken, err := ephemeral.Issue("run-rw", "agent-1", repository.ID, repository.Name, false, time.Hour)
	if err != nil {
		t.Fatalf("Issue(read-write) error = %v", err)
	}
	appendToken, err := ephemeral.Issue("run-append", "agent-1", repository.ID, repository.Name, true, time.Hour)
	if err != nil {
		t.Fatalf("Issue(append) error = %v", err)
	}

	adapter := NewStoreAdapter(s)
	handler, err := New(Options{
		Authenticator:  NewChainAuthenticator(ephemeral, adapter),
		Repositories:   adapter,
		HandlerFactory: LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()

	repositoryURL := "rest:" + server.URL + "/rest/" + repository.Name
	cacheDir := t.TempDir()
	homeDir := t.TempDir()
	newRunner := func(token string) *resticRunner {
		return &resticRunner{
			t:    t,
			bin:  resticBin,
			url:  repositoryURL,
			home: homeDir,
			env: []string{
				"RESTIC_PASSWORD=" + repositoryPassword,
				"RESTIC_REST_USERNAME=agent",
				"RESTIC_REST_PASSWORD=" + token,
				"RESTIC_CACHE_DIR=" + cacheDir,
				"PATH=" + os.Getenv("PATH"),
			},
		}
	}
	rw := newRunner(readWriteToken)
	appendOnly := newRunner(appendToken)
	persistent := newRunner(persistentToken)

	sourceDir := filepath.Join(t.TempDir(), "source")
	if err := os.MkdirAll(sourceDir, 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "hello.txt"), []byte("ephemeral backup payload\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	snapshotCount := func(runner *resticRunner) int {
		t.Helper()
		out, err := runner.run("snapshots", "--json")
		if err != nil {
			t.Fatalf("restic snapshots failed: %v\n%s", err, out)
		}
		var snapshots []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &snapshots); err != nil {
			t.Fatalf("parse snapshots JSON: %v\n%s", err, out)
		}
		return len(snapshots)
	}

	if _, err := rw.run("init"); err != nil {
		t.Fatalf("ephemeral token init failed: %v", err)
	}
	if _, err := rw.run("backup", sourceDir); err != nil {
		t.Fatalf("ephemeral token backup failed: %v", err)
	}
	if got := snapshotCount(rw); got != 1 {
		t.Fatalf("snapshot count after ephemeral backup = %d, want 1", got)
	}

	// The persistent RepoToken continues to work through ChainAuthenticator.
	if got := snapshotCount(persistent); got != 1 {
		t.Fatalf("snapshot count read with persistent token = %d, want 1", got)
	}

	// Append-only ephemeral token can back up but cannot delete snapshots.
	if err := os.WriteFile(filepath.Join(sourceDir, "second.txt"), []byte("second payload\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := appendOnly.run("backup", sourceDir); err != nil {
		t.Fatalf("append-only ephemeral backup failed: %v", err)
	}
	if got := snapshotCount(appendOnly); got != 2 {
		t.Fatalf("snapshot count after append-only backup = %d, want 2", got)
	}
	out, err := appendOnly.run("forget", "--prune", "--keep-last", "1")
	if err == nil {
		t.Fatalf("append-only ephemeral forget succeeded, want 403 refusal:\n%s", out)
	}
	if !strings.Contains(out, "403") && !strings.Contains(strings.ToLower(out), "forbidden") {
		t.Fatalf("append-only forget failure does not look like a 403 refusal:\n%s", out)
	}

	// Revoking by run immediately rejects the token with 401.
	if got := ephemeral.RevokeByRun("run-rw"); got != 1 {
		t.Fatalf("RevokeByRun(run-rw) = %d, want 1", got)
	}
	assertRawStatus := func(token string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, server.URL+"/rest/"+repository.Name+"/config", nil)
		if err != nil {
			t.Fatalf("NewRequest() error = %v", err)
		}
		req.SetBasicAuth("agent", token)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET config error = %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("GET config status = %d, want %d", response.StatusCode, want)
		}
	}
	assertRawStatus(readWriteToken, http.StatusUnauthorized)
	assertRawStatus(appendToken, http.StatusOK)

	// Revoking by agent immediately invalidates the remaining token too.
	if got := ephemeral.RevokeByAgent("agent-1"); got != 1 {
		t.Fatalf("RevokeByAgent(agent-1) = %d, want 1", got)
	}
	assertRawStatus(appendToken, http.StatusUnauthorized)
	// The persistent token is unaffected by ephemeral revocations.
	assertRawStatus(persistentToken, http.StatusOK)
}
