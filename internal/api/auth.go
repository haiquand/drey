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
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/crypto/bcrypt"

	"github.com/haiquand/drey/internal/store"
)

const (
	// EnvAdminToken holds the single-admin bearer token directly.
	EnvAdminToken = "DREY_ADMIN_TOKEN"
	// EnvAdminTokenFile points at a file holding the admin bearer token.
	EnvAdminTokenFile = "DREY_ADMIN_TOKEN_FILE"

	// SessionCookieName is the HttpOnly cookie holding the owner session token.
	SessionCookieName = "drey_session"

	// maxAdminTokenFileBytes bounds how much is read from EnvAdminTokenFile.
	maxAdminTokenFileBytes = 4096
	// minAdminTokenBytes is the minimum length accepted for an admin token.
	minAdminTokenBytes = 16
	// bearerScheme is the Authorization scheme used by the admin token.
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
)

// LoadAdminTokenFromEnv resolves the single-admin bearer token from
// DREY_ADMIN_TOKEN or DREY_ADMIN_TOKEN_FILE.
//
// An empty token means "authentication disabled" and is returned as ("", nil).
// Configuring both sources at once is rejected. The file is read through a
// bounded reader and the token is trimmed, so a trailing newline from
// `openssl rand -hex 32 > token.txt` is accepted. The token is never logged.
func LoadAdminTokenFromEnv(getenv func(string) string, openFile func(string) (io.ReadCloser, error)) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if openFile == nil {
		openFile = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	}
	inline := strings.TrimSpace(getenv(EnvAdminToken))
	path := strings.TrimSpace(getenv(EnvAdminTokenFile))
	switch {
	case inline == "" && path == "":
		return "", nil
	case inline != "" && path != "":
		return "", fmt.Errorf("set only one of %s or %s", EnvAdminToken, EnvAdminTokenFile)
	case inline != "":
		return validateAdminToken(inline)
	}

	file, err := openFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot open admin token file: %v", err)
	}
	defer func() { _ = file.Close() }()
	material, err := io.ReadAll(io.LimitReader(file, maxAdminTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read admin token file: %v", err)
	}
	if len(material) > maxAdminTokenFileBytes {
		return "", fmt.Errorf("admin token file exceeds %d bytes", maxAdminTokenFileBytes)
	}
	return validateAdminToken(strings.TrimSpace(string(material)))
}

func validateAdminToken(token string) (string, error) {
	if len(token) < minAdminTokenBytes {
		return "", fmt.Errorf("admin token must be at least %d bytes; generate one with `openssl rand -hex 32` and set %s or %s",
			minAdminTokenBytes, EnvAdminToken, EnvAdminTokenFile)
	}
	if hasControlChars(token) {
		return "", fmt.Errorf("admin token must not contain control characters; use a single line from `openssl rand -hex 32`")
	}
	return token, nil
}

func hashAdminToken(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

// requestAuth is the authenticated identity resolved by requireAdmin for one
// request. It never stores plaintext tokens or hashes in logs or responses.
type requestAuth struct {
	Authenticated   bool
	ViaAdminToken   bool
	Username        string
	SessionID       string
	SessionToken    string // raw cookie/bearer token for logout revocation
	CookieSessionID string
	CookieToken     string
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

// requireAdmin enforces authentication on /api/v1 requests. Authentication is
// active when either DREY_ADMIN_TOKEN/DREY_ADMIN_TOKEN_FILE is configured or
// the single owner account has been initialized. It accepts:
//   - Authorization: Bearer <DREY_ADMIN_TOKEN>
//   - Authorization: Bearer <owner session token>
//   - Cookie: drey_session=<owner session token>
//
// The schema-only OpenAPI document routes, the public auth status/setup/login
// endpoints, /docs and the Agent WebSocket (which authenticates with its own
// drey_ag_ token) are the only deliberate exceptions.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		authRequired := s.tokenAuthConfigured || initialized
		if (authRequired || isLogoutRequest(r)) && !info.Authenticated {
			writeUnauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) resolveRequestAuth(ctx context.Context, r *http.Request) (requestAuth, error) {
	var info requestAuth

	// Admin bearer token. Constant-time comparison against the configured hash.
	if token, ok := bearerToken(r); ok && s.tokenAuthConfigured {
		candidate := hashAdminToken(token)
		if subtle.ConstantTimeCompare(candidate[:], s.adminTokenHash[:]) == 1 {
			info.Authenticated = true
			info.ViaAdminToken = true
		}
	}

	// Owner session via Bearer. Skip when the bearer already matched the admin
	// token so the admin token is never looked up as a session hash. Only an
	// invalid or expired session means "not authenticated"; any other store
	// error (for example a transient SQLITE_BUSY) propagates so middleware logs
	// it and returns 500 instead of masking it as a 401.
	if !info.ViaAdminToken {
		if token, ok := bearerToken(r); ok {
			session, username, err := s.verifyOwnerSessionToken(ctx, token)
			switch {
			case err == nil:
				info.Authenticated = true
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

	// Owner session via the drey_session cookie. Resolve it even when the admin
	// bearer token authenticated the request so logout can revoke both.
	if cookie, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		token := strings.TrimSpace(cookie.Value)
		session, username, err := s.verifyOwnerSessionToken(ctx, token)
		switch {
		case err == nil:
			info.CookieSessionID = session.ID
			info.CookieToken = session.TokenHash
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

	return info, nil
}

// isSessionRejection reports whether a session verification error is a normal
// unauthenticated outcome rather than a store failure.
func isSessionRejection(err error) bool {
	return errors.Is(err, store.ErrSessionInvalid) || errors.Is(err, store.ErrSessionExpired)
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
// must be readable by the public /docs UI, which cannot attach the admin Bearer
// token. Exact path matching keeps every other /api/v1 route protected.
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
// it bypasses the human/admin bearer token middleware and is guarded inside
// the agenthub Hub instead.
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
	writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing admin token")
}

// --- owner auth API ---------------------------------------------------------

type authStatusResponse struct {
	Initialized         bool   `json:"initialized"`
	AuthEnabled         bool   `json:"auth_enabled"`
	TokenAuthConfigured bool   `json:"token_auth_configured"`
	Authenticated       bool   `json:"authenticated"`
	Username            string `json:"username"`
}

type authStatusOutput struct{ Body authStatusResponse }

type authCredentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type authCredentialsInput struct {
	Body authCredentialsRequest
}

type authSessionResponse struct {
	Username string `json:"username"`
	Token    string `json:"token"`
}

type authSessionOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      authSessionResponse
}

type authLogoutOutput struct {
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
}

func (s *Server) getAuthStatus(ctx context.Context, _ *struct{}) (*authStatusOutput, error) {
	initialized := false
	username := ""
	account, err := s.store.GetOwnerAccount(ctx)
	switch {
	case err == nil:
		initialized = true
	case errors.Is(err, store.ErrNotFound):
	default:
		return nil, apiError(err)
	}
	info := requestAuthFrom(ctx)
	if info.Authenticated && account != nil {
		username = account.Username
	}
	authEnabled := s.tokenAuthConfigured || initialized
	return &authStatusOutput{Body: authStatusResponse{
		Initialized:         initialized,
		AuthEnabled:         authEnabled,
		TokenAuthConfigured: s.tokenAuthConfigured,
		Authenticated:       info.Authenticated,
		Username:            username,
	}}, nil
}

func (s *Server) setupOwner(ctx context.Context, in *authCredentialsInput) (*authSessionOutput, error) {
	initialized, err := s.store.IsOwnerInitialized(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	if initialized {
		return nil, huma.Error409Conflict("owner account is already initialized")
	}
	username := strings.TrimSpace(in.Body.Username)
	if username == "" {
		return nil, huma.Error400BadRequest("username must not be empty")
	}
	if err := validateOwnerPassword(in.Body.Password); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(in.Body.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, huma.Error400BadRequest("password could not be hashed")
	}
	account, err := s.store.CreateOwnerAccount(ctx, store.CreateOwnerAccountParams{
		Username:     username,
		PasswordHash: string(passwordHash),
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
		SetCookie: []http.Cookie{newSessionCookie(token, expiresAt)},
		Body:      authSessionResponse{Username: account.Username, Token: token},
	}, nil
}

func (s *Server) loginOwner(ctx context.Context, in *authCredentialsInput) (*authSessionOutput, error) {
	username := strings.TrimSpace(in.Body.Username)
	password := in.Body.Password
	account, err := s.store.GetOwnerAccount(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		// Burn a bcrypt comparison so unknown-account timing matches a wrong
		// password, and always return the same 401.
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return nil, huma.Error401Unauthorized("invalid username or password")
	}
	if username == "" || username != account.Username {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return nil, huma.Error401Unauthorized("invalid username or password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)); err != nil {
		return nil, huma.Error401Unauthorized("invalid username or password")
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
		SetCookie: []http.Cookie{newSessionCookie(token, expiresAt)},
		Body:      authSessionResponse{Username: account.Username, Token: token},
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
		SetCookie: []http.Cookie{clearSessionCookie()},
		Body:      struct{}{},
	}, nil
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

func newSessionCookie(token string, expiresAt time.Time) http.Cookie {
	return http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  expiresAt.UTC(),
		MaxAge:   int(ownerSessionTTL / time.Second),
	}
}

func clearSessionCookie() http.Cookie {
	return http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(1, 0).UTC(),
		MaxAge:   -1,
	}
}
