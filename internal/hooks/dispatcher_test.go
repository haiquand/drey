package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// fakeStore implements the narrow Store interface without touching SQLite.
type fakeStore struct {
	mu           sync.Mutex
	hooks        map[string]*store.Hook
	secrets      map[string][]byte
	decryptErr   error
	decryptCalls int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		hooks:   make(map[string]*store.Hook),
		secrets: make(map[string][]byte),
	}
}

func (f *fakeStore) add(hook *store.Hook, secret []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks[hook.ID] = hook
	if secret != nil {
		f.secrets[hook.ID] = secret
	}
}

func (f *fakeStore) GetHook(_ context.Context, id string) (*store.Hook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hook, ok := f.hooks[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return hook, nil
}

func (f *fakeStore) DecryptHookSecret(_ context.Context, id string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decryptCalls++
	if f.decryptErr != nil {
		return nil, f.decryptErr
	}
	secret, ok := f.secrets[id]
	if !ok {
		return nil, store.ErrInvalid
	}
	return append([]byte(nil), secret...), nil
}

func (f *fakeStore) decryptCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.decryptCalls
}

func (f *fakeStore) setDecryptError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decryptErr = err
}

// auditRecorder collects audit events in a goroutine-safe way.
type auditRecorder struct {
	mu     sync.Mutex
	events []Event
}

func (r *auditRecorder) sink(event Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *auditRecorder) all() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Event, len(r.events))
	copy(out, r.events)
	return out
}

func (r *auditRecorder) forHook(id string) []Event {
	var out []Event
	for _, event := range r.all() {
		if event.HookID == id {
			out = append(out, event)
		}
	}
	return out
}

// newLoopbackDispatcher opts tests that target httptest loopback servers into
// the loopback egress policy while keeping production defaults external.
func newLoopbackDispatcher(st Store, opts ...Option) *Dispatcher {
	all := make([]Option, 0, len(opts)+1)
	all = append(all, WithAllowedHosts(AllowedHostsLoopback))
	all = append(all, opts...)
	return NewDispatcher(st, all...)
}

func testHook(id, name, url string, mutate ...func(map[string]any)) *store.Hook {
	config := map[string]any{"method": MethodPost, "url": url}
	for _, fn := range mutate {
		fn(config)
	}
	return &store.Hook{
		ID:      id,
		Name:    name,
		Type:    store.HookTypeHTTP,
		Config:  config,
		Enabled: true,
	}
}

func TestDispatchSupportsMethodsAndRendersBodies(t *testing.T) {
	type captured struct {
		method      string
		custom      string
		contentType string
		body        string
	}
	var (
		mu       sync.Mutex
		captures = make(map[string]captured)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		captures[r.URL.Path] = captured{
			method:      r.Method,
			custom:      r.Header.Get("X-Custom"),
			contentType: r.Header.Get("Content-Type"),
			body:        string(body),
		}
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	fake.add(testHook("get", "get-hook", server.URL+"/get", func(config map[string]any) {
		config["method"] = MethodGet
		config["headers"] = map[string]any{"X-Custom": "custom-value"}
	}), nil)
	fake.add(testHook("post", "post-hook", server.URL+"/post", func(config map[string]any) {
		config["headers"] = map[string]any{"Content-Type": "text/plain"}
		config["body_template"] = "job={{job_name}} run={{run_id}} status={{status}} error={{error_msg}}"
	}), nil)
	fake.add(testHook("put", "put-hook", server.URL+"/put", func(config map[string]any) {
		config["method"] = MethodPut
		config["headers"] = map[string]any{"Content-Type": "application/json"}
		config["body_template"] = `{"job":"{{job_name}}","run_id":"{{run_id}}","status":"{{status}}","error":"{{error_msg}}"}`
	}), nil)

	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	payload := Payload{
		JobName:  "nightly backup",
		RunID:    "run-123",
		Status:   "completed_with_warnings",
		ErrorMsg: "line one\nline \"two\"",
	}
	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"get", "post", "put"}, payload); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()

	for _, event := range recorder.all() {
		if event.Err != nil {
			t.Fatalf("unexpected delivery error for %q: %v", event.HookID, event.Err)
		}
		if event.StatusCode != http.StatusNoContent {
			t.Fatalf("event %q status = %d, want 204", event.HookID, event.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if got := captures["/get"]; got.method != http.MethodGet || got.body != "" || got.custom != "custom-value" {
		t.Fatalf("GET capture = %+v", got)
	}
	wantPostBody := "job=nightly backup run=run-123 status=completed_with_warnings error=line one\nline \"two\""
	if got := captures["/post"]; got.method != http.MethodPost || got.body != wantPostBody {
		t.Fatalf("POST capture = %+v, want body %q", got, wantPostBody)
	}
	put := captures["/put"]
	if put.method != http.MethodPut || put.contentType != "application/json" {
		t.Fatalf("PUT capture = %+v", put)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(put.body), &decoded); err != nil {
		t.Fatalf("PUT body is not valid JSON: %v (%q)", err, put.body)
	}
	if decoded["job"] != payload.JobName || decoded["error"] != payload.ErrorMsg ||
		decoded["run_id"] != payload.RunID || decoded["status"] != payload.Status {
		t.Fatalf("PUT decoded body = %+v", decoded)
	}
}

func TestSecretHeaderInjectionAndNonLeakage(t *testing.T) {
	const secret = "super-secret-hook-token"

	var (
		mu     sync.Mutex
		seen   = make(map[string]http.Header)
		status = map[string]int{
			"/ok":       http.StatusNoContent,
			"/fail":     http.StatusInternalServerError,
			"/custom":   http.StatusNoContent,
			"/redirect": http.StatusTemporaryRedirect,
		}
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Clone()
		mu.Unlock()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(status[r.URL.Path])
	}))
	defer server.Close()

	fake := newFakeStore()
	for _, id := range []string{"ok", "fail", "redirect"} {
		hook := testHook(id, id+"-hook", server.URL+"/"+id)
		hook.HasSecret = true
		fake.add(hook, []byte(secret))
	}
	custom := testHook("custom", "custom-hook", server.URL+"/custom", func(config map[string]any) {
		config["secret_header"] = "X-Api-Key"
	})
	custom.HasSecret = true
	fake.add(custom, []byte(secret))

	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithLogger(logger), WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"ok", "fail", "custom", "redirect"}, Payload{RunID: "run-1"}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()

	mu.Lock()
	if got := seen["/ok"].Get("Authorization"); got != "Bearer "+secret {
		t.Fatalf("Authorization header = %q, want bearer secret", got)
	}
	if got := seen["/custom"].Get("X-Api-Key"); got != secret {
		t.Fatalf("X-Api-Key header = %q, want raw secret", got)
	}
	mu.Unlock()

	okEvents := recorder.forHook("ok")
	if len(okEvents) != 1 || okEvents[0].Err != nil {
		t.Fatalf("ok events = %+v, want one success", okEvents)
	}
	failEvents := recorder.forHook("fail")
	if len(failEvents) != 1 || !errors.Is(failEvents[0].Err, ErrUnexpectedStatus) {
		t.Fatalf("fail events = %+v, want ErrUnexpectedStatus", failEvents)
	}
	if failEvents[0].StatusCode != http.StatusInternalServerError {
		t.Fatalf("fail status = %d, want 500", failEvents[0].StatusCode)
	}
	// Redirects must not be followed: a sealed secret header must never be
	// forwarded to another hop.
	redirectEvents := recorder.forHook("redirect")
	if len(redirectEvents) != 1 || !errors.Is(redirectEvents[0].Err, ErrRedirectBlocked) {
		t.Fatalf("redirect events = %+v, want ErrRedirectBlocked instead of a followed redirect", redirectEvents)
	}

	// Neither the debug/success log lines nor the audit errors may carry the
	// secret or the rendered secret header.
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("logs leak the hook secret: %s", logs.String())
	}
	for _, event := range recorder.all() {
		if event.Err == nil {
			continue
		}
		if strings.Contains(event.Err.Error(), secret) || strings.Contains(fmt.Sprintf("%+v", event), secret) {
			t.Fatalf("audit event leaks the hook secret: %+v", event)
		}
	}
}

func TestSecretIsDecryptedOnlyForActualDeliveries(t *testing.T) {
	const secret = "sealed-only-secret"
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	hook := testHook("disabled", "disabled-hook", server.URL)
	hook.Enabled = false
	hook.HasSecret = true
	fake.add(hook, []byte(secret))

	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerStart, []string{"disabled"}, Payload{}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()
	if got := fake.decryptCount(); got != 0 {
		t.Fatalf("DecryptHookSecret calls for a disabled hook = %d, want 0", got)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("requests for a disabled hook = %d, want 0", got)
	}
	if events := recorder.all(); len(events) != 0 {
		t.Fatalf("audit events for a disabled hook = %+v, want none", events)
	}

	// A deliberate test hits the endpoint and decrypts exactly once.
	result, err := d.TestHook(context.Background(), "disabled")
	if err != nil {
		t.Fatalf("TestHook() error = %v", err)
	}
	if result.StatusCode != http.StatusNoContent {
		t.Fatalf("TestHook() status = %d, want 204", result.StatusCode)
	}
	if got := fake.decryptCount(); got != 1 {
		t.Fatalf("DecryptHookSecret calls after TestHook = %d, want 1", got)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests after TestHook = %d, want 1", got)
	}
}

func TestSecretDecryptFailuresAreSanitized(t *testing.T) {
	const secret = "leak-me-if-you-can"
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	hook := testHook("broken", "broken-hook", server.URL)
	hook.HasSecret = true
	fake.add(hook, []byte(secret))
	fake.setDecryptError(fmt.Errorf("vault exploded while opening %q", secret))

	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithLogger(logger), WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerFailure, []string{"broken"}, Payload{}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()

	events := recorder.forHook("broken")
	if len(events) != 1 || !errors.Is(events[0].Err, ErrSecretUnavailable) {
		t.Fatalf("events = %+v, want ErrSecretUnavailable", events)
	}
	if strings.Contains(events[0].Err.Error(), secret) || strings.Contains(logs.String(), secret) {
		t.Fatalf("decrypt failure leaked the secret: event=%v logs=%s", events[0].Err, logs.String())
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("requests = %d, want 0 after a decrypt failure", got)
	}

	if _, err := d.TestHook(context.Background(), "broken"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("TestHook() error = %v, want ErrSecretUnavailable", err)
	} else if strings.Contains(err.Error(), secret) {
		t.Fatal("TestHook leaked the secret")
	}
}

func TestDispatchTimesOutAfterConfiguredBudget(t *testing.T) {
	if DefaultTimeout != 10*time.Second {
		t.Fatalf("DefaultTimeout = %v, want 10s", DefaultTimeout)
	}

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	fake := newFakeStore()
	fake.add(testHook("slow", "slow-hook", server.URL), nil)
	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithTimeout(50*time.Millisecond), WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	started := time.Now()
	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"slow"}, Payload{RunID: "run-slow"}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()
	elapsed := time.Since(started)

	events := recorder.forHook("slow")
	if len(events) != 1 {
		t.Fatalf("events = %+v, want exactly one timeout event", events)
	}
	event := events[0]
	if !errors.Is(event.Err, ErrTimeout) || !event.TimedOut {
		t.Fatalf("event = %+v, want ErrTimeout with TimedOut=true", event)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Dispatch+Wait took %v, timeout budget was not honoured", elapsed)
	}
	// The job-facing call returned immediately and never returned the
	// timeout as an error.
	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"slow"}, Payload{}); err != nil {
		t.Fatalf("second Dispatch() error = %v", err)
	}
	d.Wait()
}

func TestDispatchFailureIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	closedServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedServer.URL
	closedServer.Close()

	fake := newFakeStore()
	fake.add(testHook("http-error", "http-error", server.URL), nil)
	fake.add(testHook("transport", "transport", closedURL+"?token=transport-url-secret"), nil)
	fake.add(testHook("invalid-config", "invalid-config", server.URL, func(config map[string]any) {
		config["url"] = "ftp://example.com/hook"
	}), nil)

	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithTimeout(2*time.Second), WithAuditSink(recorder.sink))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerFailure, []string{"http-error", "transport", "invalid-config", "missing"}, Payload{}); err != nil {
		t.Fatalf("Dispatch() error = %v, want nil (failures must stay isolated)", err)
	}
	d.Wait()

	httpEvents := recorder.forHook("http-error")
	if len(httpEvents) != 1 || !errors.Is(httpEvents[0].Err, ErrUnexpectedStatus) || httpEvents[0].StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("http-error events = %+v", httpEvents)
	}
	transportEvents := recorder.forHook("transport")
	if len(transportEvents) != 1 || !errors.Is(transportEvents[0].Err, ErrTransport) {
		t.Fatalf("transport events = %+v", transportEvents)
	}
	if strings.Contains(transportEvents[0].Err.Error(), "transport-url-secret") {
		t.Fatalf("transport error leaked the hook URL: %v", transportEvents[0].Err)
	}
	configEvents := recorder.forHook("invalid-config")
	if len(configEvents) != 1 || !errors.Is(configEvents[0].Err, ErrUnsupportedScheme) {
		t.Fatalf("invalid-config events = %+v", configEvents)
	}
	missingEvents := recorder.forHook("missing")
	if len(missingEvents) != 1 || !errors.Is(missingEvents[0].Err, ErrHookNotFound) {
		t.Fatalf("missing events = %+v", missingEvents)
	}
}

func TestDispatchTriggerValidation(t *testing.T) {
	d := newLoopbackDispatcher(nil)
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerNone, []string{"hook"}, Payload{}); !errors.Is(err, ErrInvalidTrigger) {
		t.Fatalf("Dispatch(TriggerNone) error = %v, want ErrInvalidTrigger", err)
	}
	if err := d.Dispatch(context.Background(), TriggerStart, []string{" ", ""}, Payload{}); err != nil {
		t.Fatalf("Dispatch(empty ids) error = %v, want nil", err)
	}
	if err := d.Dispatch(context.Background(), TriggerStart, nil, Payload{}); err != nil {
		t.Fatalf("Dispatch(nil ids) error = %v, want nil", err)
	}

	recorder := &auditRecorder{}
	fake := newFakeStore()
	fake.add(testHook("start", "start-hook", "http://127.0.0.1:1"), nil)
	d2 := newLoopbackDispatcher(fake, WithAuditSink(recorder.sink), WithTimeout(100*time.Millisecond))
	defer func() { _ = d2.Close() }()
	if err := d2.Dispatch(context.Background(), TriggerStart, []string{"start"}, Payload{}); err != nil {
		t.Fatalf("Dispatch(on_start) error = %v", err)
	}
	d2.Wait()
	events := recorder.forHook("start")
	if len(events) != 1 || events[0].Trigger != TriggerStart {
		t.Fatalf("on_start events = %+v", events)
	}
}

func TestWaitDrainsWithoutClosing(t *testing.T) {
	var served atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(15 * time.Millisecond)
		served.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	fake.add(testHook("a", "a", server.URL+"/a"), nil)
	fake.add(testHook("b", "b", server.URL+"/b"), nil)
	fake.add(testHook("c", "c", server.URL+"/c"), nil)

	d := newLoopbackDispatcher(fake, WithTimeout(5*time.Second))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"a", "b", "c"}, Payload{}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()
	if got := served.Load(); got != 3 {
		t.Fatalf("served = %d, want 3 after Wait()", got)
	}

	// Wait must not close the dispatcher: a second wave still works.
	if err := d.Dispatch(context.Background(), TriggerFailure, []string{"a"}, Payload{}); err != nil {
		t.Fatalf("second Dispatch() error = %v", err)
	}
	d.Wait()
	if got := served.Load(); got != 4 {
		t.Fatalf("served = %d, want 4 after second Wait()", got)
	}
}

func TestCloseCancelsInFlightDeliveriesAndRejectsDispatch(t *testing.T) {
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()

	fake := newFakeStore()
	fake.add(testHook("in-flight", "in-flight", server.URL), nil)
	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithAuditSink(recorder.sink))

	if err := d.Dispatch(context.Background(), TriggerStart, []string{"in-flight"}, Payload{RunID: "run-1"}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("hook request never reached the server")
	}

	done := make(chan error, 1)
	go func() { done <- d.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close() did not cancel and drain in-flight deliveries")
	}

	events := recorder.forHook("in-flight")
	if len(events) != 1 || !errors.Is(events[0].Err, ErrCanceled) {
		t.Fatalf("in-flight events = %+v, want ErrCanceled", events)
	}
	if err := d.Dispatch(context.Background(), TriggerStart, []string{"in-flight"}, Payload{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Dispatch() after Close error = %v, want ErrClosed", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

func TestMaxConcurrentBoundsInFlightRequests(t *testing.T) {
	var (
		current atomic.Int64
		maxSeen atomic.Int64
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		running := current.Add(1)
		for {
			seen := maxSeen.Load()
			if running <= seen || maxSeen.CompareAndSwap(seen, running) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		current.Add(-1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	fake.add(testHook("a", "a", server.URL), nil)
	fake.add(testHook("b", "b", server.URL), nil)
	fake.add(testHook("c", "c", server.URL), nil)

	d := newLoopbackDispatcher(fake, WithMaxConcurrent(1), WithTimeout(5*time.Second))
	defer func() { _ = d.Close() }()

	if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"a", "b", "c"}, Payload{}); err != nil {
		t.Fatalf("Dispatch() error = %v", err)
	}
	d.Wait()
	if got := maxSeen.Load(); got > 1 {
		t.Fatalf("max concurrent requests = %d, want at most 1", got)
	}
}

func TestTestHookReturnsStatusWithoutEchoingSecrets(t *testing.T) {
	const secret = "test-hook-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/fail":
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte("echo: " + r.Header.Get("Authorization") + " " + secret))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	fake := newFakeStore()
	okHook := testHook("ok", "ok", server.URL+"/ok")
	okHook.HasSecret = true
	fake.add(okHook, []byte(secret))
	failHook := testHook("fail", "fail", server.URL+"/fail")
	failHook.HasSecret = true
	fake.add(failHook, []byte(secret))
	broken := testHook("broken", "broken", server.URL+"/ok")
	broken.HasSecret = true
	fake.add(broken, []byte(secret))

	d := newLoopbackDispatcher(fake, WithTimeout(2*time.Second))
	defer func() { _ = d.Close() }()

	result, err := d.TestHook(context.Background(), "ok")
	if err != nil {
		t.Fatalf("TestHook(ok) error = %v", err)
	}
	if result.StatusCode != http.StatusNoContent {
		t.Fatalf("TestHook(ok) status = %d, want 204", result.StatusCode)
	}

	result, err = d.TestHook(context.Background(), "fail")
	if !errors.Is(err, ErrUnexpectedStatus) {
		t.Fatalf("TestHook(fail) error = %v, want ErrUnexpectedStatus", err)
	}
	if result.StatusCode != http.StatusTeapot {
		t.Fatalf("TestHook(fail) status = %d, want 418", result.StatusCode)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("TestHook error leaks the secret: %v", err)
	}

	if _, err := d.TestHook(context.Background(), "missing"); !errors.Is(err, ErrHookNotFound) {
		t.Fatalf("TestHook(missing) error = %v, want ErrHookNotFound", err)
	}

	fake.setDecryptError(errors.New("decrypt failed for " + secret))
	_, err = d.TestHook(context.Background(), "broken")
	if !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("TestHook(broken) error = %v, want ErrSecretUnavailable", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("TestHook decrypt error leaks the secret: %v", err)
	}
}

func TestTestConfigValidatesAndSendsTransientConfigWithoutLeakingSecret(t *testing.T) {
	const secret = "transient-hook-secret-0123456789"
	var (
		mu       sync.Mutex
		received []*http.Request
		bodies   []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, r.Clone(context.Background()))
		bodies = append(bodies, string(body))
		mu.Unlock()
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/fail":
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte("echo " + r.Header.Get("X-Api-Key")))
		}
	}))
	defer server.Close()

	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	d := newLoopbackDispatcher(nil, WithLogger(logger), WithTimeout(2*time.Second))
	defer func() { _ = d.Close() }()

	cfg := Config{
		Method:       MethodPost,
		URL:          server.URL + "/ok",
		Headers:      map[string]string{"X-Custom": "value"},
		BodyTemplate: "status={{status}}",
		SecretHeader: "X-Api-Key",
	}
	result, err := d.TestConfig(context.Background(), cfg, []byte(secret))
	if err != nil {
		t.Fatalf("TestConfig() error = %v", err)
	}
	if result.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", result.StatusCode)
	}
	mu.Lock()
	if len(received) != 1 {
		mu.Unlock()
		t.Fatalf("requests = %d, want 1", len(received))
	}
	req := received[0]
	body := bodies[0]
	mu.Unlock()
	if req.Method != http.MethodPost || req.Header.Get("X-Custom") != "value" ||
		req.Header.Get("X-Api-Key") != secret || body != "status=test" {
		t.Fatalf("request = method %s headers %v body %q", req.Method, req.Header, body)
	}

	failCfg := cfg
	failCfg.URL = server.URL + "/fail"
	if _, err := d.TestConfig(context.Background(), failCfg, []byte(secret)); !errors.Is(err, ErrUnexpectedStatus) {
		t.Fatalf("TestConfig(fail) error = %v, want ErrUnexpectedStatus", err)
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("TestConfig(fail) error leaked secret: %v", err)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("logs leaked secret: %s", logs.String())
	}

	// Validation happens before any network request.
	bad := Config{URL: "ftp://example.com/hook"}
	if _, err := d.TestConfig(context.Background(), bad, []byte(secret)); !errors.Is(err, ErrUnsupportedScheme) {
		t.Fatalf("TestConfig(bad) error = %v, want ErrUnsupportedScheme", err)
	}
}

// TestConcurrentDispatchAndWaitAreSafe is the regression test for the
// WaitGroup misuse panic: Dispatch used to call wg.Add while concurrent Wait
// calls were inside wg.Wait, which Go flags as fatal. The cond-based in-flight
// counter must tolerate overlapping Dispatch and Wait loops.
func TestConcurrentDispatchAndWaitAreSafe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	fake := newFakeStore()
	fake.add(testHook("stress", "stress-hook", server.URL), nil)
	recorder := &auditRecorder{}
	d := newLoopbackDispatcher(fake, WithAuditSink(recorder.sink), WithTimeout(5*time.Second))
	defer func() { _ = d.Close() }()

	const (
		dispatchers = 8
		iterations  = 25
		waiters     = 4
	)

	var (
		dispatchWG sync.WaitGroup
		waiterWG   sync.WaitGroup
	)
	stop := make(chan struct{})

	for i := 0; i < waiters; i++ {
		waiterWG.Add(1)
		go func() {
			defer waiterWG.Done()
			for {
				// Overlap Wait with the Dispatch loops. Before the fix this
				// aborted the process with "sync: WaitGroup misuse".
				d.Wait()
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}

	for i := 0; i < dispatchers; i++ {
		dispatchWG.Add(1)
		go func() {
			defer dispatchWG.Done()
			for j := 0; j < iterations; j++ {
				if err := d.Dispatch(context.Background(), TriggerSuccess, []string{"stress"}, Payload{RunID: "run-stress"}); err != nil {
					t.Errorf("Dispatch() error = %v", err)
					return
				}
			}
		}()
	}

	dispatchWG.Wait()
	close(stop)
	waiterWG.Wait()
	d.Wait()

	want := dispatchers * iterations
	if got := len(recorder.all()); got != want {
		t.Fatalf("audit events = %d, want %d", got, want)
	}
}
