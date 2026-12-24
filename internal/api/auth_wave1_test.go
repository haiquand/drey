package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSessionCookieFlagsAndSecureTransport(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	setup := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123",
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d: %s", setup.Code, setup.Body.String())
	}
	cookie := setup.Result().Cookies()[0]
	if cookie.Name != SessionCookieName || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode ||
		cookie.Path != "/" || cookie.Secure {
		t.Fatalf("plain HTTP setup cookie = %+v", cookie)
	}

	loginWith := func(remoteAddr, forwardedProto string, tlsState *tls.ConnectionState) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
		req.Header.Set("Content-Type", "application/json")
		if forwardedProto != "" {
			req.Header.Set("X-Forwarded-Proto", forwardedProto)
		}
		if remoteAddr != "" {
			req.RemoteAddr = remoteAddr
		}
		req.TLS = tlsState
		rec := httptest.NewRecorder()
		env.server.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec
	}

	// X-Forwarded-Proto: https from a loopback proxy (the default trusted peer)
	// marks the cookie Secure.
	loopback := loginWith("127.0.0.1:4321", "https", nil)
	if !loopback.Result().Cookies()[0].Secure {
		t.Fatalf("loopback X-Forwarded-Proto https cookie not Secure: %+v", loopback.Result().Cookies()[0])
	}
	ipv6Loopback := loginWith("[::1]:4321", "https", nil)
	if !ipv6Loopback.Result().Cookies()[0].Secure {
		t.Fatalf("IPv6 loopback X-Forwarded-Proto https cookie not Secure: %+v", ipv6Loopback.Result().Cookies()[0])
	}

	// The same header from an untrusted peer must NOT mark the cookie Secure.
	untrusted := loginWith("203.0.113.9:4321", "https", nil)
	if untrusted.Result().Cookies()[0].Secure {
		t.Fatalf("untrusted X-Forwarded-Proto https cookie was Secure: %+v", untrusted.Result().Cookies()[0])
	}

	// Direct TLS always marks the cookie Secure, even from an untrusted peer.
	directTLS := loginWith("203.0.113.9:4321", "", &tls.ConnectionState{})
	if !directTLS.Result().Cookies()[0].Secure {
		t.Fatalf("TLS login cookie not Secure: %+v", directTLS.Result().Cookies()[0])
	}
}

func TestTrustedProxyCIDRControlsXFP(t *testing.T) {
	t.Parallel()
	proxies, err := ParseTrustedProxies("10.20.0.0/16, 192.0.2.10")
	if err != nil {
		t.Fatalf("ParseTrustedProxies() error = %v", err)
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.TrustedProxies = proxies })
	env.initializeOwner(t)

	loginFrom := func(remoteAddr string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		env.server.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login from %s status = %d: %s", remoteAddr, rec.Code, rec.Body.String())
		}
		return rec
	}

	if !loginFrom("10.20.1.5:4321").Result().Cookies()[0].Secure {
		t.Fatal("configured CIDR proxy XFP did not yield Secure cookie")
	}
	if !loginFrom("192.0.2.10:4321").Result().Cookies()[0].Secure {
		t.Fatal("configured single-IP proxy XFP did not yield Secure cookie")
	}
	if loginFrom("10.21.1.5:4321").Result().Cookies()[0].Secure {
		t.Fatal("unlisted peer XFP unexpectedly yielded Secure cookie")
	}
	// Once DREY_TRUSTED_PROXIES is configured, loopback is not implicitly trusted.
	if loginFrom("127.0.0.1:4321").Result().Cookies()[0].Secure {
		t.Fatal("loopback XFP was trusted after explicit proxy configuration")
	}
}

func TestSetupTokenGate(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.SetupToken = "setup-gate-secret-2026" })

	status := env.request(http.MethodGet, "/api/v1/auth/status", nil)
	var st authStatusResponse
	decodeBody(t, status, &st)
	if !st.SetupTokenRequired {
		t.Fatalf("setup_token_required = false, want true")
	}

	missing := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123",
	})
	if missing.Code != http.StatusForbidden {
		t.Fatalf("setup without setup_token status = %d, want 403", missing.Code)
	}
	wrong := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123", "setup_token": "wrong-setup-token-2026",
	})
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("setup with wrong setup_token status = %d, want 403", wrong.Code)
	}
	ok := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123", "setup_token": "setup-gate-secret-2026",
	})
	if ok.Code != http.StatusOK {
		t.Fatalf("setup with setup_token status = %d: %s", ok.Code, ok.Body.String())
	}
}

func TestLoginIPRateLimit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.initializeOwner(t)

	login := func(password string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"username":"owner","password":"`+password+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.10:4321"
		rec := httptest.NewRecorder()
		env.server.Router().ServeHTTP(rec, req)
		return rec.Code
	}

	for attempt := 1; attempt <= loginRateLimit; attempt++ {
		if code := login("wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("failed attempt %d status = %d, want 401", attempt, code)
		}
	}
	if code := login("wrong-password"); code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited attempt status = %d, want 429", code)
	}
	if code := login("owner-password-123"); code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited correct password status = %d, want 429", code)
	}

	// A different IP is unaffected.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.11:4321"
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("other IP login status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestChangePasswordRevokesAllSessions(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	firstToken := env.initializeOwner(t)

	login := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	})
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d: %s", login.Code, login.Body.String())
	}
	secondToken := login.Result().Cookies()[0].Value
	if secondToken == firstToken {
		t.Fatal("login did not issue a fresh session token")
	}

	// Wrong current password must not change state.
	wrong := env.requestWithCookie(http.MethodPost, "/api/v1/auth/password", firstToken, map[string]any{
		"current_password": "wrong-current", "new_password": "new-owner-password-456",
	})
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password status = %d, want 401", wrong.Code)
	}

	changed := env.requestWithCookie(http.MethodPost, "/api/v1/auth/password", firstToken, map[string]any{
		"current_password": "owner-password-123", "new_password": "new-owner-password-456",
	})
	if changed.Code != http.StatusOK {
		t.Fatalf("password change status = %d: %s", changed.Code, changed.Body.String())
	}
	cleared := changed.Result().Cookies()
	if len(cleared) == 0 || cleared[0].Name != SessionCookieName || cleared[0].MaxAge >= 0 || cleared[0].Value != "" {
		t.Fatalf("password change cookie = %+v, want cleared", cleared)
	}
	// Every existing session, including the current one, is gone.
	sessions, err := env.store.ListOwnerSessions(ctx)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("sessions after password change = %+v, %v", sessions, err)
	}
	for _, token := range []string{firstToken, secondToken} {
		if rec := env.requestWithCookie(http.MethodGet, "/api/v1/state", token, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("old session still valid: %d", rec.Code)
		}
	}
	if rec := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d, want 401", rec.Code)
	}
	if rec := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "new-owner-password-456",
	}); rec.Code != http.StatusOK {
		t.Fatalf("new password login status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCrossOriginProtectionScopes(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) {
		cfg.GitSyncs = &fakeGitSyncEngine{}
	})
	ownerToken := env.initializeOwner(t)

	// Cookie-authenticated cross-origin mutating /api/v1 request is blocked.
	cross := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"Cookie":         SessionCookieName + "=" + ownerToken,
		"Sec-Fetch-Site": "cross-site",
		"Origin":         "https://evil.example",
	})
	if cross.Code != http.StatusForbidden {
		t.Fatalf("cross-origin cookie POST status = %d, want 403: %s", cross.Code, cross.Body.String())
	}
	// Same-origin is allowed (and the logout succeeds).
	same := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"Cookie":         SessionCookieName + "=" + ownerToken,
		"Sec-Fetch-Site": "same-origin",
	})
	if same.Code != http.StatusOK {
		t.Fatalf("same-origin cookie POST status = %d: %s", same.Code, same.Body.String())
	}

	// Re-login for the remaining checks.
	login := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	})
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d", login.Code)
	}
	freshToken := login.Result().Cookies()[0].Value

	// Safe methods are never blocked.
	get := env.requestWithHeaders(http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Cookie":         SessionCookieName + "=" + freshToken,
		"Sec-Fetch-Site": "cross-site",
	})
	if get.Code != http.StatusOK {
		t.Fatalf("cross-origin cookie GET status = %d, want 200", get.Code)
	}

	// Bearer-authenticated mutating requests are never blocked.
	tokenCreated := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", freshToken, map[string]any{"name": "automation"})
	if tokenCreated.Code != http.StatusCreated {
		t.Fatalf("create API token status = %d: %s", tokenCreated.Code, tokenCreated.Body.String())
	}
	var pat ownerAPITokenResponse
	decodeBody(t, tokenCreated, &pat)
	bearer := env.requestWithHeaders(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "cross-origin-pat-source", "paths": []string{"/data"},
	}, map[string]string{
		"Authorization":  "Bearer " + pat.Token,
		"Sec-Fetch-Site": "cross-site",
		"Origin":         "https://evil.example",
	})
	if bearer.Code == http.StatusForbidden {
		t.Fatalf("cross-origin bearer POST was blocked: %s", bearer.Body.String())
	}
	if bearer.Code != http.StatusCreated {
		t.Fatalf("cross-origin bearer POST status = %d: %s", bearer.Code, bearer.Body.String())
	}
	cookieAndBearer := env.requestWithHeaders(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "cross-origin-both-source", "paths": []string{"/data"},
	}, map[string]string{
		"Authorization":  "Bearer " + pat.Token,
		"Cookie":         SessionCookieName + "=" + freshToken,
		"Sec-Fetch-Site": "cross-site",
	})
	if cookieAndBearer.Code == http.StatusForbidden {
		t.Fatalf("cross-origin request with valid Bearer was blocked by cookie: %s", cookieAndBearer.Body.String())
	}

	// /hooks/* webhooks are outside the /api/v1 cookie CSRF scope.
	hook := env.requestWithHeaders(http.MethodPost, "/hooks/github/sync/missing", map[string]any{}, map[string]string{
		"Cookie":         SessionCookieName + "=" + freshToken,
		"Sec-Fetch-Site": "cross-site",
		"Origin":         "https://evil.example",
	})
	if hook.Code == http.StatusForbidden {
		t.Fatalf("webhook POST was blocked by CrossOriginProtection: %s", hook.Body.String())
	}

	// Agent WebSocket upgrade path is not blocked by CrossOriginProtection.
	ws := env.requestWithHeaders(http.MethodGet, "/api/v1/agents/ws", nil, map[string]string{
		"Cookie":         SessionCookieName + "=" + freshToken,
		"Sec-Fetch-Site": "cross-site",
		"Upgrade":        "websocket",
		"Connection":     "Upgrade",
	})
	if ws.Code == http.StatusForbidden {
		t.Fatalf("agent websocket path was blocked by CrossOriginProtection: %s", ws.Body.String())
	}
}

func TestOwnerAPITokenCRUDAuthAndLastUsed(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)

	create := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "ci"})
	if create.Code != http.StatusCreated {
		t.Fatalf("create token status = %d: %s", create.Code, create.Body.String())
	}
	var created ownerAPITokenResponse
	decodeBody(t, create, &created)
	if !strings.HasPrefix(created.Token, "drey_pat_") {
		t.Fatalf("created token = %q, want drey_pat_ prefix", created.Token)
	}
	if created.Name != "ci" || created.Prefix == "" || created.Fingerprint == "" || created.Masked == "" {
		t.Fatalf("created response = %+v", created)
	}
	if strings.Contains(create.Body.String(), "token_hash") || strings.Contains(create.Body.String(), created.Fingerprint+created.Fingerprint) {
		t.Fatalf("create response leaked hash metadata: %s", create.Body.String())
	}

	// Duplicate name conflicts.
	if rec := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "ci"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate token name status = %d, want 409", rec.Code)
	}
	if rec := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": " "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank token name status = %d, want 400", rec.Code)
	}

	// List never includes plaintext or hash.
	list := env.requestWithCookie(http.MethodGet, "/api/v1/auth/tokens", ownerToken, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list tokens status = %d", list.Code)
	}
	if strings.Contains(list.Body.String(), created.Token) {
		t.Fatalf("list leaked plaintext token: %s", list.Body.String())
	}
	var listed ownerAPITokenListResponse
	decodeBody(t, list, &listed)
	if len(listed.Tokens) != 1 || listed.Tokens[0].Token != "" || listed.Tokens[0].LastUsedAt != nil {
		t.Fatalf("listed tokens = %+v", listed.Tokens)
	}
	// Verify the stored token hash is SHA-256 of plaintext and not serialised.
	stored, err := env.store.VerifyOwnerAPIToken(context.Background(), created.Token)
	if err != nil {
		t.Fatalf("VerifyOwnerAPIToken() error = %v", err)
	}
	if stored.TokenHash == created.Token || stored.TokenHash != hashString(created.Token) {
		t.Fatalf("stored token hash = %q, want SHA-256", stored.TokenHash)
	}
	if strings.Contains(list.Body.String(), stored.TokenHash) {
		t.Fatalf("list leaked token hash: %s", list.Body.String())
	}

	// PAT authenticates requireAdmin (including token management).
	authList := env.requestWithToken(http.MethodGet, "/api/v1/state", created.Token)
	if authList.Code != http.StatusOK {
		t.Fatalf("PAT auth status = %d: %s", authList.Code, authList.Body.String())
	}
	// last_used_at is persisted on first use.
	afterUse := env.requestWithCookie(http.MethodGet, "/api/v1/auth/tokens", ownerToken, nil)
	var afterList ownerAPITokenListResponse
	decodeBody(t, afterUse, &afterList)
	if len(afterList.Tokens) != 1 || afterList.Tokens[0].LastUsedAt == nil {
		t.Fatalf("last_used_at not updated: %+v", afterList.Tokens)
	}

	// Revoke via DELETE, then the PAT is rejected.
	revoke := env.requestWithCookie(http.MethodDelete, "/api/v1/auth/tokens/"+created.ID, ownerToken, nil)
	if revoke.Code != http.StatusNoContent {
		t.Fatalf("revoke token status = %d: %s", revoke.Code, revoke.Body.String())
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", created.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked PAT status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithCookie(http.MethodDelete, "/api/v1/auth/tokens/missing", ownerToken, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing token revoke status = %d, want 404", rec.Code)
	}
	revokedList := env.requestWithCookie(http.MethodGet, "/api/v1/auth/tokens", ownerToken, nil)
	var revokedBody ownerAPITokenListResponse
	decodeBody(t, revokedList, &revokedBody)
	if len(revokedBody.Tokens) != 1 || revokedBody.Tokens[0].RevokedAt == nil {
		t.Fatalf("revoked_at not persisted: %+v", revokedBody.Tokens)
	}
	// PATs are admin credentials for normal APIs but cannot administer tokens
	// themselves: token CRUD requires a cookie session and returns 403.
	second := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "automation"})
	if second.Code != http.StatusCreated {
		t.Fatalf("create second token status = %d: %s", second.Code, second.Body.String())
	}
	var secondToken ownerAPITokenResponse
	decodeBody(t, second, &secondToken)
	patCreate := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "via-pat"}, map[string]string{
		"Authorization": "Bearer " + secondToken.Token,
	})
	if patCreate.Code != http.StatusForbidden {
		t.Fatalf("PAT create token status = %d, want 403: %s", patCreate.Code, patCreate.Body.String())
	}
	if !strings.Contains(patCreate.Body.String(), "cookie_session_required") {
		t.Fatalf("PAT create token body = %s, want cookie_session_required code", patCreate.Body.String())
	}
	patList := env.requestWithToken(http.MethodGet, "/api/v1/auth/tokens", secondToken.Token)
	if patList.Code != http.StatusForbidden {
		t.Fatalf("PAT token list status = %d, want 403: %s", patList.Code, patList.Body.String())
	}
	patRevoke := env.requestWithHeaders(http.MethodDelete, "/api/v1/auth/tokens/"+secondToken.ID, nil, map[string]string{
		"Authorization": "Bearer " + secondToken.Token,
	})
	if patRevoke.Code != http.StatusForbidden {
		t.Fatalf("PAT revoke token status = %d, want 403: %s", patRevoke.Code, patRevoke.Body.String())
	}
	// The token survived the rejected PAT revoke and still works for normal APIs.
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", secondToken.Token); rec.Code != http.StatusOK {
		t.Fatalf("PAT normal API auth status = %d: %s", rec.Code, rec.Body.String())
	}

	// A Bearer session token is also not sufficient for admin-of-admin routes.
	bearerList := env.requestWithToken(http.MethodGet, "/api/v1/auth/tokens", ownerToken)
	if bearerList.Code != http.StatusForbidden {
		t.Fatalf("bearer session token list status = %d, want 403: %s", bearerList.Code, bearerList.Body.String())
	}
	bearerCreate := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "via-bearer"}, map[string]string{
		"Authorization": "Bearer " + ownerToken,
	})
	if bearerCreate.Code != http.StatusForbidden {
		t.Fatalf("bearer session token create status = %d, want 403: %s", bearerCreate.Code, bearerCreate.Body.String())
	}
	bearerRevoke := env.requestWithHeaders(http.MethodDelete, "/api/v1/auth/tokens/"+secondToken.ID, nil, map[string]string{
		"Authorization": "Bearer " + ownerToken,
	})
	if bearerRevoke.Code != http.StatusForbidden {
		t.Fatalf("bearer session token revoke status = %d, want 403: %s", bearerRevoke.Code, bearerRevoke.Body.String())
	}
	// Mixed PAT + cookie request is still PAT-authenticated and rejected.
	mixedCreate := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "mixed"}, map[string]string{
		"Authorization": "Bearer " + secondToken.Token,
		"Cookie":        SessionCookieName + "=" + ownerToken,
	})
	if mixedCreate.Code != http.StatusForbidden {
		t.Fatalf("mixed PAT+cookie create token status = %d, want 403: %s", mixedCreate.Code, mixedCreate.Body.String())
	}
	// Only cookie-session creation persists a new token.
	cookieCreate := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "via-cookie"})
	if cookieCreate.Code != http.StatusCreated {
		t.Fatalf("cookie create token status = %d: %s", cookieCreate.Code, cookieCreate.Body.String())
	}
}

func TestLoginIPRateLimitParallelBurstStopsAtLimit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.initializeOwner(t)

	const burst = loginRateLimit + 12
	const ip = "203.0.113.40"
	start := make(chan struct{})
	codes := make([]int, burst)
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				strings.NewReader(`{"username":"owner","password":"wrong-password"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = ip + ":4321"
			rec := httptest.NewRecorder()
			env.server.Router().ServeHTTP(rec, req)
			codes[idx] = rec.Code
		}(i)
	}
	close(start)
	wg.Wait()

	unauthorized, limited := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusUnauthorized:
			unauthorized++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Fatalf("unexpected burst status %d", code)
		}
	}
	if unauthorized != loginRateLimit || limited != burst-loginRateLimit {
		t.Fatalf("burst statuses: 401=%d 429=%d, want 401=%d 429=%d", unauthorized, limited, loginRateLimit, burst-loginRateLimit)
	}
	if got := limiterFailureCount(env.server.loginLimiter, ip); got != loginRateLimit {
		t.Fatalf("recorded failures = %d, want %d", got, loginRateLimit)
	}
	// Subsequent attempts, even with the correct password, are rate-limited.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":4321"
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("subsequent login status = %d, want 429", rec.Code)
	}
}

func TestSetupIPRateLimitParallelBurstStopsAtLimit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.SetupToken = "setup-gate-secret-2026" })
	const burst = loginRateLimit + 12
	const ip = "203.0.113.41"
	start := make(chan struct{})
	codes := make([]int, burst)
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
				strings.NewReader(`{"username":"owner","password":"owner-password-123","setup_token":"wrong-setup-token-2026"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = ip + ":4321"
			rec := httptest.NewRecorder()
			env.server.Router().ServeHTTP(rec, req)
			codes[idx] = rec.Code
		}(i)
	}
	close(start)
	wg.Wait()

	forbidden, limited := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusForbidden:
			forbidden++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Fatalf("unexpected burst status %d", code)
		}
	}
	if forbidden != loginRateLimit || limited != burst-loginRateLimit {
		t.Fatalf("burst statuses: 403=%d 429=%d, want 403=%d 429=%d", forbidden, limited, loginRateLimit, burst-loginRateLimit)
	}
	if got := limiterFailureCount(env.server.loginLimiter, ip); got != loginRateLimit {
		t.Fatalf("recorded failures = %d, want %d", got, loginRateLimit)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
		strings.NewReader(`{"username":"owner","password":"owner-password-123","setup_token":"setup-gate-secret-2026"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":4321"
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("subsequent setup status = %d, want 429", rec.Code)
	}
}

func limiterFailureCount(l *loginRateLimiter, key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.attempts[key])
}

func TestPasswordChangeCookieOnlyAndPATSurvives(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)

	created := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "lifetime"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create token status = %d: %s", created.Code, created.Body.String())
	}
	var pat ownerAPITokenResponse
	decodeBody(t, created, &pat)

	change := map[string]any{
		"current_password": "owner-password-123",
		"new_password":     "new-owner-password-456",
	}
	// PAT and Bearer session credentials get 403, not 401.
	if rec := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/password", change, map[string]string{
		"Authorization": "Bearer " + pat.Token,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("PAT password change status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/password", change, map[string]string{
		"Authorization": "Bearer " + ownerToken,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("bearer session password change status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/password", change, map[string]string{
		"Authorization": "Bearer " + pat.Token,
		"Cookie":        SessionCookieName + "=" + ownerToken,
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("mixed PAT+cookie password change status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	// Password is unchanged after the rejected attempts.
	if rec := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}); rec.Code != http.StatusOK {
		t.Fatalf("old password login after rejected changes status = %d", rec.Code)
	}

	changed := env.requestWithCookie(http.MethodPost, "/api/v1/auth/password", ownerToken, change)
	if changed.Code != http.StatusOK {
		t.Fatalf("cookie password change status = %d: %s", changed.Code, changed.Body.String())
	}
	// Sessions are revoked, but the personal API token is a lifetime credential.
	if rec := env.requestWithCookie(http.MethodGet, "/api/v1/state", ownerToken, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("cookie session after password change status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", pat.Token); rec.Code != http.StatusOK {
		t.Fatalf("PAT after password change status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestLegacyPATPreOwnerCreatedAtRejected(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return clock }))
	ctx := context.Background()

	legacy, legacyPlain, err := env.store.CreateOwnerAPIToken(ctx, "legacy")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken(legacy) error = %v", err)
	}
	clock = clock.Add(time.Minute)
	ownerToken := env.initializeOwner(t)
	// Created at the exact same timestamp as the owner account: allowed.
	if _, boundaryPlain, err := env.store.CreateOwnerAPIToken(ctx, "boundary"); err != nil {
		t.Fatalf("CreateOwnerAPIToken(boundary) error = %v", err)
	} else if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", boundaryPlain); rec.Code != http.StatusOK {
		t.Fatalf("boundary PAT status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	clock = clock.Add(time.Minute)
	_, afterPlain, err := env.store.CreateOwnerAPIToken(ctx, "after")
	if err != nil {
		t.Fatalf("CreateOwnerAPIToken(after) error = %v", err)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", afterPlain); rec.Code != http.StatusOK {
		t.Fatalf("post-owner PAT status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// Legacy token minted before owner creation is rejected and lazily revoked.
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", legacyPlain); rec.Code != http.StatusUnauthorized {
		t.Fatalf("legacy PAT status = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	revoked, err := env.store.GetOwnerAPIToken(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("GetOwnerAPIToken(legacy) error = %v", err)
	}
	if revoked.RevokedAt == nil {
		t.Fatal("legacy PAT was not lazily marked revoked")
	}
	// Cookie session still works normally.
	if rec := env.requestWithCookie(http.MethodGet, "/api/v1/state", ownerToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("cookie session status = %d, want 200", rec.Code)
	}
}

func TestAuthTokenResponsesNeverIncludeSecretFields(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)
	rec := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "ci"})
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := payload["token_hash"]; ok {
		t.Fatalf("token_hash exposed: %v", payload)
	}
	if payload["token"] == "" {
		t.Fatalf("create response missing one-time plaintext token: %v", payload)
	}
	list := env.requestWithCookie(http.MethodGet, "/api/v1/auth/tokens", ownerToken, nil)
	var listed struct {
		Tokens []map[string]any `json:"tokens"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || len(listed.Tokens) != 1 {
		t.Fatalf("list decode = %+v, %v", listed, err)
	}
	if _, ok := listed.Tokens[0]["token"]; ok {
		t.Fatalf("list exposed plaintext token: %v", listed.Tokens[0])
	}
	if _, ok := listed.Tokens[0]["token_hash"]; ok {
		t.Fatalf("list exposed token_hash: %v", listed.Tokens[0])
	}
}

func TestPreInitTokenRoutesAndSetupTokenGate(t *testing.T) {
	t.Parallel()
	t.Run("token routes require owner auth before initialization", func(t *testing.T) {
		env := newTestEnv(t)
		requests := []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/v1/auth/tokens", nil},
			{http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "preinit"}},
			{http.MethodDelete, "/api/v1/auth/tokens/missing", nil},
		}
		for _, tc := range requests {
			rec := env.request(tc.method, tc.path, tc.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s status = %d, want 401: %s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
		tokens, err := env.store.ListOwnerAPITokens(context.Background())
		if err != nil || len(tokens) != 0 {
			t.Fatalf("pre-init tokens persisted: %+v, %v", tokens, err)
		}
	})

	t.Run("DREY_SETUP_TOKEN gates non-public API before setup", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) { cfg.SetupToken = "setup-gate-secret-2026" })
		for _, tc := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/v1/auth/tokens", nil},
			{http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "preinit"}},
			{http.MethodGet, "/api/v1/state", nil},
			{http.MethodPost, "/api/v1/sources", map[string]any{"name": "preinit-source", "paths": []string{"/data"}}},
		} {
			rec := env.request(tc.method, tc.path, tc.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s status = %d, want 401: %s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
		status := env.request(http.MethodGet, "/api/v1/auth/status", nil)
		if status.Code != http.StatusOK {
			t.Fatalf("public status status = %d, want 200", status.Code)
		}
		var st authStatusResponse
		decodeBody(t, status, &st)
		if !st.SetupTokenRequired || st.Initialized {
			t.Fatalf("pre-init setup token status = %+v", st)
		}
	})
}

func TestSetupIPRateLimit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.SetupToken = "setup-gate-secret-2026" })
	attempt := func(ip, token string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup",
			strings.NewReader(`{"username":"owner","password":"owner-password-123","setup_token":"`+token+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":4321"
		rec := httptest.NewRecorder()
		env.server.Router().ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 1; i <= loginRateLimit; i++ {
		if code := attempt("203.0.113.20", "wrong"); code != http.StatusForbidden {
			t.Fatalf("failed setup attempt %d status = %d, want 403", i, code)
		}
	}
	if code := attempt("203.0.113.20", "setup-gate-secret-2026"); code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited setup status = %d, want 429", code)
	}
	if code := attempt("203.0.113.21", "setup-gate-secret-2026"); code != http.StatusOK {
		t.Fatalf("other IP setup status = %d, want 200", code)
	}
}

func TestCrossOriginProtectionCoversSetupAndLogin(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	crossSetup := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}, map[string]string{
		"Sec-Fetch-Site": "cross-site",
		"Origin":         "https://evil.example",
	})
	if crossSetup.Code != http.StatusForbidden {
		t.Fatalf("cross-origin setup status = %d, want 403: %s", crossSetup.Code, crossSetup.Body.String())
	}
	env.initializeOwner(t)
	crossLogin := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}, map[string]string{
		"Sec-Fetch-Site": "cross-site",
		"Origin":         "https://evil.example",
	})
	if crossLogin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login status = %d, want 403: %s", crossLogin.Code, crossLogin.Body.String())
	}
	sameLogin := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}, map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Origin":         "http://example.com",
	})
	if sameLogin.Code != http.StatusOK {
		t.Fatalf("same-origin login status = %d, want 200: %s", sameLogin.Code, sameLogin.Body.String())
	}
}

func TestPasswordChangeRaceNoOldSessionSurvives(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)

	const parallelLogins = 12
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make([]int, parallelLogins)
	tokens := make([]string, parallelLogins)
	for i := 0; i < parallelLogins; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "198.51.100.7:4321"
			rec := httptest.NewRecorder()
			env.server.Router().ServeHTTP(rec, req)
			codes[idx] = rec.Code
			if rec.Code == http.StatusOK {
				for _, cookie := range rec.Result().Cookies() {
					if cookie.Name == SessionCookieName {
						tokens[idx] = cookie.Value
					}
				}
			}
		}(i)
	}

	var changeRec *httptest.ResponseRecorder
	changeDone := make(chan struct{})
	go func() {
		defer close(changeDone)
		<-start
		changeRec = env.requestWithCookie(http.MethodPost, "/api/v1/auth/password", ownerToken, map[string]any{
			"current_password": "owner-password-123",
			"new_password":     "new-owner-password-456",
		})
	}()
	close(start)
	wg.Wait()
	<-changeDone
	if changeRec.Code != http.StatusOK {
		t.Fatalf("password change status = %d: %s", changeRec.Code, changeRec.Body.String())
	}

	// No session created by an old-password login may survive the change.
	sessions, err := env.store.ListOwnerSessions(context.Background())
	if err != nil || len(sessions) != 0 {
		t.Fatalf("sessions survived password change: %+v, %v", sessions, err)
	}
	for i, token := range tokens {
		if token == "" {
			continue
		}
		if rec := env.requestWithCookie(http.MethodGet, "/api/v1/state", token, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("old-password session %d survived (status %d)", i, rec.Code)
		}
	}
	if rec := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "owner-password-123",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password login after change status = %d, want 401", rec.Code)
	}
	if rec := env.request(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "owner", "password": "new-owner-password-456",
	}); rec.Code != http.StatusOK {
		t.Fatalf("new password login status = %d: %s", rec.Code, rec.Body.String())
	}
	_ = codes
}

func hashString(value string) string {
	return hashOwnerSessionToken(value)
}
