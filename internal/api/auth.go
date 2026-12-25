package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/crypto/bcrypt"

	"github.com/haiquand/drey/internal/store"
)

const (
	// EnvSetupToken optionally gates the first-run owner setup endpoint.
	EnvSetupToken = "DREY_SETUP_TOKEN"

	// EnvTrustedProxies lists comma-separated IPs/CIDRs whose
	// X-Forwarded-Proto header is trusted. When unset, only loopback peers are
	// trusted so a same-host reverse proxy still yields Secure cookies.
	EnvTrustedProxies = "DREY_TRUSTED_PROXIES"

	// minSetupTokenLength is the minimum accepted DREY_SETUP_TOKEN length in
	// characters. Short bootstrap secrets are rejected at startup.
	minSetupTokenLength = 16

	// SessionCookieName is the HttpOnly cookie holding the owner session token.
	SessionCookieName = "drey_session"

	// bearerScheme is the Authorization scheme used by owner sessions and PATs.
	bearerScheme = "bearer"

	// minOwnerPasswordBytes is the minimum accepted owner password length.
	minOwnerPasswordBytes = 8
	// ownerSessionTTL bounds how long a login session stays valid.
	ownerSessionTTL = 30 * 24 * time.Hour
	// sessionTokenScheme prefixes generated owner session tokens.
	sessionTokenScheme = "drey_sess_"
	// sessionTokenBytes is the random entropy behind a session token.
	sessionTokenBytes = 32
	// dummyPasswordHash is compared against for unknown usernames so login
	// failure timing does not reveal whether the account exists. It hashes the
	// placeholder "drey-invalid-password-placeholder" with bcrypt cost 10.
	dummyPasswordHash = "$2a$10$0orT6O1OolbHbUa4j5CTvOdAOaly8BePQUzx23yqUD14/NCR6SHE6"

	// loginRateLimit is the number of failed login attempts allowed per IP in
	// loginRateWindow before returning 429.
	loginRateLimit = 10
	// loginRateWindow is the rolling rate-limit window.
	loginRateWindow = time.Minute
)

// ownerBcryptCost and ownerDummyPasswordHash hold the production bcrypt work
// factor and timing-equalization hash. They are unexported package-level vars
// solely so internal/api tests can lower the work factor to bcrypt.MinCost in
// TestMain; production code never mutates them and no flag or environment
// variable can override them.
var (
	ownerBcryptCost        = bcrypt.DefaultCost
	ownerDummyPasswordHash = dummyPasswordHash
)

// LoadSetupTokenFromEnv resolves the optional DREY_SETUP_TOKEN gate. An empty
// value disables the gate. Non-empty values must be at least 16 characters.
// The token value is never echoed in errors or logs.
func LoadSetupTokenFromEnv(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	token := strings.TrimSpace(getenv(EnvSetupToken))
	if token == "" {
		return "", nil
	}
	if hasControlChars(token) {
		return "", fmt.Errorf("%s must not contain control characters", EnvSetupToken)
	}
	if utf8.RuneCountInString(token) < minSetupTokenLength {
		return "", fmt.Errorf("%s must be at least %d characters", EnvSetupToken, minSetupTokenLength)
	}
	return token, nil
}

// ParseTrustedProxies parses a comma-separated list of IPs and CIDR ranges.
// An empty value returns nil, which selects the loopback-only default. Invalid
// entries return an error naming DREY_TRUSTED_PROXIES; entries are not secret.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			return nil, fmt.Errorf("%s contains an empty proxy entry", EnvTrustedProxies)
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("%s invalid CIDR %q: %v", EnvTrustedProxies, entry, err)
			}
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("%s invalid IP %q: %v", EnvTrustedProxies, entry, err)
		}
		if addr.Is4In6() {
			addr = addr.Unmap()
		}
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

// LoadTrustedProxiesFromEnv resolves DREY_TRUSTED_PROXIES.
func LoadTrustedProxiesFromEnv(getenv func(string) string) ([]netip.Prefix, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	return ParseTrustedProxies(getenv(EnvTrustedProxies))
}

func hashSetupToken(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

// requestMeta is per-request transport metadata needed by auth handlers. It
// carries no credentials.
type requestMeta struct {
	Secure   bool
	ClientIP string
}

type requestMetaContextKey struct{}

func withRequestMeta(ctx context.Context, meta requestMeta) context.Context {
	return context.WithValue(ctx, requestMetaContextKey{}, meta)
}

func requestMetaFrom(ctx context.Context) requestMeta {
	meta, _ := ctx.Value(requestMetaContextKey{}).(requestMeta)
	return meta
}

// isSecureRequest reports whether the browser reached us over HTTPS, either
// directly or through a trusted reverse proxy setting X-Forwarded-Proto.
// Actual TLS is always trusted. When trustedProxies is empty/unset, only a
// loopback RemoteAddr may assert X-Forwarded-Proto: https; otherwise only
// peers inside the configured IP/CIDR prefixes may do so.
func isSecureRequest(r *http.Request, trustedProxies ...[]netip.Prefix) bool {
	if r.TLS != nil || strings.EqualFold(r.URL.Scheme, "https") {
		return true
	}
	var configured []netip.Prefix
	if len(trustedProxies) > 0 {
		configured = trustedProxies[0]
	}
	if !isTrustedForwardedPeer(r.RemoteAddr, configured) {
		return false
	}
	forwarded := r.Header.Get("X-Forwarded-Proto")
	if comma := strings.IndexByte(forwarded, ','); comma >= 0 {
		forwarded = forwarded[:comma]
	}
	return strings.EqualFold(strings.TrimSpace(forwarded), "https")
}

// isTrustedForwardedPeer reports whether the direct peer may assert
// X-Forwarded-Proto. An empty configured list means loopback-only.
func isTrustedForwardedPeer(remoteAddr string, configured []netip.Prefix) bool {
	addr, ok := parseRemoteAddrIP(remoteAddr)
	if !ok {
		return false
	}
	if len(configured) == 0 {
		return addr.IsLoopback()
	}
	for _, prefix := range configured {
		if prefix.IsValid() && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteAddrIP(remoteAddr string) (netip.Addr, bool) {
	remote := strings.TrimSpace(remoteAddr)
	if remote == "" {
		return netip.Addr{}, false
	}
	host := remote
	if parsedHost, _, err := net.SplitHostPort(remote); err == nil {
		host = parsedHost
	} else {
		host = strings.Trim(host, "[]")
	}
	host = strings.TrimSpace(host)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	return addr, true
}

func clientIP(r *http.Request) string {
	remote := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remote); err == nil {
		host = strings.TrimSpace(host)
		if host != "" {
			return host
		}
	}
	if remote == "" {
		return "unknown"
	}
	return remote
}

// loginRateLimiter is a lightweight in-memory failed-login limiter keyed by IP.
type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	limit    int
	window   time.Duration
	now      func() time.Time
}

func newLoginRateLimiter(limit int, window time.Duration) *loginRateLimiter {
	return &loginRateLimiter{
		attempts: make(map[string][]time.Time),
		limit:    limit,
		window:   window,
		now:      time.Now,
	}
}

func (l *loginRateLimiter) currentTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *loginRateLimiter) pruneLocked(key string, now time.Time) []time.Time {
	cutoff := now.Add(-l.window)
	existing := l.attempts[key]
	kept := existing[:0]
	for _, at := range existing {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return nil
	}
	l.attempts[key] = kept
	return kept
}

func (l *loginRateLimiter) Blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.currentTime()
	kept := l.pruneLocked(key, now)
	return len(kept) >= l.limit
}

func (l *loginRateLimiter) RecordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.currentTime()
	kept := l.pruneLocked(key, now)
	kept = append(kept, now)
	l.attempts[key] = kept
	// Opportunistic cleanup so a spray of spoofed IPs cannot grow unbounded.
	if len(l.attempts) > 1024 {
		for candidate := range l.attempts {
			l.pruneLocked(candidate, now)
		}
	}
}

// requestAuth is the authenticated identity resolved by requireAdmin for one
// request. It never stores plaintext tokens or hashes in logs or responses.
type requestAuth struct {
	Authenticated   bool
	ViaBearer       bool
	ViaCookie       bool
	ViaPAT          bool
	Username        string
	SessionID       string
	SessionToken    string // hashed owner session token for logout revocation
	PATID           string
	CookieSessionID string
	CookieToken     string // hashed cookie session token for logout revocation
}

type requestAuthContextKey struct{}

func withRequestAuth(ctx context.Context, info requestAuth) context.Context {
	return context.WithValue(ctx, requestAuthContextKey{}, info)
}

func requestAuthFrom(ctx context.Context) requestAuth {
	info, _ := ctx.Value(requestAuthContextKey{}).(requestAuth)
	return info
}

// isPublicAuthRequest reports whether r targets an auth endpoint that must be
// reachable before authentication or initialization.
func isPublicAuthRequest(r *http.Request) bool {
	switch r.URL.Path {
	case apiPrefix + "/auth/status":
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	case apiPrefix + "/auth/setup", apiPrefix + "/auth/login":
		return r.Method == http.MethodPost
	default:
		return false
	}
}

func isLogoutRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == apiPrefix+"/auth/logout"
}

func isOwnerAPITokenRoute(path string) bool {
	return path == apiPrefix+"/auth/tokens" || strings.HasPrefix(path, apiPrefix+"/auth/tokens/")
}

// isCookieSessionOnlyAdminRoute reports whether path requires a cookie session
// specifically. Personal access tokens and Bearer session tokens are rejected
// with 403 on these identity/admin-of-admin endpoints.
func isCookieSessionOnlyAdminRoute(path string) bool {
	return isOwnerAPITokenRoute(path) || path == apiPrefix+"/auth/password"
}

// writeCookieSessionRequired writes the 403 used when an authenticated but
// non-cookie-session credential targets a cookie-session-only endpoint.
func writeCookieSessionRequired(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, "cookie_session_required", "cookie session authentication is required for this endpoint")
}

func isPublicAuthMutation(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case apiPrefix + "/auth/setup", apiPrefix + "/auth/login":
		return true
	default:
		return false
	}
}

// requireAdmin enforces authentication on /api/v1 requests. Authentication is
// active once the single owner account has been initialized. It accepts:
//   - Cookie: drey_session=<owner session token>
//   - Authorization: Bearer <owner session token>
//   - Authorization: Bearer drey_pat_<personal access token>
//
// The schema-only OpenAPI document routes, the public auth status/setup/login
// endpoints, /docs and the Agent WebSocket (which authenticates with its own
// drey_ag_ token) are the only deliberate exceptions.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(withRequestMeta(r.Context(), requestMeta{
			Secure:   isSecureRequest(r, s.trustedProxies),
			ClientIP: clientIP(r),
		}))
		if !underAPIPrefix(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if isPublicOpenAPIDocumentRequest(r) || isAgentWebSocketRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		info, err := s.resolveRequestAuth(r.Context(), r)
		if err != nil {
			s.logger.Error("resolve authentication", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		r = r.WithContext(withRequestAuth(r.Context(), info))

		if isPublicAuthRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		initialized, err := s.store.IsOwnerInitialized(r.Context())
		if err != nil {
			s.logger.Error("read owner auth state", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		// Owner API token management is never available before setup and always
		// requires an authenticated owner identity.
		if isOwnerAPITokenRoute(r.URL.Path) && (!initialized || !info.Authenticated) {
			writeUnauthorized(w)
			return
		}
		// DREY_SETUP_TOKEN is the bootstrap secret. Until the owner exists it
		// gates every non-public /api/v1 route, not just POST /auth/setup.
		if !initialized && s.setupTokenConfigured {
			writeUnauthorized(w)
			return
		}
		if (initialized || isLogoutRequest(r)) && !info.Authenticated {
			writeUnauthorized(w)
			return
		}
		// Admin-of-admin endpoints (token CRUD and password change) require a
		// real cookie session: PATs and Bearer session tokens get 403, distinct
		// from the 401 returned for unauthenticated requests.
		if info.Authenticated && isCookieSessionOnlyAdminRoute(r.URL.Path) && !(info.ViaCookie && !info.ViaPAT) {
			writeCookieSessionRequired(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// cookieCrossOriginProtection applies Go's stdlib CSRF protection to mutating
// /api/v1 requests authenticated only by the session cookie. Bearer/PAT
// requests, safe methods, /hooks/*, /rest/* and the Agent WebSocket are never
// blocked.
func (s *Server) cookieCrossOriginProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !underAPIPrefix(r.URL.Path) || isAgentWebSocketRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		info := requestAuthFrom(r.Context())
		cookieAuthenticated := info.Authenticated && info.ViaCookie && !info.ViaBearer
		if !isPublicAuthMutation(r) && !cookieAuthenticated {
			next.ServeHTTP(w, r)
			return
		}
		if err := s.crossOrigin.Check(r); err != nil {
			writeError(w, http.StatusForbidden, "cross_origin_forbidden", "cross-origin request rejected")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) resolveRequestAuth(ctx context.Context, r *http.Request) (requestAuth, error) {
	var info requestAuth

	if token, ok := bearerToken(r); ok {
		if strings.HasPrefix(token, store.OwnerAPITokenScheme) {
			pat, err := s.store.VerifyOwnerAPIToken(ctx, token)
			switch {
			case err == nil:
				info.Authenticated = true
				info.ViaBearer = true
				info.ViaPAT = true
				info.PATID = pat.ID
				if err := s.store.TouchOwnerAPIToken(ctx, pat.ID, time.Now()); err != nil {
					s.logger.Error("touch owner API token", "error", err)
				}
			case isTokenRejection(err):
				// Fall through to cookie authentication or 401.
			default:
				return requestAuth{}, fmt.Errorf("verify owner API token: %w", err)
			}
		} else {
			session, username, err := s.verifyOwnerSessionToken(ctx, token)
			switch {
			case err == nil:
				info.Authenticated = true
				info.ViaBearer = true
				info.Username = username
				info.SessionID = session.ID
				info.SessionToken = session.TokenHash
			case isSessionRejection(err):
				// Fall through: other auth factors or the middleware decide.
			default:
				return requestAuth{}, fmt.Errorf("verify owner session: %w", err)
			}
		}
	}

	// Owner session via the drey_session cookie. Resolve it even when a bearer
	// token authenticated the request so logout can revoke both sessions.
	if cookie, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		token := strings.TrimSpace(cookie.Value)
		session, username, err := s.verifyOwnerSessionToken(ctx, token)
		switch {
		case err == nil:
			info.CookieSessionID = session.ID
			info.CookieToken = session.TokenHash
			info.ViaCookie = true
			if !info.Authenticated {
				info.Authenticated = true
				info.Username = username
				info.SessionID = session.ID
				info.SessionToken = session.TokenHash
			}
		case isSessionRejection(err):
			// Fall through: the cookie is simply not a valid session.
		default:
			return requestAuth{}, fmt.Errorf("verify owner session cookie: %w", err)
		}
	}

	if info.ViaPAT && info.Username == "" {
		if account, err := s.store.GetOwnerAccount(ctx); err == nil {
			info.Username = account.Username
		} else if !errors.Is(err, store.ErrNotFound) {
			return requestAuth{}, fmt.Errorf("load owner account: %w", err)
		}
	}

	return info, nil
}

// isSessionRejection reports whether a session verification error is a normal
// unauthenticated outcome rather than a store failure.
func isSessionRejection(err error) bool {
	return errors.Is(err, store.ErrSessionInvalid) || errors.Is(err, store.ErrSessionExpired)
}

func isTokenRejection(err error) bool {
	return errors.Is(err, store.ErrTokenInvalid) || errors.Is(err, store.ErrTokenRevoked) ||
		errors.Is(err, store.ErrTokenExpired)
}

func (s *Server) verifyOwnerSessionToken(ctx context.Context, token string) (*store.OwnerSession, string, error) {
	if strings.TrimSpace(token) == "" {
		return nil, "", store.ErrSessionInvalid
	}
	hash := hashOwnerSessionToken(token)
	session, err := s.store.VerifyOwnerSession(ctx, hash, time.Now())
	if err != nil {
		return nil, "", err
	}
	username := ""
	if account, err := s.store.GetOwnerAccount(ctx); err == nil {
		username = account.Username
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, "", err
	}
	return session, username, nil
}

func underAPIPrefix(path string) bool {
	return path == apiPrefix || strings.HasPrefix(path, apiPrefix+"/")
}

// isPublicOpenAPIDocumentRequest reports whether r targets one of Huma's
// schema-only OpenAPI document routes. These documents contain no secrets and
// must be readable by the public /docs UI. Exact path matching keeps every other
// /api/v1 route protected.
func isPublicOpenAPIDocumentRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch r.URL.Path {
	case apiPrefix + "/openapi.json",
		apiPrefix + "/openapi.yaml",
		apiPrefix + "/openapi-3.0.json",
		apiPrefix + "/openapi-3.0.yaml":
		return true
	default:
		return false
	}
}

// isAgentWebSocketRequest reports whether r targets the Agent WebSocket
// endpoint. That endpoint authenticates with its own drey_ag_ Bearer token, so
// it bypasses the human auth middleware and is guarded inside the agenthub Hub.
func isAgentWebSocketRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == apiPrefix+"/agents/ws"
}

func bearerToken(r *http.Request) (string, bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	prefix := bearerScheme + " "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="drey"`)
	writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing credentials")
}

// --- owner auth API ---------------------------------------------------------

type authStatusResponse struct {
	Initialized        bool   `json:"initialized"`
	AuthEnabled        bool   `json:"auth_enabled"`
	SetupTokenRequired bool   `json:"setup_token_required"`
	Authenticated      bool   `json:"authenticated"`
	Username           string `json:"username"`
}

type authStatusOutput struct{ Body authStatusResponse }

type authCredentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type authSetupRequest struct {
	Username    string              `json:"username"`
	Password    string              `json:"password"`
	SetupToken  string              `json:"setup_token,omitempty"`
	Preferences *preferencesRequest `json:"preferences,omitempty"`
}

type authSetupInput struct {
	Body authSetupRequest
}

type authCredentialsInput struct {
	Body authCredentialsRequest
}

type authSessionResponse struct {
	Username string `json:"username"`
}

type authSessionOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      authSessionResponse
}

type authLogoutOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      struct{}
}

type authPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type authPasswordInput struct {
	Body authPasswordRequest
}

type authPasswordOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      struct{}
}

func (s *Server) registerAuthOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getAuthStatus",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/auth/status",
		Summary:     "Owner auth status",
		Tags:        []string{"auth"},
	}, s.getAuthStatus)
	huma.Register(api, huma.Operation{
		OperationID:  "setupOwner",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/auth/setup",
		Summary:      "Create the single owner account and sign in",
		Tags:         []string{"auth"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.setupOwner)
	huma.Register(api, huma.Operation{
		OperationID:  "loginOwner",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/auth/login",
		Summary:      "Sign in as the owner",
		Tags:         []string{"auth"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.loginOwner)
	huma.Register(api, huma.Operation{
		OperationID: "logoutOwner",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/auth/logout",
		Summary:     "Sign out and revoke the current session",
		Tags:        []string{"auth"},
	}, s.logoutOwner)
	huma.Register(api, huma.Operation{
		OperationID:  "changeOwnerPassword",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/auth/password",
		Summary:      "Change the owner password and revoke all sessions",
		Tags:         []string{"auth"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.changeOwnerPassword)
	s.registerOwnerTokenOperations(api)
	s.registerPreferencesOperations(api)
}

func (s *Server) getAuthStatus(ctx context.Context, _ *struct{}) (*authStatusOutput, error) {
	initialized := false
	account, err := s.store.GetOwnerAccount(ctx)
	switch {
	case err == nil:
		initialized = true
	case errors.Is(err, store.ErrNotFound):
	default:
		return nil, apiError(err)
	}
	info := requestAuthFrom(ctx)
	username := ""
	if info.Authenticated && account != nil {
		username = account.Username
	}
	return &authStatusOutput{Body: authStatusResponse{
		Initialized:        initialized,
		AuthEnabled:        initialized,
		SetupTokenRequired: s.setupTokenConfigured,
		Authenticated:      info.Authenticated,
		Username:           username,
	}}, nil
}

func (s *Server) setupOwner(ctx context.Context, in *authSetupInput) (*authSessionOutput, error) {
	meta := requestMetaFrom(ctx)
	if s.loginLimiter.Blocked(meta.ClientIP) {
		return nil, huma.Error429TooManyRequests("too many setup attempts; try again later")
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	// Re-check under authMu so a parallel burst cannot race past the limiter and
	// perform more than loginRateLimit setup-token comparisons per window.
	if s.loginLimiter.Blocked(meta.ClientIP) {
		return nil, huma.Error429TooManyRequests("too many setup attempts; try again later")
	}
	initialized, err := s.store.IsOwnerInitialized(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	if initialized {
		return nil, huma.Error409Conflict("owner account is already initialized")
	}
	if s.setupTokenConfigured {
		provided := hashSetupToken(in.Body.SetupToken)
		if subtle.ConstantTimeCompare(provided[:], s.setupTokenHash[:]) != 1 {
			s.loginLimiter.RecordFailure(meta.ClientIP)
			return nil, huma.Error403Forbidden("invalid setup token")
		}
	}
	username := strings.TrimSpace(in.Body.Username)
	if username == "" {
		return nil, huma.Error400BadRequest("username must not be empty")
	}
	if err := validateOwnerPassword(in.Body.Password); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(in.Body.Password), ownerBcryptCost)
	if err != nil {
		return nil, huma.Error400BadRequest("password could not be hashed")
	}
	var initialPreferences *store.OwnerPreferences
	if in.Body.Preferences != nil {
		normalized, prefsErr := store.NormalizeOwnerPreferences(fromPreferencesRequest(*in.Body.Preferences))
		if prefsErr != nil {
			return nil, huma.Error400BadRequest(prefsErr.Error())
		}
		initialPreferences = &normalized
	}
	account, err := s.store.CreateOwnerAccount(ctx, store.CreateOwnerAccountParams{
		Username:     username,
		PasswordHash: string(passwordHash),
		Preferences:  initialPreferences,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, huma.Error409Conflict("owner account is already initialized")
		}
		return nil, apiError(err)
	}
	token, expiresAt, err := s.issueOwnerSession(ctx, account.Username)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        account.Username,
		Action:       "owner.setup",
		ResourceType: "owner_account",
		ResourceID:   "1",
		ResourceName: account.Username,
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       map[string]any{"username": account.Username},
	})
	return &authSessionOutput{
		SetCookie: []http.Cookie{newSessionCookie(token, expiresAt, meta.Secure)},
		Body:      authSessionResponse{Username: account.Username},
	}, nil
}

func (s *Server) loginOwner(ctx context.Context, in *authCredentialsInput) (*authSessionOutput, error) {
	meta := requestMetaFrom(ctx)
	if s.loginLimiter.Blocked(meta.ClientIP) {
		s.logger.Warn("login rate limited")
		return nil, huma.Error429TooManyRequests("too many login attempts; try again later")
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	// Re-check under authMu so a parallel burst cannot race past the limiter and
	// perform more than loginRateLimit password comparisons per window.
	if s.loginLimiter.Blocked(meta.ClientIP) {
		s.logger.Warn("login rate limited")
		return nil, huma.Error429TooManyRequests("too many login attempts; try again later")
	}
	fail := func() (*authSessionOutput, error) {
		s.loginLimiter.RecordFailure(meta.ClientIP)
		s.logger.Warn("login failed", "reason", "invalid_credentials")
		return nil, huma.Error401Unauthorized("invalid username or password")
	}
	username := strings.TrimSpace(in.Body.Username)
	password := in.Body.Password
	account, err := s.store.GetOwnerAccount(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		// Burn a bcrypt comparison so unknown-account timing matches a wrong
		// password, and always return the same 401.
		_ = bcrypt.CompareHashAndPassword([]byte(ownerDummyPasswordHash), []byte(password))
		return fail()
	}
	if username == "" || username != account.Username {
		_ = bcrypt.CompareHashAndPassword([]byte(ownerDummyPasswordHash), []byte(password))
		return fail()
	}
	if err := bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)); err != nil {
		return fail()
	}
	token, expiresAt, err := s.issueOwnerSession(ctx, account.Username)
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        account.Username,
		Action:       "owner.login",
		ResourceType: "owner_account",
		ResourceID:   "1",
		ResourceName: account.Username,
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       map[string]any{"username": account.Username},
	})
	return &authSessionOutput{
		SetCookie: []http.Cookie{newSessionCookie(token, expiresAt, meta.Secure)},
		Body:      authSessionResponse{Username: account.Username},
	}, nil
}

func (s *Server) logoutOwner(ctx context.Context, _ *struct{}) (*authLogoutOutput, error) {
	info := requestAuthFrom(ctx)
	revokedHash := ""
	if info.SessionToken != "" {
		if err := s.store.DeleteOwnerSessionByTokenHash(ctx, info.SessionToken); err == nil || errors.Is(err, store.ErrNotFound) {
			revokedHash = info.SessionToken
		} else {
			return nil, apiError(err)
		}
	}
	if info.CookieToken != "" && info.CookieToken != revokedHash {
		if err := s.store.DeleteOwnerSessionByTokenHash(ctx, info.CookieToken); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
	}
	actor := info.Username
	if actor == "" {
		actor = "owner"
	}
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        actor,
		Action:       "owner.logout",
		ResourceType: "owner_account",
		ResourceID:   "1",
		ResourceName: actor,
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       map[string]any{},
	})
	return &authLogoutOutput{
		SetCookie: []http.Cookie{clearSessionCookie(requestMetaFrom(ctx).Secure)},
		Body:      struct{}{},
	}, nil
}

// changeOwnerPassword verifies the current password, updates the bcrypt hash
// and atomically revokes every existing owner session. The current session is
// revoked too: the caller receives a cleared cookie and must sign in again with
// the new password.
//
// The endpoint itself requires a cookie session (PATs and Bearer session tokens
// are rejected with 403 by requireAdmin and the defense-in-depth check below).
// Personal API tokens are intentionally NOT revoked by a password change: they
// are independent lifetime credentials managed explicitly via /auth/tokens.
func (s *Server) changeOwnerPassword(ctx context.Context, in *authPasswordInput) (*authPasswordOutput, error) {
	if err := requireCookieSessionAuth(ctx); err != nil {
		return nil, err
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	account, err := s.store.GetOwnerAccount(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(in.Body.CurrentPassword)); err != nil {
		return nil, huma.Error401Unauthorized("current password is incorrect")
	}
	if err := validateOwnerPassword(in.Body.NewPassword); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(in.Body.NewPassword), ownerBcryptCost)
	if err != nil {
		return nil, huma.Error400BadRequest("password could not be hashed")
	}
	updated, revocations, err := s.store.UpdateOwnerPasswordAndRevokeSessions(ctx, string(passwordHash))
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        updated.Username,
		Action:       "owner.password_change",
		ResourceType: "owner_account",
		ResourceID:   "1",
		ResourceName: updated.Username,
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       map[string]any{"revoked_sessions": revocations},
	})
	return &authPasswordOutput{
		SetCookie: []http.Cookie{clearSessionCookie(requestMetaFrom(ctx).Secure)},
		Body:      struct{}{},
	}, nil
}

// requireCookieSessionAuth is the handler-level defense-in-depth check for
// admin-of-admin endpoints: a real cookie session is required, not a Bearer
// session token or a personal access token.
func requireCookieSessionAuth(ctx context.Context) error {
	info := requestAuthFrom(ctx)
	if !info.Authenticated {
		return huma.Error401Unauthorized("authentication required")
	}
	if !info.ViaCookie || info.ViaPAT {
		return huma.Error403Forbidden("cookie session authentication is required for this endpoint")
	}
	return nil
}

func validateOwnerPassword(password string) error {
	if len([]byte(password)) < minOwnerPasswordBytes {
		return fmt.Errorf("password must be at least %d characters", minOwnerPasswordBytes)
	}
	if len([]byte(password)) > 72 {
		return fmt.Errorf("password must be at most 72 bytes")
	}
	return nil
}

func (s *Server) issueOwnerSession(ctx context.Context, _ string) (string, time.Time, error) {
	token, err := generateOwnerSessionToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now()
	expiresAt := now.Add(ownerSessionTTL)
	if _, err := s.store.CreateOwnerSession(ctx, store.CreateOwnerSessionParams{
		TokenHash: hashOwnerSessionToken(token),
		ExpiresAt: expiresAt,
	}); err != nil {
		return "", time.Time{}, err
	}
	// Opportunistic cleanup keeps expired sessions from accumulating.
	_, _ = s.store.DeleteExpiredOwnerSessions(ctx, now)
	return token, expiresAt, nil
}

func generateOwnerSessionToken() (string, error) {
	buf := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("api: generate session token: %w", err)
	}
	return sessionTokenScheme + base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashOwnerSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newSessionCookie(token string, expiresAt time.Time, secure bool) http.Cookie {
	return http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		Expires:  expiresAt.UTC(),
		MaxAge:   int(ownerSessionTTL / time.Second),
	}
}

func clearSessionCookie(secure bool) http.Cookie {
	return http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		Expires:  time.Unix(1, 0).UTC(),
		MaxAge:   -1,
	}
}
