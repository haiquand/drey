package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
)

// --- fakes ------------------------------------------------------------------

type initCall struct {
	repo core.Repository
	opts core.InitOptions
}

type verifyCall struct {
	repo core.Repository
}

type fakeRestic struct {
	mu sync.Mutex

	initCalls      []initCall
	initErr        error
	verifyCalls    []verifyCall
	verifyErr      error
	snapshotsCalls []core.Repository
	snapshotsOut   *core.SnapshotsResult
	snapshotsErr   error
	snapshotsFn    func(ctx context.Context, repo core.Repository, opts core.SnapshotsOptions) (*core.SnapshotsResult, error)
	backupCalls    []core.BackupOptions
	backupFn       func(ctx context.Context, repo core.Repository, opts core.BackupOptions) (*core.BackupResult, error)
	keyPasswdCalls []core.KeyPasswdOptions
	keyPasswdRepo  []core.Repository
	keyPasswdErr   error

	checkCalls []core.CheckOptions
	checkRepos []core.Repository
	checkErr   error
	checkFn    func(ctx context.Context, repo core.Repository, opts core.CheckOptions) (*core.CheckResult, error)

	copyCalls []core.CopyOptions
	copyFn    func(ctx context.Context, opts core.CopyOptions) (*core.CopyResult, error)

	// panicInit/panicSnapshots make the fake panic with an arbitrary value so
	// handler-level panic handling can be tested.
	panicInit      any
	panicSnapshots any

	lsCalls      []core.LsOptions
	lsRepos      []core.Repository
	lsOut        []core.TreeNode
	lsErr        error
	dumpCalls    []core.DumpOptions
	dumpRepos    []core.Repository
	dumpFn       func(ctx context.Context, repo core.Repository, opts core.DumpOptions, dst io.Writer) error
	restoreCalls []core.RestoreOptions
	restoreRepos []core.Repository
	restoreFn    func(ctx context.Context, repo core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error)
	unlockCalls  []core.UnlockOptions
	unlockRepos  []core.Repository
	unlockOut    *core.UnlockResult
	unlockErr    error
	backupRepos  []core.Repository
}

// defaultDumpContent is what the fake writes for a snapshot file download.
const defaultDumpContent = "snapshot file content\n"

func (f *fakeRestic) Ls(_ context.Context, repo core.Repository, opts core.LsOptions) ([]core.TreeNode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lsCalls = append(f.lsCalls, opts)
	f.lsRepos = append(f.lsRepos, repo)
	return f.lsOut, f.lsErr
}

func (f *fakeRestic) Dump(ctx context.Context, repo core.Repository, opts core.DumpOptions, dst io.Writer) error {
	f.mu.Lock()
	f.dumpCalls = append(f.dumpCalls, opts)
	f.dumpRepos = append(f.dumpRepos, repo)
	fn := f.dumpFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, repo, opts, dst)
	}
	_, err := io.WriteString(dst, defaultDumpContent)
	return err
}

func (f *fakeRestic) Restore(ctx context.Context, repo core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
	f.mu.Lock()
	f.restoreCalls = append(f.restoreCalls, opts)
	f.restoreRepos = append(f.restoreRepos, repo)
	fn := f.restoreFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, repo, opts)
	}
	return &core.RestoreResult{
		CommandResult: core.CommandResult{RunID: opts.RunID, Operation: core.OperationRestore, Status: core.StatusCompleted},
		SnapshotID:    opts.SnapshotID,
		Summary:       &core.RestoreSummary{TotalFiles: 1, FilesRestored: 1},
	}, nil
}

func (f *fakeRestic) Unlock(_ context.Context, repo core.Repository, opts core.UnlockOptions) (*core.UnlockResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unlockCalls = append(f.unlockCalls, opts)
	f.unlockRepos = append(f.unlockRepos, repo)
	if f.unlockErr != nil {
		return nil, f.unlockErr
	}
	if f.unlockOut != nil {
		return f.unlockOut, nil
	}
	return &core.UnlockResult{CommandResult: core.CommandResult{
		Operation: core.OperationUnlock,
		Status:    core.StatusCompleted,
		Output:    "unlock: no stale locks found",
	}}, nil
}

func (f *fakeRestic) Init(_ context.Context, repo core.Repository, opts core.InitOptions) (*core.InitResult, error) {
	f.mu.Lock()
	f.initCalls = append(f.initCalls, initCall{repo: repo, opts: opts})
	err, panicValue := f.initErr, f.panicInit
	f.mu.Unlock()
	if panicValue != nil {
		panic(panicValue)
	}
	if err != nil {
		return nil, err
	}
	return &core.InitResult{CommandResult: core.CommandResult{Operation: core.OperationInit, Status: core.StatusCompleted}}, nil
}

func (f *fakeRestic) VerifyExisting(_ context.Context, repo core.Repository, _ ...core.VerifyOptions) (*core.VerifyResult, error) {
	f.mu.Lock()
	f.verifyCalls = append(f.verifyCalls, verifyCall{repo: repo})
	err := f.verifyErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &core.VerifyResult{CommandResult: core.CommandResult{Operation: core.OperationVerifyExisting, Status: core.StatusCompleted}}, nil
}

func (f *fakeRestic) Snapshots(ctx context.Context, repo core.Repository, opts core.SnapshotsOptions) (*core.SnapshotsResult, error) {
	f.mu.Lock()
	f.snapshotsCalls = append(f.snapshotsCalls, repo)
	out, err, panicValue, fn := f.snapshotsOut, f.snapshotsErr, f.panicSnapshots, f.snapshotsFn
	f.mu.Unlock()
	if panicValue != nil {
		panic(panicValue)
	}
	if fn != nil {
		return fn(ctx, repo, opts)
	}
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = &core.SnapshotsResult{}
	}
	return out, nil
}

func (f *fakeRestic) Check(ctx context.Context, repo core.Repository, opts core.CheckOptions) (*core.CheckResult, error) {
	f.mu.Lock()
	f.checkCalls = append(f.checkCalls, opts)
	f.checkRepos = append(f.checkRepos, repo)
	fn, err := f.checkFn, f.checkErr
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, repo, opts)
	}
	if err != nil {
		return nil, err
	}
	return &core.CheckResult{CommandResult: core.CommandResult{
		RunID:     opts.RunID,
		Operation: core.OperationCheck,
		Status:    core.StatusCompleted,
	}}, nil
}

func (f *fakeRestic) Copy(ctx context.Context, opts core.CopyOptions) (*core.CopyResult, error) {
	f.mu.Lock()
	f.copyCalls = append(f.copyCalls, opts)
	fn := f.copyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts)
	}
	return &core.CopyResult{
		CommandResult: core.CommandResult{
			RunID:     opts.RunID,
			Operation: core.OperationCopy,
			Status:    core.StatusCompleted,
		},
		Summary: &core.CopySummary{},
	}, nil
}

func (f *fakeRestic) KeyPasswd(_ context.Context, repo core.Repository, opts core.KeyPasswdOptions) (*core.KeyPasswdResult, error) {
	f.mu.Lock()
	f.keyPasswdCalls = append(f.keyPasswdCalls, opts)
	f.keyPasswdRepo = append(f.keyPasswdRepo, repo)
	err := f.keyPasswdErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &core.KeyPasswdResult{CommandResult: core.CommandResult{
		Operation: core.OperationKeyPasswd, Status: core.StatusCompleted,
	}}, nil
}

func (f *fakeRestic) Backup(ctx context.Context, repo core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
	f.mu.Lock()
	f.backupCalls = append(f.backupCalls, opts)
	f.backupRepos = append(f.backupRepos, repo)
	fn := f.backupFn
	f.mu.Unlock()
	if fn == nil {
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID:     opts.RunID,
			Operation: core.OperationBackup,
			Status:    core.StatusCompleted,
		}}, nil
	}
	return fn(ctx, repo, opts)
}

// coreSnapshotsResult builds a one-snapshot result for endpoint tests.
func coreSnapshotsResult() *core.SnapshotsResult {
	return &core.SnapshotsResult{
		CommandResult: core.CommandResult{Operation: core.OperationSnapshots, Status: core.StatusCompleted},
		Snapshots: []core.Snapshot{{
			ID:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			ShortID:  "01234567",
			Hostname: "test",
		}},
	}
}

type coreRepositoryCall = core.Repository

func (f *fakeRestic) counts() (init, verify, snapshots, backup int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.initCalls), len(f.verifyCalls), len(f.snapshotsCalls), len(f.backupCalls)
}

// --- test environment -------------------------------------------------------

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// syncBuffer is a goroutine-safe log sink for logger-capture tests.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testEnv struct {
	t           *testing.T
	store       *store.Store
	key         *secret.Key
	restic      *fakeRestic
	events      *core.EventBus
	invalidated []string
	server      *Server
}

func testKey(t *testing.T) *secret.Key {
	t.Helper()
	raw := make([]byte, secret.KeySize)
	for i := range raw {
		raw[i] = byte(0x40 + i*3)
	}
	key, err := secret.NewKey(raw)
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	return key
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	return newTestStoreWithClock(t, nil)
}

func newTestStoreWithClock(t *testing.T, now func() time.Time) *store.Store {
	t.Helper()
	opts := []store.Option{store.WithSecretKey(testKey(t))}
	if now != nil {
		opts = append(opts, store.WithClock(now))
	}
	return storetest.Open(t, opts...)
}

func TestDocsEndpointServesHTML(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/docs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("Content-Type = %q, want HTML", contentType)
	}
	body := strings.ToLower(rec.Body.String())
	if !strings.Contains(body, "swagger") && !strings.Contains(body, "api") && !strings.Contains(body, "docs") {
		t.Fatalf("docs body does not look like interactive documentation: %q", rec.Body.String())
	}
}

func TestDocsAndOpenAPIDocumentsStayPublicBehindOwnerAuth(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.initializeOwner(t)

	docs := env.request(http.MethodGet, "/docs", nil)
	if docs.Code != http.StatusOK {
		t.Fatalf("/docs status = %d, want 200: %s", docs.Code, docs.Body.String())
	}
	if contentType := docs.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("/docs Content-Type = %q, want HTML", contentType)
	}
	if !strings.Contains(docs.Body.String(), "/api/v1/openapi") {
		t.Fatalf("/docs does not reference the OpenAPI document: %s", docs.Body.String())
	}

	for _, path := range []string{
		"/api/v1/openapi.json",
		"/api/v1/openapi.yaml",
		"/api/v1/openapi-3.0.json",
		"/api/v1/openapi-3.0.yaml",
	} {
		rec := env.request(http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s without a token status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("GET %s returned an empty document", path)
		}
	}

	// Only the schema-only document routes are exempt. Every other /api/v1
	// endpoint, including non-GET requests to the document path, stays protected.
	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("/api/v1/state without a token status = %d, want 401", rec.Code)
	}
	if rec := env.request(http.MethodPost, "/api/v1/openapi.json", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/v1/openapi.json without a token status = %d, want 401", rec.Code)
	}
}

func newTestEnv(t *testing.T, mutate ...func(*Config)) *testEnv {
	t.Helper()
	return newTestEnvWithStore(t, newTestStore(t), mutate...)
}

func newTestEnvWithStore(t *testing.T, st *store.Store, mutate ...func(*Config)) *testEnv {
	t.Helper()
	env := &testEnv{
		t:      t,
		store:  st,
		key:    testKey(t),
		restic: &fakeRestic{},
		events: core.NewEventBus(),
	}
	cfg := Config{
		Store:   env.store,
		Restic:  env.restic,
		Events:  env.events,
		Version: "test-version",
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		InvalidateRepository: func(name string) {
			env.invalidated = append(env.invalidated, name)
		},
	}
	for _, m := range mutate {
		m(&cfg)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}
	t.Cleanup(server.Close)
	env.server = server
	return env
}

func (e *testEnv) request(method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = bytes.NewReader([]byte(value))
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			e.t.Fatalf("json.Marshal(%T) error = %v", body, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.server.Router().ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) requestContext(ctx context.Context, method, path string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	e.server.Router().ServeHTTP(rec, req)
	return rec
}

// initializeOwner creates the single owner account and returns the session
// token set in the drey_session cookie.
func (e *testEnv) initializeOwner(t *testing.T) string {
	t.Helper()
	rec := e.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner",
		"password": "owner-password-123",
	})
	if rec.Code != http.StatusOK {
		e.t.Fatalf("initializeOwner setup status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == SessionCookieName && cookie.Value != "" {
			return cookie.Value
		}
	}
	e.t.Fatal("initializeOwner did not receive drey_session cookie")
	return ""
}

func (e *testEnv) requestWithHeaders(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			e.t.Fatalf("json.Marshal(%T) error = %v", body, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	e.server.Router().ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) requestWithCookie(method, path, token string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["Cookie"] = SessionCookieName + "=" + token
	}
	return e.requestWithHeaders(method, path, body, headers)
}

func (e *testEnv) requestWithToken(method, path, token string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.server.Router().ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("cannot decode response %q: %v", rec.Body.String(), err)
	}
}

func (e *testEnv) createRepositoryViaStore(name, location, password string) *store.Repository {
	e.t.Helper()
	repository, err := e.store.CreateRepository(context.Background(), store.CreateRepositoryParams{
		Name:     name,
		Type:     store.RepoTypeLocal,
		Location: location,
		Origin:   store.RepoOriginAttach,
		Password: []byte(password),
	})
	if err != nil {
		e.t.Fatalf("CreateRepository(%q) error = %v", name, err)
	}
	return repository
}

func (e *testEnv) createBackupViaStore(name string, repository *store.Repository, sources ...string) *store.Backup {
	e.t.Helper()
	if len(sources) == 0 {
		sources = []string{"/data"}
	}
	backup, err := e.store.CreateBackup(context.Background(), store.CreateBackupParams{
		Name:    name,
		RepoID:  repository.ID,
		Sources: sources,
	})
	if err != nil {
		e.t.Fatalf("CreateBackup(%q) error = %v", name, err)
	}
	return backup
}

func (e *testEnv) waitForRunStatus(runID string, want store.RunStatus, timeout time.Duration) *store.Run {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		run, err := e.store.GetRun(context.Background(), runID)
		if err != nil {
			e.t.Fatalf("GetRun(%q) error = %v", runID, err)
		}
		if run.Status == want {
			return run
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, _ := e.store.GetRun(context.Background(), runID)
	e.t.Fatalf("run %q status = %q, want %q after %v", runID, run.Status, want, timeout)
	return nil
}

// --- simple endpoints -------------------------------------------------------

func TestHealthz(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	var body struct {
		Status string `json:"status"`
	}
	decodeBody(t, rec, &body)
	if body.Status != "ok" {
		t.Fatalf("status = %q, want ok", body.Status)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/api/v1/version", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body versionResponse
	decodeBody(t, rec, &body)
	if body.Version != "test-version" || body.Component != "drey-server" || body.GoVersion == "" {
		t.Fatalf("version response = %+v", body)
	}
}

func TestUnknownRouteIs404(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	for _, path := range []string{"/api/v1/nope", "/nope", "/api/v1/repos/x/y/z"} {
		if rec := env.request(http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, rec.Code)
		}
	}
}

func TestNewValidation(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{}); err == nil {
		t.Fatal("New() without store error = nil, want error")
	}
	if _, err := New(Config{Store: &store.Store{}}); err == nil {
		t.Fatal("New() without restic error = nil, want error")
	}
}

func TestSanitizeSecret(t *testing.T) {
	t.Parallel()
	if got := sanitizeSecret("password=hunter2 ok", []byte("hunter2")); got != "password=*** ok" {
		t.Fatalf("sanitizeSecret() = %q", got)
	}
	if got := sanitizeSecret("no secret", nil); got != "no secret" {
		t.Fatalf("sanitizeSecret(no secret) = %q", got)
	}
	if got := sanitizeSecret("empty secret is fine", []byte("")); got != "empty secret is fine" {
		t.Fatalf("sanitizeSecret(empty) = %q", got)
	}
}

var errStop = errors.New("stop")
