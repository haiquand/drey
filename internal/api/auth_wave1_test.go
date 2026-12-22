package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSessionCookieFlagsAndSecureTransport(t *testing.T) {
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

	// X-Forwarded-Proto: https marks the cookie Secure.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("https proxied login status = %d: %s", rec.Code, rec.Body.String())
	}
	secureCookie := rec.Result().Cookies()[0]
	if !secureCookie.Secure {
		t.Fatalf("X-Forwarded-Proto https cookie not Secure: %+v", secureCookie)
	}

	// Direct TLS also marks the cookie Secure.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"owner","password":"owner-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.TLS = &tls.ConnectionState{}
	rec = httptest.NewRecorder()
	env.server.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("TLS login status = %d: %s", rec.Code, rec.Body.String())
	}
	if !rec.Result().Cookies()[0].Secure {
		t.Fatalf("TLS login cookie not Secure: %+v", rec.Result().Cookies()[0])
	}
}

func TestSetupTokenGate(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config) { cfg.SetupToken = "setup-gate-secret" })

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
		"username": "owner", "password": "owner-password-123", "setup_token": "wrong",
	})
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("setup with wrong setup_token status = %d, want 403", wrong.Code)
	}
	ok := env.request(http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": "owner-password-123", "setup_token": "setup-gate-secret",
	})
	if ok.Code != http.StatusOK {
		t.Fatalf("setup with setup_token status = %d: %s", ok.Code, ok.Body.String())
	}
}

func TestLoginIPRateLimit(t *testing.T) {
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
	// A PAT can also manage tokens itself.
	second := env.requestWithCookie(http.MethodPost, "/api/v1/auth/tokens", ownerToken, map[string]any{"name": "automation"})
	if second.Code != http.StatusCreated {
		t.Fatalf("create second token status = %d: %s", second.Code, second.Body.String())
	}
	var secondToken ownerAPITokenResponse
	decodeBody(t, second, &secondToken)
	patCreate := env.requestWithHeaders(http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "via-pat"}, map[string]string{
		"Authorization": "Bearer " + secondToken.Token,
	})
	if patCreate.Code != http.StatusCreated {
		t.Fatalf("PAT create token status = %d: %s", patCreate.Code, patCreate.Body.String())
	}
	patList := env.requestWithToken(http.MethodGet, "/api/v1/auth/tokens", secondToken.Token)
	if patList.Code != http.StatusOK {
		t.Fatalf("PAT token list status = %d: %s", patList.Code, patList.Body.String())
	}
}

func TestAuthTokenResponsesNeverIncludeSecretFields(t *testing.T) {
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

func hashString(value string) string {
	return hashOwnerSessionToken(value)
}
