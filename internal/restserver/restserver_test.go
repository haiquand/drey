package restserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	testRepoName = "prod"
	validBlobID  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	rwToken      = "drey_rw_token"
	appendToken  = "drey_append_token"
)

// --- test doubles -----------------------------------------------------------

type fakeAuthenticator struct {
	mu      sync.Mutex
	tokens  map[string]*Principal
	calls   int
	failure error
}

func (f *fakeAuthenticator) Authenticate(_ context.Context, credentials Credentials) (*Principal, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.failure != nil {
		return nil, f.failure
	}
	principal, ok := f.tokens[credentials.Password]
	if !ok {
		return nil, ErrUnauthenticated
	}
	copied := *principal
	return &copied, nil
}

func (f *fakeAuthenticator) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeRepoStore struct {
	mu      sync.Mutex
	repos   map[string]*Repo
	err     error
	lookups int
}

func (f *fakeRepoStore) LookupRepository(_ context.Context, name string) (*Repo, error) {
	f.mu.Lock()
	f.lookups++
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	repository, ok := f.repos[name]
	if !ok {
		return nil, ErrRepositoryNotFound
	}
	copied := *repository
	return &copied, nil
}

func (f *fakeRepoStore) lookupCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookups
}

// recordingHandler is the protocol backend used to observe what reaches upstream.
type recordingHandler struct {
	id string

	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	method      string
	path        string
	query       string
	auth        string
	proxyAuth   string
	contentType string
}

func (h *recordingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.requests = append(h.requests, recordedRequest{
		method:      r.Method,
		path:        r.URL.Path,
		query:       r.URL.RawQuery,
		auth:        r.Header.Get("Authorization"),
		proxyAuth:   r.Header.Get("Proxy-Authorization"),
		contentType: r.Header.Get("Content-Type"),
	})
	h.mu.Unlock()
	w.Header().Set("X-Handler-ID", h.id)
	w.WriteHeader(http.StatusOK)
}

func (h *recordingHandler) last(t *testing.T) recordedRequest {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.requests) == 0 {
		t.Fatal("backend handler received no request")
	}
	return h.requests[len(h.requests)-1]
}

func (h *recordingHandler) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.requests)
}

type factoryCall struct {
	repoID     string
	location   string
	appendOnly bool
}

type fakeFactory struct {
	mu    sync.Mutex
	calls []factoryCall
	// handlers lets a test hand out a specific handler per mode.
	handlers map[bool]http.Handler
	err      error
}

func (f *fakeFactory) NewRepoHandler(repository *Repo, appendOnly bool) (http.Handler, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.calls = append(f.calls, factoryCall{repoID: repository.ID, location: repository.Location, appendOnly: appendOnly})
	if h, ok := f.handlers[appendOnly]; ok {
		return h, nil
	}
	return &recordingHandler{id: fmt.Sprintf("%s-append=%t", repository.Name, appendOnly)}, nil
}

func (f *fakeFactory) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeFactory) snapshot() []factoryCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]factoryCall, len(f.calls))
	copy(out, f.calls)
	return out
}

// --- helpers ----------------------------------------------------------------

type testEnv struct {
	handler *Handler
	auth    *fakeAuthenticator
	repos   *fakeRepoStore
	factory *fakeFactory
}

func newTestEnv(t *testing.T, opts ...func(*Options)) *testEnv {
	t.Helper()
	auth := &fakeAuthenticator{tokens: map[string]*Principal{
		rwToken:     {TokenID: "token-rw", RepoID: "repo-id", AppendOnly: false},
		appendToken: {TokenID: "token-append", RepoID: "repo-id", AppendOnly: true},
	}}
	repos := &fakeRepoStore{repos: map[string]*Repo{
		testRepoName: {ID: "repo-id", Name: testRepoName, Type: RepoTypeLocal, Location: "/srv/restic/" + testRepoName},
		"other":      {ID: "other-id", Name: "other", Type: RepoTypeLocal, Location: "/srv/restic/other"},
		"remote":     {ID: "remote-id", Name: "remote", Type: RepoTypeREST, Location: "https://restic.example.com/remote/"},
	}}
	factory := &fakeFactory{}
	options := Options{Authenticator: auth, Repositories: repos, HandlerFactory: factory}
	for _, opt := range opts {
		opt(&options)
	}
	handler, err := New(options)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return &testEnv{handler: handler, auth: auth, repos: repos, factory: factory}
}

func request(t *testing.T, handler http.Handler, method, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.SetBasicAuth("agent", token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// --- authentication ---------------------------------------------------------

func TestUnauthenticatedReturns401(t *testing.T) {
	env := newTestEnv(t)

	tests := map[string]struct {
		target string
		token  string
	}{
		"no credentials, existing repo": {target: "/rest/" + testRepoName + "/config"},
		"no credentials, unknown repo":  {target: "/rest/missing/config"},
		"bad token, existing repo":      {target: "/rest/" + testRepoName + "/config", token: "nope"},
		"bad token, unknown repo":       {target: "/rest/missing/config", token: "nope"},
		"empty token, existing repo":    {target: "/rest/" + testRepoName + "/config", token: ""},
		// Authentication comes before path validation: a malformed path must
		// still be challenged, never answered with a 404 that reveals routing.
		"no credentials, traversal path":    {target: "/rest/../config"},
		"no credentials, dot repo":          {target: "/rest/./config"},
		"no credentials, encoded traversal": {target: "/rest/" + testRepoName + "/%2e%2e/config"},
		"no credentials, double slash":      {target: "/rest/" + testRepoName + "//config"},
		"no credentials, invalid blob id":   {target: "/rest/" + testRepoName + "/data/not-hex"},
		"bad token, traversal path":         {target: "/rest/../config", token: "nope"},
		"bad token, invalid blob id":        {target: "/rest/" + testRepoName + "/data/not-hex", token: "nope"},
		"bad token, outside prefix":         {target: "/not-rest/" + testRepoName + "/config", token: "nope"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := request(t, env.handler, http.MethodGet, tc.target, tc.token)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="drey"` {
				t.Fatalf("WWW-Authenticate = %q, want Basic realm=\"drey\"", got)
			}
			if body := rec.Body.String(); body != "Unauthorized\n" {
				t.Fatalf("body = %q, want %q", body, "Unauthorized\n")
			}
			// Responses must be identical whether or not the repository exists:
			// no store lookup happens before authentication succeeds.
			if got := env.repos.lookupCount(); got != 0 {
				t.Fatalf("repository lookups = %d, want 0 before authentication", got)
			}
			if got := env.factory.callCount(); got != 0 {
				t.Fatalf("handler creations = %d, want 0 for unauthenticated requests", got)
			}
		})
	}
}

func TestAuthenticatorFailureIsUnauthenticated(t *testing.T) {
	env := newTestEnv(t)
	env.auth.failure = fmt.Errorf("database exploded")
	rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "database exploded") {
		t.Fatalf("body leaks the internal error: %q", rec.Body.String())
	}
}

// --- anti-enumeration -------------------------------------------------------

func TestUnknownRepositoryAndForeignTokenLookIdentical(t *testing.T) {
	env := newTestEnv(t)

	unknown := request(t, env.handler, http.MethodGet, "/rest/missing/config", rwToken)
	foreign := request(t, env.handler, http.MethodGet, "/rest/other/config", rwToken)
	remote := request(t, env.handler, http.MethodGet, "/rest/remote/config", rwToken)

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"unknown repository":   unknown,
		"foreign token":        foreign,
		"non-local repository": remote,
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

	// The three 404s must be indistinguishable to the caller.
	if unknown.Code != foreign.Code || unknown.Code != remote.Code {
		t.Fatal("404 statuses differ")
	}
	if unknown.Body.String() != foreign.Body.String() || unknown.Body.String() != remote.Body.String() {
		t.Fatal("404 bodies differ")
	}
	if err := compareHeaders(unknown.Header(), foreign.Header(), remote.Header()); err != nil {
		t.Fatalf("404 headers differ: %v", err)
	}
	if got := env.factory.callCount(); got != 0 {
		t.Fatalf("handler creations = %d, want 0 for rejected repositories", got)
	}
}

func compareHeaders(headers ...http.Header) error {
	base := headers[0]
	for _, other := range headers[1:] {
		if len(base) != len(other) {
			return fmt.Errorf("header count %d != %d", len(base), len(other))
		}
		for key, values := range base {
			if got := other.Values(key); strings.Join(got, ",") != strings.Join(values, ",") {
				return fmt.Errorf("header %q = %v, want %v", key, got, values)
			}
		}
	}
	return nil
}

func TestEmptyPrincipalIsRejected(t *testing.T) {
	env := newTestEnv(t)
	env.auth.tokens["empty"] = &Principal{}
	rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", "empty")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestLookupFailureYields500WithoutDetails(t *testing.T) {
	env := newTestEnv(t)
	env.repos.err = fmt.Errorf("sqlite: disk I/O error at /var/lib/drey/drey.db")
	rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "disk I/O error") {
		t.Fatalf("body leaks the internal error: %q", rec.Body.String())
	}
}

func TestFactoryFailureYields500WithoutDetails(t *testing.T) {
	env := newTestEnv(t)
	env.factory.err = fmt.Errorf("open /secret/place: permission denied")
	rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "permission denied") {
		t.Fatalf("body leaks the internal error: %q", rec.Body.String())
	}
}

// --- path validation --------------------------------------------------------

func TestAcceptsProtocolPaths(t *testing.T) {
	backend := &recordingHandler{id: "rw"}
	env := newTestEnv(t, func(o *Options) {
		o.HandlerFactory = &fakeFactory{handlers: map[bool]http.Handler{false: backend}}
	})
	tests := []struct {
		target    string
		wantPath  string
		wantQuery string
	}{
		{target: "/rest/" + testRepoName + "/", wantPath: "/"},
		{target: "/rest/" + testRepoName + "/config", wantPath: "/config"},
		{target: "/rest/" + testRepoName + "/data/", wantPath: "/data/"},
		{target: "/rest/" + testRepoName + "/index/", wantPath: "/index/"},
		{target: "/rest/" + testRepoName + "/keys/", wantPath: "/keys/"},
		{target: "/rest/" + testRepoName + "/locks/", wantPath: "/locks/"},
		{target: "/rest/" + testRepoName + "/snapshots/", wantPath: "/snapshots/"},
		{target: "/rest/" + testRepoName + "/data/" + validBlobID, wantPath: "/data/" + validBlobID},
		{target: "/rest/" + testRepoName + "/snapshots/" + validBlobID, wantPath: "/snapshots/" + validBlobID},
		{target: "/rest/" + testRepoName + "/locks/" + validBlobID + "?x=1", wantPath: "/locks/" + validBlobID, wantQuery: "x=1"},
	}
	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			before := backend.count()
			rec := request(t, env.handler, http.MethodGet, tc.target, rwToken)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if backend.count() != before+1 {
				t.Fatalf("backend requests = %d, want %d", backend.count(), before+1)
			}
			got := backend.last(t)
			if got.path != tc.wantPath {
				t.Fatalf("upstream path = %q, want %q", got.path, tc.wantPath)
			}
			if got.query != tc.wantQuery {
				t.Fatalf("upstream query = %q, want %q", got.query, tc.wantQuery)
			}
		})
	}
}

func TestProxiesWithStrippedPrefix(t *testing.T) {
	backend := &recordingHandler{id: "rw"}
	env := newTestEnv(t, func(o *Options) {
		o.HandlerFactory = &fakeFactory{handlers: map[bool]http.Handler{false: backend}}
	})

	req := httptest.NewRequest(http.MethodPost,
		"/rest/"+testRepoName+"/snapshots/"+validBlobID+"?create=true", strings.NewReader("payload"))
	req.SetBasicAuth("agent", rwToken)
	req.Header.Set("Proxy-Authorization", "Basic cHJveHk6c2VjcmV0")
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	got := backend.last(t)
	if got.path != "/snapshots/"+validBlobID {
		t.Fatalf("upstream path = %q, want the prefix stripped", got.path)
	}
	if got.query != "create=true" {
		t.Fatalf("upstream query = %q, want create=true", got.query)
	}
	if got.method != http.MethodPost {
		t.Fatalf("upstream method = %q, want POST", got.method)
	}
	// The plaintext Agent token must not travel past this handler.
	if got.auth != "" {
		t.Fatalf("Authorization header reached upstream: %q", got.auth)
	}
	if got.proxyAuth != "" {
		t.Fatalf("Proxy-Authorization header reached upstream: %q", got.proxyAuth)
	}
	if got.contentType != "application/octet-stream" {
		t.Fatalf("Content-Type = %q, want it preserved", got.contentType)
	}
}

func TestRejectsInvalidPaths(t *testing.T) {
	env := newTestEnv(t)
	valid := "/rest/" + testRepoName + "/config"
	tests := map[string]string{
		"no prefix":                  "/" + testRepoName + "/config",
		"prefix without repo":        "/rest/",
		"prefix without trailing /":  "/rest",
		"similar prefix":             "/restish/" + testRepoName + "/config",
		"empty repo":                 "/rest//config",
		"dot repo":                   "/rest/./config",
		"dotdot repo":                "/rest/../" + testRepoName + "/config",
		"repo starting with dash":    "/rest/-bad/config",
		"repo starting with dot":     "/rest/.hidden/config",
		"repo too long":              "/rest/" + strings.Repeat("a", maxRepoNameLength+1) + "/config",
		"repo with slash encoded":    "/rest/" + testRepoName + "%2fother/config",
		"traversal segment":          "/rest/" + testRepoName + "/../config",
		"traversal inside data":      "/rest/" + testRepoName + "/data/../../config",
		"encoded traversal":          "/rest/" + testRepoName + "/%2e%2e/config",
		"encoded null":               "/rest/" + testRepoName + "/config%00",
		"double slash":               "/rest/" + testRepoName + "//config",
		"object type without slash":  "/rest/" + testRepoName + "/data",
		"config with trailing slash": "/rest/" + testRepoName + "/config/",
		"blob with trailing slash":   "/rest/" + testRepoName + "/snapshots/" + validBlobID + "/",
		"unknown object type":        "/rest/" + testRepoName + "/secrets",
		"config with id":             "/rest/" + testRepoName + "/config/" + validBlobID,
		"short blob id":              "/rest/" + testRepoName + "/data/" + validBlobID[:63],
		"long blob id":               "/rest/" + testRepoName + "/data/" + validBlobID + "0",
		"uppercase blob id":          "/rest/" + testRepoName + "/data/" + strings.ToUpper(validBlobID),
		"non hex blob id":            "/rest/" + testRepoName + "/data/" + strings.Repeat("z", 64),
		"extra segment":              "/rest/" + testRepoName + "/data/" + validBlobID + "/extra",
		"backslash":                  "/rest/" + testRepoName + "\\..\\config",
		"path too long":              "/rest/" + testRepoName + "/data/" + strings.Repeat("a", maxPathLength),
	}
	for name, target := range tests {
		t.Run(name, func(t *testing.T) {
			authBefore, factoryBefore, lookupBefore := env.auth.callCount(), env.factory.callCount(), env.repos.lookupCount()
			rec := request(t, env.handler, http.MethodGet, target, rwToken)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 for %q", rec.Code, target)
			}
			// An authenticated caller is told the path is invalid; the token is
			// verified once, but no repository lookup or handler is performed.
			if got := env.auth.callCount(); got != authBefore+1 {
				t.Fatalf("authenticator calls = %d, want %d", got, authBefore+1)
			}
			if got := env.repos.lookupCount(); got != lookupBefore {
				t.Fatalf("repository lookups = %d, want %d: an invalid path must not reach the store", got, lookupBefore)
			}
			if got := env.factory.callCount(); got != factoryBefore {
				t.Fatalf("handler creations = %d, want %d for an invalid path", got, factoryBefore)
			}
		})
	}

	// A control character cannot be expressed in a normal URL, so build it by hand.
	req := httptest.NewRequest(http.MethodGet, valid, nil)
	req.URL = &url.URL{Path: "/rest/" + testRepoName + "/data/" + "\x01" + validBlobID[1:]}
	req.SetBasicAuth("agent", rwToken)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("control character status = %d, want 404", rec.Code)
	}
}

// --- append-only ------------------------------------------------------------

func TestAppendOnlyDELETEForbiddenExceptLocks(t *testing.T) {
	dir := t.TempDir()
	repository := &Repo{ID: "repo-id", Name: testRepoName, Type: RepoTypeLocal, Location: dir}

	env := newTestEnv(t, func(o *Options) {
		o.HandlerFactory = LocalRepoHandlerFactory{}
		o.Repositories = &fakeRepoStore{repos: map[string]*Repo{testRepoName: repository}}
	})

	tests := []struct {
		name   string
		token  string
		method string
		target string
		want   int
	}{
		{name: "append-only snapshot delete", token: appendToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/snapshots/" + validBlobID, want: http.StatusForbidden},
		{name: "append-only data delete", token: appendToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/data/" + validBlobID, want: http.StatusForbidden},
		{name: "append-only config delete", token: appendToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/config", want: http.StatusForbidden},
		{name: "append-only lock delete allowed", token: appendToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/locks/" + validBlobID, want: http.StatusOK},
		{name: "read-write snapshot delete allowed", token: rwToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/snapshots/" + validBlobID, want: http.StatusOK},
		{name: "read-write config delete allowed", token: rwToken, method: http.MethodDelete, target: "/rest/" + testRepoName + "/config", want: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := request(t, env.handler, tc.method, tc.target, tc.token)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}

	// GET of the config works for both modes (append-only is not read-only).
	for _, token := range []string{rwToken, appendToken} {
		if rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", token); rec.Code != http.StatusNotFound {
			t.Fatalf("GET config with token %q = %d, want 404 from upstream (repo is empty)", token, rec.Code)
		}
	}
}

// --- handler caching --------------------------------------------------------

func TestHandlerCacheReusesInstancesPerMode(t *testing.T) {
	rwBackend := &recordingHandler{id: "rw"}
	appendBackend := &recordingHandler{id: "append"}
	factory := &fakeFactory{handlers: map[bool]http.Handler{false: rwBackend, true: appendBackend}}
	env := newTestEnv(t, func(o *Options) { o.HandlerFactory = factory })

	for i := 0; i < 3; i++ {
		if rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken); rec.Header().Get("X-Handler-ID") != "rw" {
			t.Fatalf("request %d served by %q, want the read-write handler", i, rec.Header().Get("X-Handler-ID"))
		}
	}
	if got := factory.callCount(); got != 1 {
		t.Fatalf("handler creations = %d, want 1 for repeated read-write requests", got)
	}

	if rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", appendToken); rec.Header().Get("X-Handler-ID") != "append" {
		t.Fatalf("append-only request served by %q", rec.Header().Get("X-Handler-ID"))
	}
	if got := factory.callCount(); got != 2 {
		t.Fatalf("handler creations = %d, want 2 after the append-only request", got)
	}

	// Another repository gets its own handlers.
	if rec := request(t, env.handler, http.MethodGet, "/rest/other/config", rwToken); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign token status = %d, want 404", rec.Code)
	}
	if got := factory.callCount(); got != 2 {
		t.Fatalf("handler creations = %d, want 2 (foreign tokens must not create handlers)", got)
	}
	if got := env.handler.CachedHandlerCount(); got != 1 {
		t.Fatalf("CachedHandlerCount() = %d, want 1", got)
	}
}

func TestHandlerCacheInvalidation(t *testing.T) {
	env := newTestEnv(t)
	if rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := env.handler.CachedHandlerCount(); got != 1 {
		t.Fatalf("CachedHandlerCount() = %d, want 1", got)
	}

	env.handler.InvalidateRepository(testRepoName)
	if got := env.handler.CachedHandlerCount(); got != 0 {
		t.Fatalf("CachedHandlerCount() after invalidation = %d, want 0", got)
	}
	env.handler.InvalidateRepository("never-cached")

	request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	if got := env.factory.callCount(); got != 2 {
		t.Fatalf("handler creations = %d, want 2 after invalidation", got)
	}

	env.handler.InvalidateAll()
	if got := env.handler.CachedHandlerCount(); got != 0 {
		t.Fatalf("CachedHandlerCount() after InvalidateAll = %d, want 0", got)
	}
}

func TestHandlerCacheResetsWhenRepositoryIsReplaced(t *testing.T) {
	env := newTestEnv(t)
	request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	if got := env.factory.callCount(); got != 1 {
		t.Fatalf("handler creations = %d, want 1", got)
	}

	// The same name now points at a different repository id: cached handlers
	// must not leak across the replacement.
	env.repos.mu.Lock()
	env.repos.repos[testRepoName] = &Repo{ID: "replacement-id", Name: testRepoName, Type: RepoTypeLocal, Location: "/srv/restic/new"}
	env.repos.mu.Unlock()
	env.auth.mu.Lock()
	env.auth.tokens[rwToken].RepoID = "replacement-id"
	env.auth.mu.Unlock()

	request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", rwToken)
	calls := env.factory.snapshot()
	if len(calls) != 2 {
		t.Fatalf("handler creations = %d, want 2 after replacement", len(calls))
	}
	if calls[1].repoID != "replacement-id" {
		t.Fatalf("second handler built for %q, want replacement-id", calls[1].repoID)
	}
}

func TestHandlerCacheRebuildsWhenLocationChanges(t *testing.T) {
	env := newTestEnv(t)
	configPath := "/rest/" + testRepoName + "/config"

	// Prime both cached modes for the original location.
	if rec := request(t, env.handler, http.MethodGet, configPath, rwToken); rec.Code != http.StatusOK {
		t.Fatalf("read-write status = %d, want 200", rec.Code)
	}
	if rec := request(t, env.handler, http.MethodGet, configPath, appendToken); rec.Code != http.StatusOK {
		t.Fatalf("append-only status = %d, want 200", rec.Code)
	}
	if got := env.factory.callCount(); got != 2 {
		t.Fatalf("handler creations = %d, want 2", got)
	}

	// Same repository id and name, new location: the cached handlers point at the
	// old filesystem path and must be rebuilt.
	env.repos.mu.Lock()
	env.repos.repos[testRepoName].Location = "/srv/restic/moved"
	env.repos.mu.Unlock()

	if rec := request(t, env.handler, http.MethodGet, configPath, rwToken); rec.Code != http.StatusOK {
		t.Fatalf("status after move = %d, want 200", rec.Code)
	}
	calls := env.factory.snapshot()
	if len(calls) != 3 {
		t.Fatalf("handler creations = %d, want 3 after the location change", len(calls))
	}
	if calls[2].repoID != "repo-id" || calls[2].location != "/srv/restic/moved" {
		t.Fatalf("rebuilt handler = %+v, want the same id at the new location", calls[2])
	}

	// The rebuilt handler is cached again for the read-write mode...
	request(t, env.handler, http.MethodGet, configPath, rwToken)
	if got := env.factory.callCount(); got != 3 {
		t.Fatalf("handler creations = %d, want 3 for a repeated request", got)
	}
	// ...and the append-only variant is rebuilt for the new location as well.
	request(t, env.handler, http.MethodGet, configPath, appendToken)
	calls = env.factory.snapshot()
	if len(calls) != 4 {
		t.Fatalf("handler creations = %d, want 4 after the append-only request", len(calls))
	}
	if calls[3].location != "/srv/restic/moved" || !calls[3].appendOnly {
		t.Fatalf("append-only handler = %+v, want rebuilt at the new location", calls[3])
	}
}

func TestConcurrentRequestsBuildOneHandlerPerMode(t *testing.T) {
	env := newTestEnv(t)

	const goroutines = 32
	var wg sync.WaitGroup
	codes := make([]int, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			token := rwToken
			if i%2 == 1 {
				token = appendToken
			}
			rec := request(t, env.handler, http.MethodGet, "/rest/"+testRepoName+"/config", token)
			codes[i] = rec.Code
		}(i)
	}
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, code)
		}
	}
	if got := env.factory.callCount(); got != 2 {
		t.Fatalf("handler creations = %d, want exactly 2 (one per mode)", got)
	}
}

// --- configuration ----------------------------------------------------------

func TestNewValidation(t *testing.T) {
	auth := &fakeAuthenticator{}
	repos := &fakeRepoStore{}
	factory := &fakeFactory{}

	tests := map[string]Options{
		"missing authenticator": {Repositories: repos, HandlerFactory: factory},
		"missing repositories":  {Authenticator: auth, HandlerFactory: factory},
		"missing factory":       {Authenticator: auth, Repositories: repos},
		"invalid prefix":        {Authenticator: auth, Repositories: repos, HandlerFactory: factory, Prefix: "/rest/../"},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := New(opts); err == nil {
				t.Fatal("New() error = nil, want error")
			}
		})
	}

	handler, err := New(Options{Authenticator: auth, Repositories: repos, HandlerFactory: factory, Prefix: "rest"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if handler.Prefix() != "/rest/" {
		t.Fatalf("Prefix() = %q, want /rest/", handler.Prefix())
	}
}
