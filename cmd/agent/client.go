package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
)

const (
	maxFrameBytes      = 16 << 20
	defaultDialTimeout = 10 * time.Second
	defaultHelloTO     = 10 * time.Second
	defaultWriteTO     = 10 * time.Second
	defaultGracefulTO  = 5 * time.Second
	defaultCloseTO     = 2 * time.Second

	defaultBackoffBase     = 1 * time.Second
	defaultBackoffCap      = 30 * time.Second
	defaultAuthBackoffBase = 30 * time.Second
	defaultAuthBackoffCap  = 5 * time.Minute
	defaultBackoffReset    = 60 * time.Second
)

// agentOptions contains tunables for the WebSocket client. Production uses
// defaultAgentOptions; tests may shorten timeouts/backoff.
type agentOptions struct {
	DialTimeout       time.Duration
	HelloTimeout      time.Duration
	WriteTimeout      time.Duration
	GracefulTimeout   time.Duration
	CloseTimeout      time.Duration
	BackoffBase       time.Duration
	BackoffCap        time.Duration
	AuthBackoffBase   time.Duration
	AuthBackoffCap    time.Duration
	BackoffResetAfter time.Duration
	RandFloat64       func() float64
}

func defaultAgentOptions() agentOptions {
	return agentOptions{
		DialTimeout:       defaultDialTimeout,
		HelloTimeout:      defaultHelloTO,
		WriteTimeout:      defaultWriteTO,
		GracefulTimeout:   defaultGracefulTO,
		CloseTimeout:      defaultCloseTO,
		BackoffBase:       defaultBackoffBase,
		BackoffCap:        defaultBackoffCap,
		AuthBackoffBase:   defaultAuthBackoffBase,
		AuthBackoffCap:    defaultAuthBackoffCap,
		BackoffResetAfter: defaultBackoffReset,
		RandFloat64:       rand.Float64,
	}
}

func normalizeAgentOptions(opts agentOptions) agentOptions {
	defaults := defaultAgentOptions()
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = defaults.DialTimeout
	}
	if opts.HelloTimeout <= 0 {
		opts.HelloTimeout = defaults.HelloTimeout
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = defaults.WriteTimeout
	}
	if opts.GracefulTimeout <= 0 {
		opts.GracefulTimeout = defaults.GracefulTimeout
	}
	if opts.CloseTimeout <= 0 {
		opts.CloseTimeout = defaults.CloseTimeout
	}
	if opts.BackoffBase <= 0 {
		opts.BackoffBase = defaults.BackoffBase
	}
	if opts.BackoffCap <= 0 {
		opts.BackoffCap = defaults.BackoffCap
	}
	if opts.AuthBackoffBase <= 0 {
		opts.AuthBackoffBase = defaults.AuthBackoffBase
	}
	if opts.AuthBackoffCap <= 0 {
		opts.AuthBackoffCap = defaults.AuthBackoffCap
	}
	if opts.BackoffResetAfter <= 0 {
		opts.BackoffResetAfter = defaults.BackoffResetAfter
	}
	if opts.RandFloat64 == nil {
		opts.RandFloat64 = defaults.RandFloat64
	}
	return opts
}

type agentClient struct {
	cfg       config
	logger    *slog.Logger
	bus       *core.EventBus
	runner    *core.Runner
	opts      agentOptions
	agentName atomic.Pointer[string]
}

func (c *agentClient) setAgentName(name string) {
	trimmed := strings.TrimSpace(name)
	c.agentName.Store(&trimmed)
}

func (c *agentClient) getAgentName() string {
	if p := c.agentName.Load(); p != nil {
		return *p
	}
	return ""
}

func newAgentClient(cfg config, logger *slog.Logger, opts agentOptions) *agentClient {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	opts = normalizeAgentOptions(opts)
	bus := core.NewEventBus()
	runner := core.NewRunner(core.RunnerConfig{
		ResticPath: cfg.ResticPath,
		Env:        resticScrubEnv(),
		EventBus:   bus,
		Logger:     logger,
	})
	return &agentClient{
		cfg:    cfg,
		logger: logger,
		bus:    bus,
		runner: runner,
		opts:   opts,
	}
}

func (c *agentClient) Close() {
	if c != nil && c.bus != nil {
		c.bus.Close()
	}
}

// run connects to the server and reconnects with exponential backoff until ctx
// is canceled. It never returns secret material in errors or logs.
func (c *agentClient) run(ctx context.Context) error {
	normalAttempt := 0
	authAttempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		connected, healthyFor, authRejected, err := c.connectAndServe(ctx)
		if ctx.Err() != nil {
			return nil
		}
		// Only reset backoff attempts after the connection stayed healthy for
		// a sustained threshold. A handshake followed by an immediate drop
		// must keep backing off up to the cap to avoid reconnect storms.
		if connected && healthyFor >= c.opts.BackoffResetAfter {
			normalAttempt = 0
			authAttempt = 0
		}

		var delay time.Duration
		if authRejected {
			delay = computeAuthBackoff(authAttempt, c.opts.RandFloat64(), c.opts.AuthBackoffBase, c.opts.AuthBackoffCap)
			authAttempt++
		} else {
			delay = computeNormalBackoff(normalAttempt, c.opts.RandFloat64(), c.opts.BackoffBase, c.opts.BackoffCap)
			normalAttempt++
		}
		if err != nil {
			safe := redactSecrets(err.Error(), c.cfg.Token)
			if authRejected {
				c.logger.Error("agent authentication failed", "error", safe, "retry_in", delay)
			} else {
				c.logger.Warn("agent connection failed; reconnecting", "error", safe, "retry_in", delay)
			}
		}
		attempt := normalAttempt
		if authRejected {
			attempt = authAttempt
		}
		c.logger.Debug("agent reconnect backoff",
			"attempt", attempt,
			"auth_rejected", authRejected,
			"retry_in_ms", delay.Milliseconds(),
		)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil
		case <-timer.C:
		}
	}
}

func agentCapabilities() []string {
	return []string{"restic.backup", "fs.list_dir", agentproto.CapBackupOptionsV1}
}

func (c *agentClient) connectAndServe(ctx context.Context) (connected bool, healthyFor time.Duration, authRejected bool, err error) {
	conn, authRejected, err := c.dial(ctx)
	if err != nil {
		return false, 0, authRejected, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = conn.CloseNow()
		}
	}()

	hostname, hostErr := os.Hostname()
	if hostErr != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown"
	}
	version := clientVersion()
	hello, err := agentproto.NewFrame(agentproto.FrameHello, agentproto.HelloPayload{
		Hostname:     hostname,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Version:      version,
		Capabilities: agentCapabilities(),
	})
	if err != nil {
		return false, 0, false, errors.New("failed to encode hello frame")
	}
	if err := writeConnFrame(ctx, conn, hello, c.opts.WriteTimeout); err != nil {
		if ctx.Err() != nil {
			return false, 0, false, ctx.Err()
		}
		return false, 0, false, fmt.Errorf("send hello failed: %s", redactSecrets(err.Error(), c.cfg.Token))
	}
	ackFrame, err := readConnFrame(ctx, conn, c.opts.HelloTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return false, 0, false, ctx.Err()
		}
		return false, 0, false, fmt.Errorf("wait for hello_ack failed: %s", redactSecrets(err.Error(), c.cfg.Token))
	}
	if ackFrame.Type != agentproto.FrameHelloAck {
		return false, 0, false, fmt.Errorf("expected hello_ack, got %s", ackFrame.Type)
	}
	ack, err := agentproto.DecodePayload[agentproto.HelloAckPayload](ackFrame)
	if err != nil {
		return false, 0, false, errors.New("invalid hello_ack frame")
	}
	heartbeat := time.Duration(ack.HeartbeatIntervalSec) * time.Second
	if heartbeat <= 0 {
		heartbeat = defaultHeartbeat
	}
	c.setAgentName(ack.AgentName)
	c.logger.Info("agent connected",
		"agent_id", ack.AgentID,
		"agent_name", ack.AgentName,
		"server_version", ack.ServerVersion,
		"heartbeat_interval", heartbeat,
		"hostname", hostname,
	)

	servedSince := time.Now()
	serveErr := c.serveSession(ctx, conn, heartbeat)
	healthyFor = time.Since(servedSince)
	closed = true
	reason := "connection closed"
	if serveErr != nil {
		reason = redactSecrets(serveErr.Error(), c.cfg.Token)
	}
	disconnectLevel := slog.LevelInfo
	if ctx.Err() == nil && serveErr != nil {
		disconnectLevel = slog.LevelWarn
	}
	c.logger.Log(context.Background(), disconnectLevel, "agent disconnected",
		"agent_id", ack.AgentID,
		"agent_name", ack.AgentName,
		"reason", reason,
		"connected_ms", healthyFor.Milliseconds(),
	)
	if ctx.Err() != nil {
		return true, healthyFor, false, nil
	}
	return true, healthyFor, false, serveErr
}

func clientVersion() string {
	if strings.TrimSpace(versionString) == "" {
		return "0.0.0-dev"
	}
	return versionString
}

func (c *agentClient) dial(ctx context.Context) (*websocket.Conn, bool, error) {
	dialCtx, cancel := context.WithTimeout(ctx, c.opts.DialTimeout)
	defer cancel()

	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	// InsecureSkipVerify is explicitly opt-in via --insecure-skip-verify.
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: c.cfg.InsecureSkipVerify} //nolint:gosec
	httpClient := &http.Client{Transport: transport}

	conn, resp, err := websocket.Dial(dialCtx, wsEndpoint(c.cfg.ServerURL), &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: http.Header{
			"Authorization": {"Bearer " + c.cfg.Token},
		},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		authRejected := status == http.StatusUnauthorized || status == http.StatusForbidden
		var msg string
		switch {
		case authRejected:
			msg = fmt.Sprintf("authentication failed (HTTP %d): verify the agent token and that it has not been revoked", status)
		case status != 0:
			msg = fmt.Sprintf("websocket handshake failed (HTTP %d)", status)
		case errors.Is(dialCtx.Err(), context.DeadlineExceeded):
			msg = "websocket dial timed out"
		default:
			msg = "websocket dial failed: " + redactSecrets(err.Error(), c.cfg.Token)
		}
		return nil, authRejected, errors.New(msg)
	}
	conn.SetReadLimit(maxFrameBytes)
	return conn, false, nil
}

func writeConnFrame(parent context.Context, conn *websocket.Conn, frame *agentproto.Frame, timeout time.Duration) error {
	data, err := agentproto.Encode(frame)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("timed out writing control-plane frame")
		}
		return err
	}
	return nil
}

func readConnFrame(parent context.Context, conn *websocket.Conn, timeout time.Duration) (*agentproto.Frame, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	msgType, data, err := conn.Read(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("timed out waiting for control-plane frame")
		}
		return nil, err
	}
	if msgType != websocket.MessageText {
		return nil, errors.New("unexpected non-text websocket message")
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("invalid control-plane frame: %w", err)
	}
	return frame, nil
}

// exponentialDelay returns base * 2^attempt capped at cap.
func exponentialDelay(attempt int, base, cap time.Duration) time.Duration {
	if base <= 0 {
		base = defaultBackoffBase
	}
	if cap <= 0 {
		cap = defaultBackoffCap
	}
	if cap < base {
		cap = base
	}
	if attempt < 0 {
		attempt = 0
	}
	delay := base
	for i := 0; i < attempt; i++ {
		if delay >= cap/2 {
			return cap
		}
		delay *= 2
		if delay >= cap {
			return cap
		}
	}
	return delay
}

// computeNormalBackoff applies ±20% jitter around the exponential delay:
// 1s base, 30s cap (before jitter).
func computeNormalBackoff(attempt int, jitter float64, base, cap time.Duration) time.Duration {
	delay := exponentialDelay(attempt, base, cap)
	jitter = clampUnit(jitter)
	factor := 0.8 + 0.4*jitter
	return time.Duration(float64(delay) * factor)
}

// computeAuthBackoff backs off aggressively after HTTP 401/403 handshake
// failures: a 30s floor with a longer cap (5m by default), plus 0..25% jitter.
func computeAuthBackoff(attempt int, jitter float64, base, cap time.Duration) time.Duration {
	delay := exponentialDelay(attempt, base, cap)
	jitter = clampUnit(jitter)
	factor := 1.0 + 0.25*jitter
	return time.Duration(float64(delay) * factor)
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}
