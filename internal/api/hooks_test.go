package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

func TestStatelessHookTestEndpointDispatchesAndPersistsNothing(t *testing.T) {
	t.Parallel()
	const (
		secret    = "transient-hook-secret-0123456789"
		customVal = "custom-header-value-0123456789"
	)
	type capture struct {
		method      string
		path        string
		custom      string
		secret      string
		contentType string
		body        string
	}
	var (
		mu       sync.Mutex
		captured []capture
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		captured = append(captured, capture{
			method:      r.Method,
			path:        r.URL.Path,
			custom:      r.Header.Get("X-Custom"),
			secret:      r.Header.Get("X-Api-Key"),
			contentType: r.Header.Get("Content-Type"),
			body:        string(body),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dispatcher := hooks.NewDispatcher(nil,
		hooks.WithHTTPClient(server.Client()),
		hooks.WithAllowedHosts(hooks.AllowedHostsLoopback),
		hooks.WithTimeout(2*time.Second),
		hooks.WithLogger(logger),
	)
	defer func() { _ = dispatcher.Close() }()
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Hooks = dispatcher
		cfg.Logger = logger
	})

	rec := env.request(http.MethodPost, "/api/v1/hooks/test", map[string]any{
		"url":           server.URL + "/hook",
		"method":        "POST",
		"headers":       map[string]string{"X-Custom": customVal, "Content-Type": "text/plain"},
		"body_template": "status={{status}}",
		"secret":        secret,
		"secret_header": "X-Api-Key",
		"secret_prefix": "Token ",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), customVal) {
		t.Fatalf("response leaked secret/header value: %s", rec.Body.String())
	}
	var body hookTestResponse
	decodeBody(t, rec, &body)
	if body.StatusCode != http.StatusNoContent {
		t.Fatalf("status_code = %d, want 204", body.StatusCode)
	}

	mu.Lock()
	if len(captured) != 1 {
		mu.Unlock()
		t.Fatalf("dispatched requests = %d, want 1", len(captured))
	}
	got := captured[0]
	mu.Unlock()
	if got.method != http.MethodPost || got.path != "/hook" ||
		got.custom != customVal || got.secret != "Token "+secret ||
		got.contentType != "text/plain" || got.body != "status=test" {
		t.Fatalf("dispatch capture = %+v", got)
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), customVal) {
		t.Fatalf("logs leaked secret/header value: %s", logs.String())
	}

	hooksList, err := env.store.ListHooks(context.Background())
	if err != nil {
		t.Fatalf("ListHooks() error = %v", err)
	}
	if len(hooksList) != 0 {
		t.Fatalf("stateless hook test persisted %d hook rows", len(hooksList))
	}
}

func TestStatelessHookTestEndpointValidationAndSecretRedaction(t *testing.T) {
	t.Parallel()
	const (
		secret    = "stateless-hook-secret-9876543210"
		headerVal = "sensitive-header-value-9876543210"
	)
	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "failure echo "+r.Header.Get("Authorization"))
	}))
	defer server.Close()
	dispatcher := hooks.NewDispatcher(nil,
		hooks.WithHTTPClient(server.Client()),
		hooks.WithAllowedHosts(hooks.AllowedHostsLoopback),
		hooks.WithTimeout(2*time.Second),
		hooks.WithLogger(logger),
	)
	defer func() { _ = dispatcher.Close() }()
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Hooks = dispatcher
		cfg.Logger = logger
	})

	failed := env.request(http.MethodPost, "/api/v1/hooks/test", map[string]any{
		"url":    server.URL + "/fail",
		"secret": secret,
	})
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("failing hook status = %d, want 502: %s", failed.Code, failed.Body.String())
	}
	if strings.Contains(failed.Body.String(), secret) || strings.Contains(logs.String(), secret) {
		t.Fatalf("failing hook leaked secret: body=%s logs=%s", failed.Body.String(), logs.String())
	}

	cases := []struct {
		name       string
		payload    any
		wantStatus int
	}{
		{
			name:       "unsupported scheme",
			payload:    map[string]any{"url": "ftp://example.com/hook", "secret": secret},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unsupported method",
			payload:    map[string]any{"url": "https://example.com/hook", "method": "DELETE", "secret": secret},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "url credentials",
			payload:    map[string]any{"url": "https://user:pass@example.com/hook", "secret": secret},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "invalid header",
			payload: map[string]any{
				"url": "https://example.com/hook", "headers": map[string]string{"Bad Header": headerVal}, "secret": secret,
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing url",
			payload:    map[string]any{"secret": secret},
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:       "unknown field",
			payload:    map[string]any{"url": "https://example.com/hook", "secret": secret, "unknown_field": true},
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:       "secret wrong type",
			payload:    map[string]any{"url": "https://example.com/hook", "secret": []string{secret}},
			wantStatus: http.StatusUnprocessableEntity,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/hooks/test", tc.payload)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			response := rec.Body.String()
			if strings.Contains(response, secret) || strings.Contains(response, headerVal) {
				t.Fatalf("response leaked secret/header value: %s", response)
			}
		})
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), headerVal) {
		t.Fatalf("logs leaked secret/header value: %s", logs.String())
	}

	hooksList, err := env.store.ListHooks(context.Background())
	if err != nil {
		t.Fatalf("ListHooks() error = %v", err)
	}
	if len(hooksList) != 0 {
		t.Fatalf("validation requests persisted %d hook rows", len(hooksList))
	}
}

func TestDeleteHookPrunesGlobalNotificationTargets(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	created := func(name string) *store.Hook {
		t.Helper()
		hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
			Name: name, Type: store.HookTypeHTTP, Enabled: true,
			Config: map[string]any{"url": "https://hooks.example/" + name, "method": "POST"},
		})
		if err != nil {
			t.Fatalf("CreateHook(%q) error = %v", name, err)
		}
		return hook
	}
	deleted := created("delete-me")
	kept := created("keep-me")

	if _, err := env.store.SetGlobalNotificationHooks(ctx, store.GlobalNotificationHooks{
		OnWarning: []string{deleted.ID, kept.ID},
		OnError:   []string{kept.ID, deleted.ID},
	}); err != nil {
		t.Fatalf("SetGlobalNotificationHooks() error = %v", err)
	}

	rec := env.request(http.MethodDelete, "/api/v1/hooks/"+deleted.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete hook status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := env.request(http.MethodGet, "/api/v1/hooks/"+deleted.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted hook status = %d, want 404", rec.Code)
	}
	cfg, err := env.store.GetGlobalNotificationHooks(ctx)
	if err != nil {
		t.Fatalf("GetGlobalNotificationHooks() error = %v", err)
	}
	if len(cfg.OnWarning) != 1 || cfg.OnWarning[0] != kept.ID ||
		len(cfg.OnError) != 1 || cfg.OnError[0] != kept.ID {
		t.Fatalf("notification settings after delete = %+v, want only %s", cfg, kept.ID)
	}

	// Missing hooks keep the 404 behavior and do not mutate settings.
	rec = env.request(http.MethodDelete, "/api/v1/hooks/"+deleted.ID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing hook status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	after, err := env.store.GetGlobalNotificationHooks(ctx)
	if err != nil {
		t.Fatalf("GetGlobalNotificationHooks() after missing delete error = %v", err)
	}
	if len(after.OnWarning) != 1 || after.OnWarning[0] != kept.ID ||
		len(after.OnError) != 1 || after.OnError[0] != kept.ID {
		t.Fatalf("missing delete mutated notification settings: %+v", after)
	}
}

func TestDeleteHookFailsClosedOnCorruptNotificationSettings(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	hook, err := env.store.CreateHook(ctx, store.CreateHookParams{
		Name: "corrupt-settings-hook", Type: store.HookTypeHTTP, Enabled: true,
		Config: map[string]any{"url": "https://hooks.example/corrupt", "method": "POST"},
	})
	if err != nil {
		t.Fatalf("CreateHook() error = %v", err)
	}
	if _, err := env.store.SetAppSetting(ctx, store.SettingGlobalNotificationHooks, "{corrupt"); err != nil {
		t.Fatalf("SetAppSetting() error = %v", err)
	}

	rec := env.request(http.MethodDelete, "/api/v1/hooks/"+hook.ID, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("delete hook with corrupt settings status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if _, err := env.store.GetHook(ctx, hook.ID); err != nil {
		t.Fatalf("hook deleted despite corrupt settings: %v", err)
	}
}
