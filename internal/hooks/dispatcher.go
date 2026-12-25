package hooks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// Delivery defaults.
const (
	// DefaultTimeout is the per-call budget for a single hook delivery.
	DefaultTimeout = 10 * time.Second
	// DefaultMaxConcurrent bounds how many hook requests are in flight at once.
	DefaultMaxConcurrent = 8
	// maxResponseDrain bounds how much of a hook response body is read and
	// discarded (4096 bytes plus one byte to detect truncation); response
	// bodies are never logged or returned.
	maxResponseDrain = 4 << 10
)

// Store is the narrow persistence surface the dispatcher needs. *store.Store
// satisfies it.
type Store interface {
	// GetHook loads a hook by id (the read model never carries the secret).
	GetHook(ctx context.Context, id string) (*store.Hook, error)
	// DecryptHookSecret opens the sealed secret of a hook. Callers must only
	// invoke it at request-build time.
	DecryptHookSecret(ctx context.Context, id string) ([]byte, error)
}

// Result describes one completed hook request.
type Result struct {
	// StatusCode is the HTTP status returned by the hook endpoint (0 when the
	// request never produced a response).
	StatusCode int
	// Duration is how long the request took.
	Duration time.Duration
}

// Event is one audit record for a hook delivery. Err is always a sanitised
// sentinel-wrapped error: it never contains the decrypted secret, request
// headers, the request body or the full URL.
type Event struct {
	Time       time.Time
	HookID     string
	HookName   string
	Trigger    Trigger
	RunID      string
	Status     string
	StatusCode int
	Duration   time.Duration
	TimedOut   bool
	Err        error
}

// Failed reports whether the delivery did not succeed.
func (e Event) Failed() bool { return e.Err != nil }

// Option customises a Dispatcher.
type Option func(*Dispatcher)

// WithHTTPClient injects the HTTP client used for deliveries. CheckRedirect is
// always replaced with a redirect-refusing policy, and custom non-
// *http.Transport RoundTrippers fail closed rather than bypassing the
// Dialer.Control egress checks.
func WithHTTPClient(client *http.Client) Option {
	return func(d *Dispatcher) { d.client = client }
}

// WithTimeout overrides the per-call delivery budget (default 10s).
func WithTimeout(timeout time.Duration) Option {
	return func(d *Dispatcher) { d.timeout = timeout }
}

// WithLogger sets the slog logger used for audit logging.
func WithLogger(logger *slog.Logger) Option {
	return func(d *Dispatcher) { d.logger = logger }
}

// WithAuditSink registers an audit callback that receives every delivery
// outcome. The callback may run on any delivery goroutine and must be safe for
// concurrent use and non-blocking. It runs in addition to slog logging.
func WithAuditSink(sink func(Event)) Option {
	return func(d *Dispatcher) { d.sink = sink }
}

// WithMaxConcurrent bounds concurrent outbound hook requests (default 8).
func WithMaxConcurrent(limit int) Option {
	return func(d *Dispatcher) { d.maxConcurrent = limit }
}

// WithAllowedHosts overrides the hook egress policy (default external).
func WithAllowedHosts(mode AllowedHosts) Option {
	return func(d *Dispatcher) {
		d.allowedHosts = normalizeAllowedHosts(mode)
		d.hostsExplicit = true
	}
}

// Dispatcher delivers lifecycle hooks asynchronously.
//
// Dispatch never blocks on the network and never returns delivery errors:
// failures are logged and forwarded to the audit sink only. Close cancels
// in-flight deliveries; Wait drains them.
type Dispatcher struct {
	store         Store
	client        *http.Client
	timeout       time.Duration
	logger        *slog.Logger
	sink          func(Event)
	maxConcurrent int
	allowedHosts  AllowedHosts
	hostsExplicit bool
	sem           chan struct{}
	now           func() time.Time

	baseCtx context.Context
	cancel  context.CancelFunc

	mu       sync.Mutex
	closed   bool
	inflight int
	cond     *sync.Cond
}

// NewDispatcher creates a dispatcher backed by st (use nil only for config /
// rendering tests). The caller must Close it to release in-flight deliveries.
func NewDispatcher(st Store, opts ...Option) *Dispatcher {
	baseCtx, cancel := context.WithCancel(context.Background())
	d := &Dispatcher{
		store:         st,
		timeout:       DefaultTimeout,
		logger:        slog.Default(),
		maxConcurrent: DefaultMaxConcurrent,
		allowedHosts:  AllowedHostsExternal,
		now:           time.Now,
		baseCtx:       baseCtx,
		cancel:        cancel,
	}
	for _, opt := range opts {
		opt(d)
	}
	if d.timeout <= 0 {
		d.timeout = DefaultTimeout
	}
	if d.maxConcurrent <= 0 {
		d.maxConcurrent = DefaultMaxConcurrent
	}
	if d.logger == nil {
		d.logger = slog.Default()
	}
	if d.now == nil {
		d.now = time.Now
	}
	if !d.hostsExplicit {
		mode, ok := AllowedHostsFromEnv(os.Getenv)
		d.allowedHosts = mode
		if !ok {
			d.logger.Warn("unrecognized hook allowed-hosts policy; failing closed to external",
				"env", EnvAllowedHosts, "fallback", string(AllowedHostsExternal))
		}
	}
	d.sem = make(chan struct{}, d.maxConcurrent)
	d.cond = sync.NewCond(&d.mu)
	d.allowedHosts = normalizeAllowedHosts(d.allowedHosts)
	d.client = newHTTPClient(d.client, d.allowedHosts)
	return d
}

// AllowedHosts returns the effective egress policy of the dispatcher.
func (d *Dispatcher) AllowedHosts() AllowedHosts {
	if d == nil {
		return AllowedHostsExternal
	}
	return normalizeAllowedHosts(d.allowedHosts)
}

// newHTTPClient clones the supplied client (or starts from a fresh one),
// refuses redirects unconditionally so a sealed secret header is never
// forwarded to an unexpected host, and installs a hardened transport whose
// net.Dialer.Control validates every resolved IP at dial time.
func newHTTPClient(base *http.Client, mode AllowedHosts) *http.Client {
	if base == nil {
		base = &http.Client{}
	} else {
		cloned := *base
		base = &cloned
	}
	base.CheckRedirect = func(*http.Request, []*http.Request) error {
		return ErrRedirectBlocked
	}
	base.Transport = newHardenedTransport(base.Transport, normalizeAllowedHosts(mode))
	return base
}

type rejectingRoundTripper struct{}

func (rejectingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("%w: custom HTTP transport is not allowed", ErrBlockedHost)
}

// newHardenedTransport returns a transport whose Dialer validates each resolved
// IP via net.Dialer.Control. Proxies are disabled so the checked address is
// always the destination rather than an intermediary that could reach internal
// hosts on the caller's behalf. TLS dial hooks are cleared before installing the
// checked DialContext, and custom non-*http.Transport RoundTrippers fail closed
// instead of bypassing the egress policy.
func newHardenedTransport(base http.RoundTripper, mode AllowedHosts) http.RoundTripper {
	var transport *http.Transport
	switch typed := base.(type) {
	case nil:
		if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = defaultTransport.Clone()
		} else {
			transport = &http.Transport{}
		}
	case *http.Transport:
		transport = typed.Clone()
	default:
		return rejectingRoundTripper{}
	}
	transport.Proxy = nil
	transport.Dial = nil
	transport.DialTLS = nil
	transport.DialTLSContext = nil
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   dialControl(mode),
	}
	transport.DialContext = dialer.DialContext
	return transport
}

// Dispatch asynchronously delivers payload to every hook id bound to trigger.
//
// It returns immediately. Delivery failures, non-2xx responses, timeouts and
// store/decrypt errors are recorded through the audit sink and never returned,
// so a hook can never flip or block a job run. The only error returned is
// ErrInvalidTrigger for an unknown trigger or ErrClosed after Close.
//
// ctx supplies values (tracing, correlation ids) only; deliveries are not
// cancelled when it is, so a completed request cannot abort a notification.
func (d *Dispatcher) Dispatch(ctx context.Context, trigger Trigger, hookIDs []string, payload Payload) error {
	if !trigger.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidTrigger, string(trigger))
	}
	ids := make([]string, 0, len(hookIDs))
	for _, id := range hookIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrClosed
	}
	d.inflight += len(ids)
	d.mu.Unlock()

	for _, id := range ids {
		go func(id string) {
			defer d.deliveryDone()
			deliveryCtx, cancel := d.detach(ctx)
			defer cancel()
			d.deliver(deliveryCtx, id, trigger, payload)
		}(id)
	}
	return nil
}

// detach keeps ctx values but ignores its cancellation. Closing the dispatcher
// still cancels the derived context.
func (d *Dispatcher) detach(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	detached, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(d.baseCtx, cancel)
	return detached, func() {
		stop()
		cancel()
	}
}

// deliver performs one audited delivery. It never panics on a bad hook: every
// failure is turned into a sanitised audit event.
func (d *Dispatcher) deliver(ctx context.Context, hookID string, trigger Trigger, payload Payload) {
	start := d.now()
	event := Event{
		Time:     start,
		HookID:   hookID,
		Trigger:  trigger,
		RunID:    payload.RunID,
		Status:   payload.Status,
		Duration: 0,
	}
	if d.store == nil {
		event.Err = ErrHookUnavailable
		event.Duration = d.now().Sub(start)
		d.record(event)
		return
	}

	hook, err := d.store.GetHook(ctx, hookID)
	if err != nil {
		event.Err = hookLoadError(hookID, err)
		event.Duration = d.now().Sub(start)
		d.record(event)
		return
	}
	event.HookName = hook.Name
	if !hook.Enabled {
		d.logDebug(ctx, "hook delivery skipped: hook disabled", event)
		return
	}

	cfg, err := ParseConfig(hook.Config)
	if err != nil {
		event.Err = err
		event.Duration = d.now().Sub(start)
		d.record(event)
		return
	}

	secret, err := d.secretFor(ctx, hook)
	if err != nil {
		event.Err = err
		event.Duration = d.now().Sub(start)
		d.record(event)
		return
	}

	result, err := d.send(ctx, cfg, payload, secret)
	event.StatusCode = result.StatusCode
	event.Duration = result.Duration
	event.Err = err
	event.TimedOut = errors.Is(err, ErrTimeout)
	d.record(event)
}

// DispatchConfig asynchronously delivers payload to an inline hook config.
// The config is validated before any goroutine is spawned and the optional
// secret is only held transiently for request construction. Delivery failures
// are audited, never returned to the caller and never block job execution.
func (d *Dispatcher) DispatchConfig(ctx context.Context, trigger Trigger, name string, cfg Config, secret []byte, payload Payload) error {
	if !trigger.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidTrigger, string(trigger))
	}
	normalized, err := cfg.Validate()
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "inline"
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrClosed
	}
	d.inflight++
	d.mu.Unlock()
	go func() {
		defer d.deliveryDone()
		deliveryCtx, cancel := d.detach(ctx)
		defer cancel()
		d.deliverConfig(deliveryCtx, trigger, name, normalized, secret, payload)
	}()
	return nil
}

func (d *Dispatcher) deliverConfig(ctx context.Context, trigger Trigger, name string, cfg Config, secret []byte, payload Payload) {
	start := d.now()
	event := Event{
		Time:     start,
		HookID:   "inline",
		HookName: name,
		Trigger:  trigger,
		RunID:    payload.RunID,
		Status:   payload.Status,
	}
	result, err := d.send(ctx, cfg, payload, secret)
	event.StatusCode = result.StatusCode
	event.Duration = result.Duration
	event.Err = err
	event.TimedOut = errors.Is(err, ErrTimeout)
	d.record(event)
}

// SendConfig performs a synchronous inline hook delivery (used by inline http
// job steps) through the same hardened SSRF transport, timeout and concurrency
// limits as stored hook deliveries.
func (d *Dispatcher) SendConfig(ctx context.Context, cfg Config, secret []byte, payload Payload) (Result, error) {
	normalized, err := cfg.Validate()
	if err != nil {
		return Result{}, err
	}
	if ctx == nil {
		ctx = d.baseCtx
	}
	return d.send(ctx, normalized, payload, secret)
}

// TestHook performs a synchronous delivery for POST /api/v1/hooks/{id}/test. It
// returns the HTTP status code (even for non-2xx) and a bounded, sanitised
// error. The hook secret is decrypted and injected, but it is never echoed back
// in the result or the error. Disabled hooks can be tested deliberately.
func (d *Dispatcher) TestHook(ctx context.Context, hookID string) (Result, error) {
	if d.store == nil {
		return Result{}, ErrHookUnavailable
	}
	hook, err := d.store.GetHook(ctx, strings.TrimSpace(hookID))
	if err != nil {
		return Result{}, hookLoadError(hookID, err)
	}
	cfg, err := ParseConfig(hook.Config)
	if err != nil {
		return Result{}, err
	}
	secret, err := d.secretFor(ctx, hook)
	if err != nil {
		return Result{}, err
	}
	return d.send(ctx, cfg, Payload{Status: "test"}, secret)
}

// TestConfig validates and executes a single transient hook request without
// persisting anything. It is used by POST /api/v1/hooks/test for unsaved hook
// forms. The provided secret is only used for this one request and is never
// included in the result or any returned error.
func (d *Dispatcher) TestConfig(ctx context.Context, cfg Config, secret []byte) (Result, error) {
	normalized, err := cfg.Validate()
	if err != nil {
		return Result{}, err
	}
	return d.send(ctx, normalized, Payload{Status: "test"}, secret)
}

// secretFor fetches a hook's plaintext secret at request-build time. Hooks
// without a stored secret return nil.
func (d *Dispatcher) secretFor(ctx context.Context, hook *store.Hook) ([]byte, error) {
	if hook == nil || !hook.HasSecret {
		return nil, nil
	}
	secret, err := d.store.DecryptHookSecret(ctx, hook.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrSecretUnavailable, hook.ID)
	}
	return secret, nil
}

// send builds and executes one HTTP request under the per-call timeout.
func (d *Dispatcher) send(ctx context.Context, cfg Config, payload Payload, secret []byte) (Result, error) {
	if ctx == nil {
		ctx = d.baseCtx
	}
	start := d.now()
	timeoutCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	select {
	case d.sem <- struct{}{}:
		defer func() { <-d.sem }()
	case <-timeoutCtx.Done():
		return Result{Duration: d.now().Sub(start)}, classifyError(timeoutCtx.Err(), cfg)
	}

	req, err := newRequest(timeoutCtx, cfg, payload, secret)
	if err != nil {
		return Result{Duration: d.now().Sub(start)}, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return Result{Duration: d.now().Sub(start)}, classifyError(err, cfg)
	}
	defer func() { _ = resp.Body.Close() }()
	// Read at most maxResponseDrain bytes plus one byte to detect truncation,
	// then throw the body away: it is never logged or returned.
	_ = drainResponseBody(resp.Body)

	result := Result{StatusCode: resp.StatusCode, Duration: d.now().Sub(start)}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("%w: HTTP %d", ErrUnexpectedStatus, resp.StatusCode)
	}
	return result, nil
}

// drainResponseBody reads at most maxResponseDrain bytes plus one byte to
// detect truncation. The body is discarded and never logged or returned.
func drainResponseBody(body io.Reader) bool {
	if body == nil {
		return false
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(body, maxResponseDrain+1))
	return n > maxResponseDrain
}

// newRequest renders the body template and injects static headers plus the
// decrypted secret header. The secret never appears in an error message.
func newRequest(ctx context.Context, cfg Config, payload Payload, secret []byte) (*http.Request, error) {
	body := RenderBody(cfg.BodyTemplate, payload, cfg.JSONBody())
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, cfg.Method, cfg.URL, reader)
	if err != nil {
		return nil, fmt.Errorf("%w: request could not be built", ErrInvalidConfig)
	}
	for name, value := range cfg.Headers {
		req.Header.Set(name, value)
	}
	if len(secret) > 0 {
		req.Header.Set(cfg.SecretHeader, cfg.SecretPrefix+string(secret))
	}
	return req, nil
}

// classifyError maps transport and context failures onto the package sentinels
// without copying the underlying error text (which can contain the full URL).
func classifyError(err error, cfg Config) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout
	case errors.Is(err, context.Canceled):
		return ErrCanceled
	case errors.Is(err, ErrBlockedHost):
		return fmt.Errorf("%w: %w", ErrTransport, ErrBlockedHost)
	case errors.Is(err, ErrRedirectBlocked):
		return fmt.Errorf("%w: %w", ErrTransport, ErrRedirectBlocked)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimeout
	}
	if host := cfg.Host(); host != "" {
		return fmt.Errorf("%w: %s", ErrTransport, host)
	}
	return ErrTransport
}

// hookLoadError keeps store/Not-found distinctions while making sure the
// returned text stays bounded.
func hookLoadError(hookID string, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %q", ErrHookNotFound, hookID)
	}
	return fmt.Errorf("%w: %q", ErrHookUnavailable, hookID)
}

// record writes the audit log line and forwards the event to the sink.
func (d *Dispatcher) record(event Event) {
	if event.Time.IsZero() {
		event.Time = d.now()
	}
	if event.Err != nil {
		d.logger.LogAttrs(context.Background(), slog.LevelError, "hook delivery failed", event.attrs()...)
	} else {
		d.logger.LogAttrs(context.Background(), slog.LevelDebug, "hook delivered", event.attrs()...)
	}
	if d.sink != nil {
		d.sink(event)
	}
}

func (d *Dispatcher) logDebug(ctx context.Context, msg string, event Event) {
	d.logger.LogAttrs(ctx, slog.LevelDebug, msg, event.attrs()...)
}

// attrs exposes only non-sensitive delivery metadata. It deliberately omits the
// URL, headers, body and secret.
func (e Event) attrs() []slog.Attr {
	attrs := []slog.Attr{
		slog.String("hook_id", e.HookID),
		slog.String("hook_name", e.HookName),
		slog.String("trigger", string(e.Trigger)),
		slog.String("run_id", e.RunID),
		slog.String("status", e.Status),
	}
	if e.StatusCode != 0 {
		attrs = append(attrs, slog.Int("status_code", e.StatusCode))
	}
	if e.TimedOut {
		attrs = append(attrs, slog.Bool("timed_out", true))
	}
	attrs = append(attrs, slog.Int64("duration_ms", e.Duration.Milliseconds()))
	if e.Err != nil {
		attrs = append(attrs, slog.String("error", e.Err.Error()))
	}
	return attrs
}

// deliveryDone marks one delivery goroutine as finished and wakes every waiter
// when the last in-flight delivery completes. It runs under d.mu, the same lock
// that guards inflight in Dispatch/Wait/Close, so no WaitGroup misuse is
// possible.
func (d *Dispatcher) deliveryDone() {
	d.mu.Lock()
	d.inflight--
	if d.inflight == 0 {
		d.cond.Broadcast()
	}
	d.mu.Unlock()
}

// Wait blocks until every delivery dispatched so far has finished. It does not
// stop new dispatches: a delivery dispatched concurrently with Wait may outlive
// the call, but Wait/Wait and Dispatch/Wait never race and never panic.
func (d *Dispatcher) Wait() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.inflight > 0 {
		d.cond.Wait()
	}
}

// Close stops accepting deliveries, cancels every in-flight request and waits
// for the delivery goroutines to exit. It is safe to call more than once and
// concurrently with Wait.
func (d *Dispatcher) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.closed = true
		d.cancel()
	}
	for d.inflight > 0 {
		d.cond.Wait()
	}
	return nil
}
