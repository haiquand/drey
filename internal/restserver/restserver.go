// Package restserver exposes Drey-managed restic repositories over the restic
// REST backend protocol (https://restic.readthedocs.io/en/latest/030_preparing_a_new_repo.html#rest-server).
//
// The package is a thin adapter around upstream restic/rest-server: request
// routing, Basic Auth, anti-enumeration and the per-repository handler cache
// live here, while the protocol itself (config and blob CRUD) is delegated to
// upstream's per-repository handler through adapter.go.
//
// Security properties:
//   - Credentials are an Agent token presented as the Basic Auth password. The
//     token plaintext is only ever passed to the Authenticator; it is never
//     logged, stored, or echoed in a response.
//   - Authentication happens first. Unauthenticated requests always get 401 with
//     a Basic challenge, whether or not the repository exists and whether or not
//     the path is well formed, so error responses cannot be used to enumerate
//     repository names or fingerprint the routing rules.
//   - An authenticated token receives 404 for an unknown repository and for a
//     repository it does not belong to, making the two cases indistinguishable.
//   - Authenticated requests are rejected with 404 unless the path matches the
//     REST protocol exactly (no percent-encoding, no ".", "..", empty or
//     over-long segments). The repository prefix is stripped before the request
//     reaches upstream, and the Authorization / Proxy-Authorization headers are
//     removed so the Agent token stops at this handler.
//   - Every authenticated principal is served by an upstream handler built with
//     repo.Options{AppendOnly: true}, regardless of the stored token flag,
//     which forbids DELETE except under locks/ so `restic unlock` keeps working.
//   - Successful POST/DELETE writes to /snapshots/ invoke an optional mutation
//     callback so the control plane can invalidate its snapshot cache.
//
// This package must never be imported by cmd/agent, cmd/desktop or
// internal/core; `make check-arch` enforces that.
package restserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

const (
	// DefaultPrefix is where Drey mounts the restic REST backend.
	DefaultPrefix = "/rest/"
	// Realm is advertised in the WWW-Authenticate challenge.
	Realm = "drey"

	// maxPathLength bounds how long a request path may be.
	maxPathLength = 512
	// maxRepoNameLength bounds the repository segment of the path.
	maxRepoNameLength = 64
)

// Repository types as stored by internal/store. Only local repositories are
// served: a "rest" repository is hosted elsewhere and Agents talk to it directly.
const (
	RepoTypeLocal = "local"
	RepoTypeREST  = "rest"
)

// Errors returned by the interfaces below. Handlers map them onto HTTP status
// codes; neither message contains credentials.
var (
	// ErrUnauthenticated reports rejected credentials.
	ErrUnauthenticated = errors.New("restserver: unauthenticated")
	// ErrRepositoryNotFound reports a repository that does not exist locally.
	ErrRepositoryNotFound = errors.New("restserver: repository not found")
)

var (
	repoNameRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	blobIDRE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	objectTypes  = map[string]struct{}{"data": {}, "index": {}, "keys": {}, "locks": {}, "snapshots": {}}
	fileTypes    = map[string]struct{}{"config": {}}
	authRealmHdr = `Basic realm="` + Realm + `"`
)

// Repo is the REST layer's view of a repository. It keeps this package free of
// persistence details.
type Repo struct {
	ID       string
	Name     string
	Type     string
	Location string
}

// Credentials are the values carried by the Authorization header. Username is
// advisory; Password is the Agent token and is the only authoritative value.
type Credentials struct {
	Username string
	Password string
}

// Principal is an authenticated Agent token.
type Principal struct {
	TokenID    string
	RepoID     string
	AppendOnly bool
}

// Authenticator validates Basic Auth credentials. It must not log the plaintext
// token and must return ErrUnauthenticated for anything it does not accept.
type Authenticator interface {
	Authenticate(ctx context.Context, credentials Credentials) (*Principal, error)
}

// RepoStore resolves repositories by name.
type RepoStore interface {
	LookupRepository(ctx context.Context, name string) (*Repo, error)
}

// RepoHandlerFactory builds the protocol handler for one repository.
// appendOnly selects the handler that rejects destructive requests.
type RepoHandlerFactory interface {
	NewRepoHandler(repo *Repo, appendOnly bool) (http.Handler, error)
}

// Options configures a Handler. Authenticator, Repositories and HandlerFactory
// are required.
type Options struct {
	Authenticator  Authenticator
	Repositories   RepoStore
	HandlerFactory RepoHandlerFactory
	// Prefix is the mount point of the REST API, "/rest/" by default. It is
	// normalised to start and end with a slash.
	Prefix string
	// OnSnapshotMutation is invoked with the repository ID after a successful
	// (2xx) POST or DELETE targeting /snapshots/... . Optional.
	OnSnapshotMutation func(repoID string)
}

// Handler serves /rest/{repo}/... requests.
type Handler struct {
	auth       Authenticator
	repos      RepoStore
	factory    RepoHandlerFactory
	prefix     string
	onMutation func(repoID string)

	mu       sync.Mutex
	handlers map[string]*repoHandlers
}

// repoHandlers caches the single append-only upstream handler of a repository.
// repoID and location identify what the handler was built for, so a repository
// that is replaced or moved is rebuilt instead of served from a stale handler.
type repoHandlers struct {
	repoID     string
	location   string
	appendOnly http.Handler
}

// requestPath is a parsed and validated /rest/{repo}/{object} path.
type requestPath struct {
	repoName  string
	remainder string
}

// New validates the options and returns a Handler.
func New(opts Options) (*Handler, error) {
	switch {
	case opts.Authenticator == nil:
		return nil, fmt.Errorf("restserver: Authenticator is required")
	case opts.Repositories == nil:
		return nil, fmt.Errorf("restserver: Repositories is required")
	case opts.HandlerFactory == nil:
		return nil, fmt.Errorf("restserver: HandlerFactory is required")
	}
	prefix, err := normalizePrefix(opts.Prefix)
	if err != nil {
		return nil, err
	}
	return &Handler{
		auth:       opts.Authenticator,
		repos:      opts.Repositories,
		factory:    opts.HandlerFactory,
		prefix:     prefix,
		onMutation: opts.OnSnapshotMutation,
		handlers:   make(map[string]*repoHandlers),
	}, nil
}

// Prefix reports the normalised mount point of the handler.
func (h *Handler) Prefix() string { return h.prefix }

// ServeHTTP authenticates first, then resolves the repository and delegates the
// request to the cached upstream handler after stripping the /rest/{repo}
// prefix.
//
// Authentication deliberately precedes path validation: an unauthenticated
// caller must always receive a 401 challenge, even for a malformed path, so
// error responses cannot be used to fingerprint the routing rules or to probe
// repository existence. Only an authenticated caller learns that a path is
// invalid (404).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	username, password, ok := r.BasicAuth()
	if !ok {
		writeUnauthorized(w)
		return
	}
	principal, err := h.auth.Authenticate(r.Context(), Credentials{Username: username, Password: password})
	if err != nil {
		// Every authentication failure is indistinguishable, including internal
		// ones, so the response cannot be used to probe the token store.
		writeUnauthorized(w)
		return
	}

	path, ok := h.parseRequestPath(r)
	if !ok {
		writeNotFound(w)
		return
	}

	repository, err := h.repos.LookupRepository(r.Context(), path.repoName)
	if err != nil {
		if errors.Is(err, ErrRepositoryNotFound) {
			writeNotFound(w)
			return
		}
		writeInternalError(w)
		return
	}
	switch {
	case principal == nil || principal.RepoID == "" || principal.RepoID != repository.ID:
		// A token that belongs to another repository is answered exactly like a
		// repository that does not exist.
		writeNotFound(w)
		return
	case repository.Type != RepoTypeLocal:
		// Only locally hosted repositories are reachable through this endpoint.
		writeNotFound(w)
		return
	}

	handler, err := h.getOrCreateRepoHandler(repository)
	if err != nil {
		writeInternalError(w)
		return
	}
	_ = principal // every authenticated principal is served in append-only mode

	// Clone so the mutations are local to this call, then hand upstream the
	// canonical protocol path and drop every credential header: the upstream
	// handler has no use for them and the Agent token must not travel further
	// than this function.
	forwarded := r.Clone(r.Context())
	forwarded.URL.Path = path.remainder
	forwarded.URL.RawPath = ""
	forwarded.Header.Del("Authorization")
	forwarded.Header.Del("Proxy-Authorization")
	recorder := &statusCaptureWriter{ResponseWriter: w}
	handler.ServeHTTP(recorder, forwarded)
	if h.onMutation != nil && (r.Method == http.MethodPost || r.Method == http.MethodDelete) &&
		strings.HasPrefix(path.remainder, "/snapshots/") {
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= http.StatusOK && status < http.StatusMultipleChoices {
			h.onMutation(repository.ID)
		}
	}
}

// statusCaptureWriter records the first response status written by the upstream
// handler so the snapshot mutation callback only fires on 2xx responses.
type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusCaptureWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// getOrCreateRepoHandler returns the cached append-only handler for the
// repository, creating it on first use. The lock is held while creating so
// concurrent first requests build exactly one handler, which preserves upstream
// state (fsync bookkeeping) across requests. Every principal is served in
// append-only mode regardless of the token's stored flag.
func (h *Handler) getOrCreateRepoHandler(repository *Repo) (http.Handler, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	cached := h.handlers[repository.Name]
	if cached == nil || cached.repoID != repository.ID || cached.location != repository.Location {
		// A new repository, the same name re-created (e.g. attached again), or
		// the same repository moved to another location: both the protocol
		// handler and its filesystem state belong to the old target, so they are
		// dropped and rebuilt below.
		cached = &repoHandlers{repoID: repository.ID, location: repository.Location}
		h.handlers[repository.Name] = cached
	}
	if cached.appendOnly == nil {
		handler, err := h.factory.NewRepoHandler(repository, true)
		if err != nil {
			return nil, err
		}
		cached.appendOnly = handler
	}
	return cached.appendOnly, nil
}

// InvalidateRepository drops the cached handlers of a repository. It must be
// called after the repository is deleted. Location changes are detected
// automatically by getOrCreateRepoHandler, but calling this is always safe.
func (h *Handler) InvalidateRepository(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.handlers, name)
}

// InvalidateAll drops every cached handler.
func (h *Handler) InvalidateAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.handlers = make(map[string]*repoHandlers)
}

// CachedHandlerCount reports how many repositories currently have a cached
// handler. It exists for diagnostics and tests.
func (h *Handler) CachedHandlerCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.handlers)
}

// parseRequestPath validates the request path and splits it into repository and
// canonical protocol remainder.
func (h *Handler) parseRequestPath(r *http.Request) (requestPath, bool) {
	escapedPath := r.URL.EscapedPath()
	if escapedPath == "" || len(escapedPath) > maxPathLength {
		return requestPath{}, false
	}
	// The REST protocol never percent-encodes anything. Rejecting "%" outright
	// removes %2e%2e, %00, %2f and invalid-encoding confusion in one place.
	if strings.ContainsRune(escapedPath, '%') || escapedPath != r.URL.Path {
		return requestPath{}, false
	}
	for i := 0; i < len(escapedPath); i++ {
		if b := escapedPath[i]; b < 0x20 || b == 0x7f || b == '\\' {
			return requestPath{}, false
		}
	}
	if !strings.HasPrefix(escapedPath, h.prefix) {
		return requestPath{}, false
	}
	rest := escapedPath[len(h.prefix):]
	if rest == "" {
		return requestPath{}, false
	}
	repoName, remainder := rest, ""
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		repoName, remainder = rest[:idx], rest[idx:]
	}
	if !validRepoName(repoName) {
		return requestPath{}, false
	}
	canonical, ok := canonicalRemainder(remainder)
	if !ok {
		return requestPath{}, false
	}
	return requestPath{repoName: repoName, remainder: canonical}, true
}

func validRepoName(name string) bool {
	if name == "" || len(name) > maxRepoNameLength || name == "." || name == ".." {
		return false
	}
	return repoNameRE.MatchString(name)
}

// canonicalRemainder accepts only the protocol paths restic emits: "/", /config,
// /<object-type>/ (list) and /<object-type>/<64 lowercase hex> (blob). It returns
// the canonical form so the upstream handler never sees duplicate slashes or dot
// segments. These are exactly the shapes upstream's repo.BlobPathRE matches and
// adapter_test.go keeps the two in sync.
func canonicalRemainder(remainder string) (string, bool) {
	switch {
	case remainder == "" || remainder == "/":
		return "/", true
	case !strings.HasPrefix(remainder, "/"):
		return "", false
	}
	segments := strings.Split(remainder[1:], "/")
	switch len(segments) {
	case 1:
		// Only /config lives directly under the repository root. A bare object
		// type (e.g. /data) is not a protocol path; restic lists with /data/.
		segment := segments[0]
		if _, isFile := fileTypes[segment]; isFile && validPathSegment(segment) {
			return "/" + segment, true
		}
		return "", false
	case 2:
		objectType, objectID := segments[0], segments[1]
		if _, isType := objectTypes[objectType]; !isType || !validPathSegment(objectType) {
			return "", false
		}
		if objectID == "" {
			// List request: /<object-type>/
			return "/" + objectType + "/", true
		}
		if !blobIDRE.MatchString(objectID) {
			return "", false
		}
		return "/" + objectType + "/" + objectID, true
	}
	return "", false
}

func validPathSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	for i := 0; i < len(segment); i++ {
		if segment[i] < 0x21 || segment[i] > 0x7e {
			return false
		}
	}
	return true
}

func normalizePrefix(prefix string) (string, error) {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = DefaultPrefix
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if strings.Contains(prefix, "..") || strings.ContainsAny(prefix, "%\\ ") {
		return "", fmt.Errorf("restserver: invalid prefix %q", prefix)
	}
	return prefix, nil
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", authRealmHdr)
	http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
}

func writeNotFound(w http.ResponseWriter) {
	http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
}

func writeInternalError(w http.ResponseWriter) {
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}
