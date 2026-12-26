// Package agenthub implements the server side of Drey's remote Agent control
// plane: WebSocket authentication and connection management, remote backup run
// dispatch, event bridging and disconnect cleanup.
//
// It is intentionally separate from internal/api and internal/core so the pure
// core domain layer stays free of WebSocket and HTTP transports.
package agenthub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/logging"
	"github.com/haiquand/drey/internal/redact"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/store"
)

// Default protocol and lifecycle timings.
const (
	DefaultHeartbeatInterval  = 30 * time.Second
	DefaultHeartbeatTimeout   = 90 * time.Second
	DefaultHelloTimeout       = 10 * time.Second
	DefaultWriteTimeout       = 10 * time.Second
	DefaultEphemeralTTL       = time.Hour
	DefaultCancelGraceTimeout = 5 * time.Second
	DefaultListDirTimeout     = 10 * time.Second
	defaultPersistTimeout     = 10 * time.Second
	maxFrameBytes             = 16 << 20
)

// Package errors. Callers match them with errors.Is.
var (
	// ErrAgentOffline reports dispatch to an agent with no active connection.
	ErrAgentOffline = errors.New("agenthub: agent is offline")
	// ErrAgentRevoked reports a revoked or deleted agent. ValidateDispatch wraps
	// it together with ErrAgentOffline so existing callers still see offline.
	ErrAgentRevoked = errors.New("agenthub: agent is revoked or deleted")
	// ErrAgentNotGranted reports dispatch for a repository the agent has no
	// explicit grant for.
	ErrAgentNotGranted = errors.New("agenthub: agent is not authorized for this repository")
	// ErrRunNotActive reports canceling a run that is not owned by a live
	// remote connection.
	ErrRunNotActive = errors.New("agenthub: run is not active on a remote agent")
	// ErrHeartbeatTimeout reports a connection with no inbound frame within
	// the heartbeat timeout window.
	ErrHeartbeatTimeout = errors.New("agenthub: heartbeat timeout")
	// ErrHubClosed reports a connection attempt after Close.
	ErrHubClosed = errors.New("agenthub: hub is closed")
	// ErrListDirTimeout reports a remote ListDir call that exceeded its timeout.
	ErrListDirTimeout = errors.New("agenthub: list dir request timed out")
)

// AgentMetadata is the host metadata reported by an Agent in its hello frame.
// It is kept in the Hub so API responses can reflect live metadata without
// exposing any token material.
type AgentMetadata struct {
	Hostname string
	OS       string
	Arch     string
	Version  string
}

// Config configures a Hub.
type Config struct {
	Store         *store.Store
	EventBus      *core.EventBus
	Ephemeral     *restserver.EphemeralTokenStore
	Locker        *core.RepoLocker
	PublicURL     string
	ServerVersion string
	Logger        *slog.Logger

	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	HelloTimeout      time.Duration
	WriteTimeout      time.Duration
	EphemeralTTL      time.Duration
	// CancelGraceTimeout bounds how long RunBackup waits for an Agent's
	// run.result after sending run.cancel before forcing a canceled outcome
	// and revoking the run-scoped token / releasing the repository lock.
	CancelGraceTimeout time.Duration
	// ListDirTimeout bounds a single remote ListDir request over WebSocket.
	ListDirTimeout time.Duration

	// SnapshotInvalidator drops cached snapshot listings for a repository after
	// a remote backup completes successfully.
	SnapshotInvalidator func(repoID string)
}

func (cfg *Config) applyDefaults() {
	if cfg.EventBus == nil {
		cfg.EventBus = core.NewEventBus()
	}
	if cfg.Ephemeral == nil {
		cfg.Ephemeral = restserver.NewEphemeralTokenStore()
	}
	if cfg.Locker == nil {
		cfg.Locker = core.NewRepoLocker()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if strings.TrimSpace(cfg.ServerVersion) == "" {
		cfg.ServerVersion = "0.0.0-dev"
	}
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cfg.PublicURL), "rest:")), "/")
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = DefaultHeartbeatTimeout
	}
	if cfg.HelloTimeout <= 0 {
		cfg.HelloTimeout = DefaultHelloTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = DefaultWriteTimeout
	}
	if cfg.EphemeralTTL <= 0 {
		cfg.EphemeralTTL = DefaultEphemeralTTL
	}
	if cfg.CancelGraceTimeout <= 0 {
		cfg.CancelGraceTimeout = DefaultCancelGraceTimeout
	}
	if cfg.ListDirTimeout <= 0 {
		cfg.ListDirTimeout = DefaultListDirTimeout
	}
}

// RunRequest describes a remote backup run bound to a pre-created run row.
type RunRequest struct {
	RunID             string
	BackupID          string
	BackupName        string
	AgentID           string
	RepoID            string
	Operation         string
	Sources           []string
	Excludes          []string
	IExcludes         []string
	ExcludeFiles      []string
	ExcludeCaches     bool
	ExcludeIfPresent  []string
	ExcludeLargerThan string
	OneFileSystem     bool
	Host              string
	Compression       string
	SkipIfUnchanged   bool
	LimitUpload       int
	LimitDownload     int
	ReadConcurrency   int
	Tags              []string
}

// RunOutcome is the terminal state persisted for a remote run. Output carries
// the sanitized restic process log reported by the Agent (empty for older
// agents that do not send it). PersistFailed reports that the terminal state
// and log could not be committed: the stored run remains running for startup
// recovery and callers must not treat the remaining outcome fields as a
// persisted terminal result.
type RunOutcome struct {
	Status        store.RunStatus
	ExitCode      *int
	SnapshotID    string
	Summary       json.RawMessage
	Output        string
	ErrorMsg      string
	PersistFailed bool
}

type activeRun struct {
	runID       string
	backupID    string
	agentID     string
	repoID      string
	operation   string
	conn        *connection
	lockRelease func()
	secrets     []string

	logMu    sync.Mutex
	eventLog []string

	once    sync.Once
	outcome RunOutcome
	done    chan struct{}
}

type connection struct {
	id        uint64
	hub       *Hub
	agentID   string
	agentName string
	caps      map[string]struct{}
	ws        *websocket.Conn
	ctx       context.Context
	cancel    context.CancelFunc

	writeMu     sync.Mutex
	closeOnce   sync.Once
	cleanupOnce sync.Once
	readyOnce   sync.Once
	ready       chan struct{}
	online      atomic.Bool

	reasonMu sync.Mutex
	reason   string
}

func (c *connection) hasCapability(name string) bool {
	if c == nil || len(c.caps) == 0 {
		return false
	}
	_, ok := c.caps[name]
	return ok
}

func capabilitySet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

type pendingListDir struct {
	conn *connection
	ch   chan agentproto.ListDirResponsePayload
}

// Hub owns active Agent connections and in-flight remote runs.
type Hub struct {
	cfg Config

	mu             sync.Mutex
	conns          map[string]*connection
	runs           map[string]*activeRun
	starting       map[string]string
	listDirPending map[string]*pendingListDir
	metadata       map[string]AgentMetadata
	disconnecting  map[string]struct{}
	closed         bool
	nextID         uint64
}

// New creates a Hub. Store is required.
func New(cfg Config) (*Hub, error) {
	if cfg.Store == nil {
		return nil, errors.New("agenthub: Config.Store is required")
	}
	cfg.applyDefaults()
	return &Hub{
		cfg:            cfg,
		conns:          make(map[string]*connection),
		runs:           make(map[string]*activeRun),
		starting:       make(map[string]string),
		listDirPending: make(map[string]*pendingListDir),
		metadata:       make(map[string]AgentMetadata),
		disconnecting:  make(map[string]struct{}),
	}, nil
}

// NewHub is an alias for New.
func NewHub(cfg Config) (*Hub, error) { return New(cfg) }

// ServeHTTP implements http.Handler for GET /api/v1/agents/ws.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.ServeWS(w, r)
}

// ServeWS authenticates and upgrades an Agent WebSocket connection.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.cfg.Store == nil {
		writeAuthError(w, http.StatusServiceUnavailable, "agent hub is not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeAuthError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	token, ok := parseBearerToken(r.Header.Get("Authorization"))
	if !ok || !strings.HasPrefix(token, "drey_ag_") {
		h.cfg.Logger.Warn("agent websocket authentication failed", "reason", "missing_or_invalid_token")
		writeUnauthorized(w)
		return
	}
	agent, err := h.cfg.Store.VerifyAgentToken(r.Context(), token)
	if err != nil {
		// Unknown, malformed and revoked tokens all collapse to 401.
		h.cfg.Logger.Warn("agent websocket authentication failed", "reason", "token_rejected")
		writeUnauthorized(w)
		return
	}
	if h.isClosed() {
		writeAuthError(w, http.StatusServiceUnavailable, "agent hub is closed")
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		// Accept has already written an HTTP error response.
		return
	}
	ws.SetReadLimit(maxFrameBytes)

	connCtx, cancel := context.WithCancel(context.Background())
	conn := &connection{
		hub:       h,
		agentID:   agent.ID,
		agentName: agent.Name,
		ws:        ws,
		ctx:       connCtx,
		cancel:    cancel,
		ready:     make(chan struct{}),
	}
	defer cancel()

	// First frame must be hello within a bounded timeout.
	frame, err := readFrame(connCtx, ws, h.cfg.HelloTimeout)
	if err != nil {
		conn.cleanup("hello handshake failed")
		return
	}
	if frame.Type != agentproto.FrameHello {
		conn.cleanup("expected hello frame")
		return
	}
	hello, err := agentproto.DecodePayload[agentproto.HelloPayload](frame)
	if err != nil {
		conn.cleanup("invalid hello frame")
		return
	}

	// Re-verify after hello: the token may have been revoked or the agent
	// deleted between the HTTP upgrade and registration.
	if err := h.reverifyAgent(agent.ID, token); err != nil {
		conn.cleanup("agent revoked or deleted during handshake")
		return
	}
	meta := AgentMetadata{
		Hostname: strings.TrimSpace(hello.Hostname),
		OS:       strings.TrimSpace(hello.OS),
		Arch:     strings.TrimSpace(hello.Arch),
		Version:  strings.TrimSpace(hello.Version),
	}
	conn.caps = capabilitySet(hello.Capabilities)
	if err := h.updateAgentHello(agent.ID, meta); err != nil {
		conn.cleanup("agent no longer registered")
		return
	}

	ack, err := agentproto.NewFrame(agentproto.FrameHelloAck, agentproto.HelloAckPayload{
		AgentID:              agent.ID,
		AgentName:            agent.Name,
		HeartbeatIntervalSec: heartbeatIntervalSeconds(h.cfg.HeartbeatInterval),
		ServerVersion:        h.cfg.ServerVersion,
	})
	if err != nil {
		conn.cleanup("hello ack failed")
		return
	}

	// Re-check immediately before registering so a revocation race cannot leave
	// a revoked agent online. Registration itself is serialized against
	// DisconnectAgent via h.disconnecting.
	if err := h.reverifyAgent(agent.ID, token); err != nil {
		conn.cleanup("agent revoked or deleted during handshake")
		return
	}
	old, registered := h.registerConnection(conn, meta)
	if !registered {
		conn.cleanup("agent registration rejected")
		return
	}
	if old != nil && old != conn {
		old.shutdown("replaced by new connection")
	}

	// hello_ack is written before the connection becomes ready, so a
	// concurrent RunBackup can never send run.dispatch ahead of hello_ack.
	if err := conn.writeFrame(connCtx, ack); err != nil {
		conn.cleanup("hello_ack write failed")
		if old != nil && old != conn {
			old.cleanup("replaced by new connection")
		}
		return
	}
	if !h.tryMarkReady(conn) {
		conn.cleanup("agent disconnected during handshake")
		if old != nil && old != conn {
			old.cleanup("replaced by new connection")
		}
		return
	}
	h.cfg.Logger.Info("agent online",
		"agent_id", agent.ID,
		"agent_name", agent.Name,
		"version", meta.Version,
		"hostname", meta.Hostname,
	)
	if old != nil && old != conn {
		old.cleanup("replaced by new connection")
	}

	reason := classifyReadLoopError(conn, h.readLoop(conn))
	conn.cleanup(reason)
}

func classifyReadLoopError(conn *connection, err error) string {
	if conn != nil {
		if existing := strings.TrimSpace(conn.currentReason()); existing != "" && existing != "connection closed" {
			return existing
		}
	}
	switch {
	case err == nil:
		return "connection closed"
	case errors.Is(err, ErrHeartbeatTimeout):
		return "heartbeat timeout"
	case errors.Is(err, store.ErrNotFound):
		return "agent deleted"
	case websocket.CloseStatus(err) == websocket.StatusNormalClosure:
		return "connection closed"
	case websocket.CloseStatus(err) != -1:
		return fmt.Sprintf("abnormal close (%d)", websocket.CloseStatus(err))
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case strings.Contains(err.Error(), "expected text frame"):
		return "expected text frame"
	case strings.Contains(err.Error(), "decode frame"):
		return "invalid frame"
	default:
		msg := strings.TrimSpace(redact.Patterns(err.Error()))
		if msg == "" {
			return "read error"
		}
		return "read error: " + msg
	}
}

func heartbeatIntervalSeconds(d time.Duration) int {
	sec := int(d / time.Second)
	if sec < 1 {
		sec = 1
	}
	return sec
}

func (h *Hub) readLoop(conn *connection) error {
	for {
		frame, err := readFrame(conn.ctx, conn.ws, h.cfg.HeartbeatTimeout)
		if err != nil {
			return err
		}
		switch frame.Type {
		case agentproto.FramePing:
			payload, err := agentproto.DecodePayload[agentproto.PingPayload](frame)
			if err != nil {
				return err
			}
			logging.Trace(conn.ctx, h.cfg.Logger, "agent ws ping received", "agent_id", conn.agentID, "nonce", payload.Nonce)
			if err := h.touchAgent(conn.agentID); err != nil && errors.Is(err, store.ErrNotFound) {
				return err
			}
			pong, err := agentproto.NewFrame(agentproto.FramePong, agentproto.PongPayload{Nonce: payload.Nonce})
			if err != nil {
				return err
			}
			if err := conn.writeFrame(conn.ctx, pong); err != nil {
				return err
			}
			logging.Trace(conn.ctx, h.cfg.Logger, "agent ws pong sent", "agent_id", conn.agentID, "nonce", payload.Nonce)
		case agentproto.FramePong:
			payload, err := agentproto.DecodePayload[agentproto.PongPayload](frame)
			if err != nil {
				return err
			}
			logging.Trace(conn.ctx, h.cfg.Logger, "agent ws pong received", "agent_id", conn.agentID, "nonce", payload.Nonce)
			if err := h.touchAgent(conn.agentID); err != nil && errors.Is(err, store.ErrNotFound) {
				return err
			}
		case agentproto.FrameRunEvent:
			payload, err := agentproto.DecodePayload[agentproto.RunEventPayload](frame)
			if err != nil {
				return err
			}
			logging.Trace(conn.ctx, h.cfg.Logger, "agent run event received", "agent_id", conn.agentID, "run_id", payload.RunID, "event_type", payload.Type)
			h.handleRunEvent(conn, payload)
		case agentproto.FrameRunResult:
			payload, err := agentproto.DecodePayload[agentproto.RunResultPayload](frame)
			if err != nil {
				return err
			}
			h.handleRunResult(conn, payload)
		case agentproto.FrameListDirResponse:
			payload, err := agentproto.DecodePayload[agentproto.ListDirResponsePayload](frame)
			if err != nil {
				return err
			}
			h.cfg.Logger.Debug("agent list dir response received", "agent_id", conn.agentID, "req_id", payload.ReqID, "entries", len(payload.Entries))
			h.handleListDirResponse(conn, payload)
		default:
			// Ignore frames that are not valid agent-to-server frames instead
			// of tearing down an otherwise healthy connection.
		}
	}
}

func readFrame(ctx context.Context, ws *websocket.Conn, timeout time.Duration) (*agentproto.Frame, error) {
	readCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		readCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	msgType, data, err := ws.Read(readCtx)
	if err != nil {
		if errors.Is(readCtx.Err(), context.DeadlineExceeded) {
			return nil, ErrHeartbeatTimeout
		}
		return nil, err
	}
	if msgType != websocket.MessageText {
		return nil, errors.New("agenthub: expected text frame")
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("agenthub: decode frame: %w", err)
	}
	return frame, nil
}

func (c *connection) markReady() {
	c.online.Store(true)
	c.readyOnce.Do(func() { close(c.ready) })
}

func (c *connection) waitReady(ctx context.Context) error {
	if c == nil {
		return ErrAgentOffline
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-c.ready:
		return nil
	case <-c.ctx.Done():
		return ErrAgentOffline
	case <-ctx.Done():
		return ctx.Err()
	}
}

// writeFrame writes a single frame to the shared WebSocket connection. Callers
// must pass a connection-scoped context (or a deadline-bounded context that is
// not canceled by a single run/request), because canceling the context passed
// to websocket.Conn.Write permanently closes the underlying connection.
func (c *connection) writeFrame(ctx context.Context, frame *agentproto.Frame) error {
	data, err := agentproto.Encode(frame)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.hub.cfg.WriteTimeout
	writeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.ws.Write(writeCtx, websocket.MessageText, data)
}

func (c *connection) setReason(reason string) {
	if strings.TrimSpace(reason) == "" {
		return
	}
	c.reasonMu.Lock()
	c.reason = reason
	c.reasonMu.Unlock()
}

func (c *connection) currentReason() string {
	c.reasonMu.Lock()
	defer c.reasonMu.Unlock()
	if c.reason != "" {
		return c.reason
	}
	return "connection closed"
}

func (c *connection) shutdown(reason string) {
	c.setReason(reason)
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.ws.CloseNow()
	})
}

func (c *connection) cleanup(reason string) {
	if strings.TrimSpace(reason) == "" {
		reason = c.currentReason()
	}
	c.cleanupOnce.Do(func() {
		c.setReason(reason)
		c.shutdown(reason)
		c.hub.cleanupConnection(c, reason)
	})
}

func (h *Hub) tryMarkReady(conn *connection) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.conns[conn.agentID] != conn {
		return false
	}
	if _, blocked := h.disconnecting[conn.agentID]; blocked {
		return false
	}
	conn.markReady()
	return true
}

func (h *Hub) registerConnection(conn *connection, meta AgentMetadata) (*connection, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	if _, blocked := h.disconnecting[conn.agentID]; blocked {
		return nil, false
	}
	h.nextID++
	conn.id = h.nextID
	old := h.conns[conn.agentID]
	h.conns[conn.agentID] = conn
	h.metadata[conn.agentID] = meta
	return old, true
}

func isNormalDisconnectReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "", "connection closed", "server shutting down", "agent deleted", "agent token revoked", "replaced by new connection":
		return true
	default:
		return false
	}
}

func (h *Hub) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *Hub) cleanupConnection(conn *connection, reason string) {
	h.mu.Lock()
	wasCurrent := h.conns[conn.agentID] == conn
	if wasCurrent {
		delete(h.conns, conn.agentID)
		// Revoke any run-scoped credentials for this agent while still inside
		// the hub lock so a replacement connection cannot have its fresh token
		// wiped by an old connection's cleanup.
		if h.cfg.Ephemeral != nil {
			h.cfg.Ephemeral.RevokeByAgent(conn.agentID)
		}
	}
	owned := make([]*activeRun, 0)
	for runID, run := range h.runs {
		if run.conn == conn {
			delete(h.runs, runID)
			owned = append(owned, run)
		}
	}
	pendingDirs := make([]*pendingListDir, 0)
	for reqID, pending := range h.listDirPending {
		if pending.conn == conn {
			delete(h.listDirPending, reqID)
			pendingDirs = append(pendingDirs, pending)
		}
	}
	h.mu.Unlock()

	for _, pending := range pendingDirs {
		close(pending.ch)
	}

	switch {
	case !conn.online.Load():
		h.cfg.Logger.Warn("agent handshake failed",
			"agent_id", conn.agentID,
			"agent_name", conn.agentName,
			"reason", reason,
		)
	case !wasCurrent:
		h.cfg.Logger.Debug("agent connection replaced",
			"agent_id", conn.agentID,
			"agent_name", conn.agentName,
			"reason", reason,
		)
	case isNormalDisconnectReason(reason):
		h.cfg.Logger.Info("agent offline",
			"agent_id", conn.agentID,
			"agent_name", conn.agentName,
			"reason", reason,
		)
	default:
		h.cfg.Logger.Warn("agent disconnected abnormally",
			"agent_id", conn.agentID,
			"agent_name", conn.agentName,
			"reason", reason,
		)
	}

	message := "run interrupted: agent disconnected"
	if strings.TrimSpace(reason) != "" {
		message += ": " + strings.TrimSpace(reason)
	}
	for _, run := range owned {
		h.completeRun(run, RunOutcome{
			Status:   store.RunStatusInterrupted,
			ErrorMsg: message,
		})
	}
}

// reverifyAgent re-checks the bearer token after the WebSocket upgrade. It
// rejects revoked or deleted agents before they can be registered.
func (h *Hub) reverifyAgent(agentID, token string) error {
	if h == nil || h.cfg.Store == nil {
		return ErrAgentOffline
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	agent, err := h.cfg.Store.VerifyAgentToken(ctx, token)
	if err != nil {
		return err
	}
	if agent.ID != agentID || agent.Revoked() {
		return ErrAgentRevoked
	}
	return nil
}

// AgentMetadata returns the last hello metadata reported by an Agent. Live
// metadata from the current connection wins; otherwise the persisted metadata
// is used so offline agents (and fresh Hub instances after a restart) keep the
// host information last reported in hello.
func (h *Hub) AgentMetadata(agentID string) (AgentMetadata, bool) {
	if h == nil {
		return AgentMetadata{}, false
	}
	agentID = strings.TrimSpace(agentID)
	h.mu.Lock()
	meta, ok := h.metadata[agentID]
	h.mu.Unlock()
	if ok {
		return meta, true
	}
	if h.cfg.Store == nil {
		return AgentMetadata{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	agent, err := h.cfg.Store.GetAgentByID(ctx, agentID)
	if err != nil {
		return AgentMetadata{}, false
	}
	meta = AgentMetadata{Hostname: agent.Hostname, OS: agent.OS, Arch: agent.Arch, Version: agent.Version}
	if meta == (AgentMetadata{}) {
		return AgentMetadata{}, false
	}
	return meta, true
}

func (h *Hub) updateAgentHello(agentID string, meta AgentMetadata) error {
	if h == nil || h.cfg.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.cfg.Store.UpdateAgentMetadata(ctx, agentID, meta.Hostname, meta.OS, meta.Arch, meta.Version)
}

func (h *Hub) touchAgent(agentID string) error {
	if h == nil || h.cfg.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.cfg.Store.TouchAgentSeen(ctx, agentID)
}

// IsOnline reports whether an Agent currently has an active WebSocket.
func (h *Hub) IsOnline(agentID string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.conns[strings.TrimSpace(agentID)]
	return ok
}

// OnlineCount returns how many Agents are currently connected.
func (h *Hub) OnlineCount() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns)
}

// OnlineAgentIDs returns the sorted ids of connected Agents.
func (h *Hub) OnlineAgentIDs() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.conns))
	for id := range h.conns {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// IsRunActive reports whether a remote run is currently in flight.
func (h *Hub) IsRunActive(runID string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.runs[strings.TrimSpace(runID)]
	return ok
}

// ValidateDispatch verifies that the agent is online and holds an explicit
// repository grant before a run is created.
func (h *Hub) ValidateDispatch(ctx context.Context, agentID, repoID string) error {
	if h == nil {
		return ErrAgentOffline
	}
	if ctx == nil {
		ctx = context.Background()
	}
	agentID = strings.TrimSpace(agentID)
	repoID = strings.TrimSpace(repoID)
	// Re-check persistence on every dispatch: a stale connection must never
	// authorize work after its agent was revoked or deleted.
	agent, err := h.cfg.Store.GetAgentByID(ctx, agentID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: %w", ErrAgentOffline, ErrAgentRevoked)
		}
		return err
	}
	if agent.Revoked() {
		return fmt.Errorf("%w: %w", ErrAgentOffline, ErrAgentRevoked)
	}
	if !h.IsOnline(agentID) {
		return ErrAgentOffline
	}
	if _, err := h.cfg.Store.GetGrant(ctx, agentID, repoID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrAgentNotGranted
		}
		return err
	}
	return nil
}

func (h *Hub) activeConnection(agentID string) *connection {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[strings.TrimSpace(agentID)]
}

// RunBackup dispatches a backup run to a connected Agent and blocks until the
// run reaches a terminal state. The Hub persists the terminal run state,
// revokes run-scoped tokens, releases the repository lock and refreshes the
// snapshot cache. Early validation failures mark an already-created running run
// as failed so it can never remain stuck.
func (h *Hub) RunBackup(ctx context.Context, req RunRequest) (RunOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.RunID = strings.TrimSpace(req.RunID)
	req.AgentID = strings.TrimSpace(req.AgentID)
	req.RepoID = strings.TrimSpace(req.RepoID)
	if req.Operation == "" {
		req.Operation = string(core.OperationBackup)
	}
	if req.RunID == "" {
		return RunOutcome{Status: store.RunStatusFailed, ErrorMsg: "run id is required"},
			errors.New("agenthub: run id is required")
	}

	h.beginStartingRun(req.RunID)
	defer h.endStartingRun(req.RunID)
	if outcome, err, canceled := h.abortStartingRun(ctx, req); canceled {
		return outcome, err
	}

	// 1. Online + grant checks before touching locks or issuing credentials.
	if err := h.ValidateDispatch(ctx, req.AgentID, req.RepoID); err != nil {
		return h.failUnstartedRun(req, store.RunStatusFailed, err.Error()), err
	}
	if _, err := h.cfg.Store.GetGrant(ctx, req.AgentID, req.RepoID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = ErrAgentNotGranted
		}
		return h.failUnstartedRun(req, store.RunStatusFailed, err.Error()), err
	}

	repository, err := h.cfg.Store.GetRepository(ctx, req.RepoID)
	if err != nil {
		msg := "repository not found"
		if !errors.Is(err, store.ErrNotFound) {
			msg = "load repository failed"
		}
		return h.failUnstartedRun(req, store.RunStatusFailed, msg), err
	}

	if outcome, err, canceled := h.abortStartingRun(ctx, req); canceled {
		return outcome, err
	}

	// 2. Serialize against local and other remote runs for the same repo.
	release, err := h.acquireRepoLock(ctx, repository)
	if err != nil {
		status := store.RunStatusFailed
		message := err.Error()
		if errors.Is(ctx.Err(), context.Canceled) {
			status = store.RunStatusCanceled
			message = "run canceled"
		} else if h.startingCancelPending(req.RunID) {
			status = store.RunStatusCanceled
			message = "run canceled"
		}
		return h.failUnstartedRun(req, status, message), err
	}
	releaseOwned := true
	defer func() {
		if releaseOwned {
			release()
		}
	}()
	if outcome, err, canceled := h.abortStartingRun(ctx, req); canceled {
		return outcome, err
	}

	conn := h.activeConnection(req.AgentID)
	if conn == nil {
		return h.failUnstartedRun(req, store.RunStatusFailed, ErrAgentOffline.Error()), ErrAgentOffline
	}
	if err := conn.waitReady(ctx); err != nil {
		status := store.RunStatusFailed
		message := ErrAgentOffline.Error()
		if ctx.Err() != nil {
			status = store.RunStatusCanceled
			message = "run canceled"
		}
		return h.failUnstartedRun(req, status, message), err
	}
	if outcome, err, canceled := h.abortStartingRun(ctx, req); canceled {
		return outcome, err
	}
	// Revalidate after waiting for hello_ack so a revocation that raced with
	// the handshake is rejected before issuing credentials or locking work.
	if err := h.ValidateDispatch(ctx, req.AgentID, req.RepoID); err != nil {
		return h.failUnstartedRun(req, store.RunStatusFailed, err.Error()), err
	}
	if outcome, err, canceled := h.abortStartingRun(ctx, req); canceled {
		return outcome, err
	}

	password, err := h.cfg.Store.DecryptRepositoryPassword(repository)
	if err != nil {
		return h.failUnstartedRun(req, store.RunStatusFailed, "decrypt repository password failed"), err
	}
	passwordString := string(password)
	secrets := []string{passwordString}
	var (
		restUsername string
		restPassword []byte
	)
	if repository.Type == store.RepoTypeREST && strings.TrimSpace(repository.RestUsername) != "" && !repository.RestPassword.Empty() {
		restUsername = strings.TrimSpace(repository.RestUsername)
		restPassword, err = h.cfg.Store.DecryptRepositoryRestPassword(repository)
		if err != nil {
			return h.failUnstartedRun(req, store.RunStatusFailed, "decrypt repository REST password failed", secrets...), err
		}
		basicPair := restUsername + ":" + string(restPassword)
		secrets = append(secrets, string(restPassword), basicPair, base64.StdEncoding.EncodeToString([]byte(basicPair)))
	}

	var (
		repoURL  string
		repoAuth *agentproto.RepoAuth
	)
	switch repository.Type {
	case store.RepoTypeLocal:
		// Remote repository tokens are always issued in append_only mode; agent
		// grants are locked to append_only by store validation and migration v14.
		token, issueErr := h.cfg.Ephemeral.Issue(req.RunID, req.AgentID, repository.ID, repository.Name, true, h.cfg.EphemeralTTL)
		if issueErr != nil {
			return h.failUnstartedRun(req, store.RunStatusFailed, "issue ephemeral repository token failed", secrets...), issueErr
		}
		secrets = append(secrets, token)
		repoURL = h.localRepoURL(repository.Name)
		repoAuth = &agentproto.RepoAuth{Username: "drey", Token: token}
	case store.RepoTypeREST:
		repoURL = repository.Location
	default:
		err := fmt.Errorf("agenthub: unsupported repository type %q", string(repository.Type))
		return h.failUnstartedRun(req, store.RunStatusFailed, "unsupported repository type", secrets...), err
	}

	payload := agentproto.RunDispatchPayload{
		RunID:          req.RunID,
		BackupID:       strings.TrimSpace(req.BackupID),
		BackupName:     strings.TrimSpace(req.BackupName),
		Operation:      req.Operation,
		RepoURL:        repoURL,
		RepoAuth:       repoAuth,
		RestUsername:   restUsername,
		RestPassword:   string(restPassword),
		ResticPassword: passwordString,
		Sources:        append([]string(nil), req.Sources...),
		Excludes:       append([]string(nil), req.Excludes...),
		Tags:           append([]string(nil), req.Tags...),
	}
	// Only send v0.1.4 backup option fields (including Host and non-empty
	// default Compression="auto") when the connected Agent advertises
	// CapBackupOptionsV1. Older agents decode run.dispatch with
	// DisallowUnknownFields and would otherwise silently drop the frame.
	if conn.hasCapability(agentproto.CapBackupOptionsV1) {
		payload.IExcludes = append([]string(nil), req.IExcludes...)
		payload.ExcludeFiles = append([]string(nil), req.ExcludeFiles...)
		payload.ExcludeCaches = req.ExcludeCaches
		payload.ExcludeIfPresent = append([]string(nil), req.ExcludeIfPresent...)
		payload.ExcludeLargerThan = strings.TrimSpace(req.ExcludeLargerThan)
		payload.OneFileSystem = req.OneFileSystem
		payload.Host = strings.TrimSpace(req.Host)
		payload.Compression = strings.TrimSpace(req.Compression)
		payload.SkipIfUnchanged = req.SkipIfUnchanged
		payload.LimitUpload = req.LimitUpload
		payload.LimitDownload = req.LimitDownload
		payload.ReadConcurrency = req.ReadConcurrency
	}
	if err := payload.Validate(); err != nil {
		if repoAuth != nil {
			h.cfg.Ephemeral.RevokeByRun(req.RunID)
		}
		return h.failUnstartedRun(req, store.RunStatusFailed, "invalid dispatch payload", secrets...), err
	}
	frame, err := agentproto.NewFrame(agentproto.FrameRunDispatch, payload)
	if err != nil {
		if repoAuth != nil {
			h.cfg.Ephemeral.RevokeByRun(req.RunID)
		}
		return h.failUnstartedRun(req, store.RunStatusFailed, "encode dispatch frame failed", secrets...), err
	}

	run := &activeRun{
		runID:       req.RunID,
		backupID:    strings.TrimSpace(req.BackupID),
		agentID:     req.AgentID,
		repoID:      req.RepoID,
		operation:   req.Operation,
		conn:        conn,
		lockRelease: release,
		secrets:     secrets,
		done:        make(chan struct{}),
	}

	// 3. Register ownership atomically against the current connection. A
	// replacement connection that registered in the meantime must not receive
	// (or be blocked by) this run, and a cancel that arrived while waiting for
	// the repository lock must prevent dispatch altogether.
	h.mu.Lock()
	if _, canceled := h.pendingStartingCancelLocked(req.RunID); canceled || ctx.Err() != nil {
		h.mu.Unlock()
		if repoAuth != nil {
			h.cfg.Ephemeral.RevokeByRun(req.RunID)
		}
		return h.failUnstartedRun(req, store.RunStatusCanceled, "run canceled", secrets...), context.Canceled
	}
	if h.closed || h.conns[req.AgentID] != conn {
		h.mu.Unlock()
		if repoAuth != nil {
			h.cfg.Ephemeral.RevokeByRun(req.RunID)
		}
		return h.failUnstartedRun(req, store.RunStatusInterrupted, ErrAgentOffline.Error(), secrets...), ErrAgentOffline
	}
	h.runs[req.RunID] = run
	delete(h.starting, req.RunID)
	releaseOwned = false
	h.mu.Unlock()

	// 4. Dispatch. If the write fails, complete the run immediately so locks
	// and ephemeral tokens are released. A cancellation that raced with
	// registration must not dispatch.
	if err := ctx.Err(); err != nil {
		out := h.completeRun(run, RunOutcome{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "run canceled",
		})
		return out, err
	}
	// Use the connection-scoped context for the shared WebSocket write. A
	// per-run cancellation racing with the write must not cancel Write itself,
	// which makes coder/websocket permanently close the shared connection and
	// tears down every other run multiplexed on it. WriteTimeout still bounds
	// the write inside writeFrame.
	if err := conn.writeFrame(conn.ctx, frame); err != nil {
		out := h.completeRun(run, RunOutcome{
			Status:   store.RunStatusFailed,
			ErrorMsg: "dispatch to agent failed",
		})
		return out, nil
	}

	// 5. Wait for run.result, connection cleanup, or context cancellation.
	select {
	case <-run.done:
		return run.outcome, nil
	case <-ctx.Done():
		grace := h.cfg.CancelGraceTimeout
		if grace <= 0 {
			grace = DefaultCancelGraceTimeout
		}
		deadline := time.Now().Add(grace)
		graceCtx, graceCancel := context.WithDeadline(context.Background(), deadline)
		defer graceCancel()

		cancelFrame, err := agentproto.NewFrame(agentproto.FrameRunCancel, agentproto.RunCancelPayload{
			RunID:  req.RunID,
			Reason: "run canceled",
		})
		if err == nil {
			// Best-effort cancel; the deadline bounds a stuck peer write.
			_ = conn.writeFrame(graceCtx, cancelFrame)
		}

		remaining := time.Until(deadline)
		if remaining > 0 {
			timer := time.NewTimer(remaining)
			select {
			case <-run.done:
				timer.Stop()
				return run.outcome, nil
			case <-timer.C:
			}
		}
		// Grace expired: forcibly revoke the ephemeral token, release the
		// repository lock and persist canceled.
		out := h.completeRun(run, RunOutcome{
			Status:   store.RunStatusCanceled,
			ErrorMsg: "run canceled",
		})
		return out, ctx.Err()
	}
}

func (h *Hub) beginStartingRun(runID string) {
	h.mu.Lock()
	if h.starting == nil {
		h.starting = make(map[string]string)
	}
	h.starting[runID] = ""
	h.mu.Unlock()
}

func (h *Hub) endStartingRun(runID string) {
	h.mu.Lock()
	delete(h.starting, runID)
	h.mu.Unlock()
}

func (h *Hub) pendingStartingCancelLocked(runID string) (string, bool) {
	reason, ok := h.starting[runID]
	if !ok || strings.TrimSpace(reason) == "" {
		return "", false
	}
	return strings.TrimSpace(reason), true
}

func (h *Hub) startingCancelPending(runID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, canceled := h.pendingStartingCancelLocked(runID)
	return canceled
}

func (h *Hub) abortStartingRun(ctx context.Context, req RunRequest) (RunOutcome, error, bool) {
	if h.startingCancelPending(req.RunID) {
		return h.failUnstartedRun(req, store.RunStatusCanceled, "run canceled"), context.Canceled, true
	}
	if err := ctx.Err(); err != nil {
		return h.failUnstartedRun(req, store.RunStatusCanceled, "run canceled"), err, true
	}
	return RunOutcome{}, nil, false
}

func (h *Hub) acquireRepoLock(ctx context.Context, repository *store.Repository) (func(), error) {
	if h.cfg.Locker == nil || repository == nil {
		return func() {}, nil
	}
	return h.cfg.Locker.Acquire(ctx, repoLockKey(repository.Location))
}

// repoLockKey mirrors core.Repository.lockKey so local and remote operations
// share the same lock namespace.
func repoLockKey(location string) string {
	location = strings.TrimSpace(location)
	if strings.Contains(location, "://") {
		return location
	}
	if abs, err := filepath.Abs(location); err == nil {
		return abs
	}
	return filepath.Clean(location)
}

func (h *Hub) localRepoURL(repoName string) string {
	if h.cfg.PublicURL != "" {
		return "rest:" + h.cfg.PublicURL + "/rest/" + repoName + "/"
	}
	return "/rest/" + repoName + "/"
}

func (h *Hub) failUnstartedRun(req RunRequest, status store.RunStatus, message string, secrets ...string) RunOutcome {
	if status == "" {
		status = store.RunStatusFailed
	}
	message = sanitizeSecrets(message, secrets...)
	outcome := RunOutcome{Status: status, ErrorMsg: message}
	if req.RunID != "" && h.cfg.Store != nil {
		logContent := message
		if strings.TrimSpace(logContent) == "" {
			logContent = ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
		_, err := h.cfg.Store.FinishRunWithLog(ctx, req.RunID, store.FinishRunParams{
			Status:   status,
			ErrorMsg: message,
		}, logContent)
		cancel()
		if err != nil {
			if !errors.Is(err, store.ErrConflict) && !errors.Is(err, store.ErrNotFound) {
				h.cfg.Logger.Error("agenthub: persist failed run", "run_id", req.RunID, "error", err)
			}
			outcome.PersistFailed = true
			outcome.ErrorMsg = runPersistFailureMessage(err, secrets...)
		} else if size := len([]byte(logContent)); size > store.RunLogSizeWarnThreshold {
			h.cfg.Logger.Warn("run log exceeds 256KB threshold",
				"run_id", req.RunID,
				"backup_id", strings.TrimSpace(req.BackupID),
				"bytes", size)
		}
	}
	return outcome
}

// completeRun is idempotent: whichever path (run.result, disconnect cleanup or
// context cancellation) reaches it first owns the terminal transition.
func (h *Hub) completeRun(run *activeRun, outcome RunOutcome) RunOutcome {
	run.once.Do(func() {
		h.mu.Lock()
		if h.runs[run.runID] == run {
			delete(h.runs, run.runID)
		}
		h.mu.Unlock()

		if outcome.Status == "" {
			outcome.Status = store.RunStatusFailed
		}
		run.logMu.Lock()
		streamedLog := strings.Join(run.eventLog, "\n")
		run.logMu.Unlock()
		if strings.TrimSpace(streamedLog) != "" {
			if strings.TrimSpace(outcome.Output) == "" {
				outcome.Output = streamedLog
			} else if !strings.Contains(outcome.Output, streamedLog) {
				outcome.Output = strings.TrimRight(outcome.Output, "\n") + "\n" + streamedLog
			}
		}
		outcome.ErrorMsg = sanitizeSecrets(outcome.ErrorMsg, run.secrets...)
		outcome.Output = sanitizeSecrets(outcome.Output, run.secrets...)
		if len(outcome.Summary) > 0 {
			sanitized := strings.TrimSpace(sanitizeSecrets(string(outcome.Summary), run.secrets...))
			if strings.HasPrefix(sanitized, "{") && json.Valid([]byte(sanitized)) {
				outcome.Summary = json.RawMessage(sanitized)
			} else {
				outcome.Summary = json.RawMessage("{}")
			}
		}

		// Revoke run-scoped credentials before anything else can observe the
		// terminal transition.
		if h.cfg.Ephemeral != nil {
			h.cfg.Ephemeral.RevokeByRun(run.runID)
		}
		if run.lockRelease != nil {
			run.lockRelease()
			run.lockRelease = nil
		}

		// The sanitized log is persisted in the same transaction as the terminal
		// run row and backup summary, so anyone who observes the terminal status
		// or event immediately sees the log, and a failed write leaves the run
		// running for startup recovery (#136).
		logContent := outcome.Output
		if strings.TrimSpace(logContent) == "" && strings.TrimSpace(outcome.ErrorMsg) != "" {
			logContent = outcome.ErrorMsg
		}
		if strings.TrimSpace(logContent) == "" {
			logContent = ""
		}
		// Invalidate cached snapshots before committing the terminal run state so
		// DB polling observers that see the terminal row cannot read stale cache.
		if outcome.Status == store.RunStatusCompleted || outcome.Status == store.RunStatusCompletedWithWarnings {
			if h.cfg.SnapshotInvalidator != nil && run.repoID != "" {
				h.cfg.SnapshotInvalidator(run.repoID)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), defaultPersistTimeout)
		_, err := h.cfg.Store.FinishRunWithLog(ctx, run.runID, store.FinishRunParams{
			Status:     outcome.Status,
			ExitCode:   cloneIntPtr(outcome.ExitCode),
			SnapshotID: outcome.SnapshotID,
			Summary:    outcome.Summary,
			ErrorMsg:   outcome.ErrorMsg,
		}, logContent)
		cancel()
		if err != nil {
			h.cfg.Logger.Error("agenthub: persist run result", "run_id", run.runID, "error", err)
			// The terminal state and log did not commit: keep the stored run
			// running for startup recovery, signal the failure explicitly and
			// close done exactly once so waiting callers never hang. No
			// terminal event is published for an unpersisted outcome.
			outcome.PersistFailed = true
			outcome.ErrorMsg = runPersistFailureMessage(err, run.secrets...)
			run.outcome = outcome
			close(run.done)
			return
		}
		if size := len([]byte(logContent)); size > store.RunLogSizeWarnThreshold {
			h.cfg.Logger.Warn("run log exceeds 256KB threshold",
				"run_id", run.runID,
				"backup_id", run.backupID,
				"bytes", size)
		}

		h.publishTerminal(run, outcome)
		run.outcome = outcome
		close(run.done)
	})
	return run.outcome
}

func cloneIntPtr(value *int) *int {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func (h *Hub) handleRunEvent(conn *connection, payload agentproto.RunEventPayload) {
	h.mu.Lock()
	run := h.runs[strings.TrimSpace(payload.RunID)]
	if run == nil || run.conn != conn {
		h.mu.Unlock()
		return
	}
	secrets := append([]string(nil), run.secrets...)
	operation := run.operation
	runID := run.runID
	h.mu.Unlock()

	eventOperation := core.Operation(strings.TrimSpace(payload.Operation))
	if eventOperation == "" {
		eventOperation = core.Operation(operation)
	}
	ev := core.Event{
		Time:       payload.Timestamp,
		RunID:      runID,
		Repository: sanitizeSecrets(payload.Repository, secrets...),
		Operation:  eventOperation,
		Type:       core.EventType(strings.TrimSpace(payload.Type)),
		Message:    sanitizeSecrets(payload.Message, secrets...),
		SnapshotID: payload.SnapshotID,
		Status:     core.Status(strings.TrimSpace(payload.Status)),
		ExitCode:   payload.ExitCode,
		Error:      sanitizeSecrets(payload.Error, secrets...),
		StepID:     sanitizeSecrets(payload.StepID, secrets...),
		Actor:      sanitizeSecrets(payload.Actor, secrets...),
	}
	if payload.Progress != nil {
		ev.Progress = &core.Progress{
			PercentDone:    payload.Progress.PercentDone,
			TotalFiles:     payload.Progress.TotalFiles,
			FilesDone:      payload.Progress.FilesDone,
			TotalBytes:     payload.Progress.TotalBytes,
			BytesDone:      payload.Progress.BytesDone,
			SecondsElapsed: payload.Progress.SecondsElapsed,
			CurrentFiles:   append([]string(nil), payload.Progress.CurrentFiles...),
		}
	}
	if payload.Summary != nil {
		ev.Summary = coreSummaryFromProto(payload.Summary)
	}
	if len(payload.Warnings) > 0 {
		ev.Warnings = make([]core.Warning, 0, len(payload.Warnings))
		for _, warning := range payload.Warnings {
			ev.Warnings = append(ev.Warnings, core.Warning{
				Message: sanitizeSecrets(warning.Message, secrets...),
				During:  sanitizeSecrets(warning.During, secrets...),
				Item:    sanitizeSecrets(warning.Item, secrets...),
				Source:  sanitizeSecrets(warning.Source, secrets...),
			})
		}
	}
	h.recordRunEventLog(run, ev)
	h.cfg.EventBus.Publish(ev)
}

func (h *Hub) recordRunEventLog(run *activeRun, ev core.Event) {
	if run == nil {
		return
	}
	parts := make([]string, 0, 3)
	if ev.Type != "" {
		parts = append(parts, string(ev.Type))
	}
	if msg := strings.TrimSpace(ev.Message); msg != "" {
		parts = append(parts, msg)
	}
	if errText := strings.TrimSpace(ev.Error); errText != "" {
		parts = append(parts, errText)
	}
	for _, warning := range ev.Warnings {
		if msg := strings.TrimSpace(warning.Message); msg != "" {
			parts = append(parts, msg)
		}
	}
	if len(parts) == 0 {
		return
	}
	run.logMu.Lock()
	run.eventLog = append(run.eventLog, strings.Join(parts, ": "))
	run.logMu.Unlock()
}

func (h *Hub) handleRunResult(conn *connection, payload agentproto.RunResultPayload) {
	h.mu.Lock()
	run := h.runs[strings.TrimSpace(payload.RunID)]
	if run == nil || run.conn != conn {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()

	status, ok := parseTerminalStatus(payload.Status)
	outcome := RunOutcome{
		Status:     status,
		SnapshotID: strings.TrimSpace(payload.SnapshotID),
		Summary:    append(json.RawMessage(nil), payload.Summary...),
		Output:     payload.Output,
		ErrorMsg:   payload.Error,
	}
	exitCode := payload.ExitCode
	outcome.ExitCode = &exitCode
	if !ok {
		outcome.Status = store.RunStatusFailed
		outcome.ErrorMsg = "agent reported invalid run status"
	}
	h.completeRun(run, outcome)
}

func parseTerminalStatus(raw string) (store.RunStatus, bool) {
	status := store.RunStatus(strings.TrimSpace(raw))
	switch status {
	case store.RunStatusCompleted, store.RunStatusCompletedWithWarnings,
		store.RunStatusFailed, store.RunStatusCanceled, store.RunStatusInterrupted:
		return status, true
	default:
		return store.RunStatusFailed, false
	}
}

func (h *Hub) publishTerminal(run *activeRun, outcome RunOutcome) {
	ev := core.Event{
		RunID:      run.runID,
		Operation:  core.Operation(run.operation),
		SnapshotID: outcome.SnapshotID,
		Error:      outcome.ErrorMsg,
	}
	if outcome.ExitCode != nil {
		ev.ExitCode = *outcome.ExitCode
	}
	if outcome.Status == store.RunStatusCompleted || outcome.Status == store.RunStatusCompletedWithWarnings {
		ev.Type = core.EventRunCompleted
		if outcome.Status == store.RunStatusCompletedWithWarnings {
			ev.Status = core.StatusCompletedWithWarnings
			ev.Message = "completed with warnings"
		} else {
			ev.Status = core.StatusCompleted
			ev.Message = "completed"
		}
		if summary := parseSummaryDocument(outcome.Summary); summary != nil {
			ev.Summary = summary
		}
	} else {
		ev.Type = core.EventRunFailed
		ev.Status = core.StatusFailed
		if strings.TrimSpace(outcome.ErrorMsg) != "" {
			ev.Message = outcome.ErrorMsg
		} else {
			ev.Message = string(outcome.Status)
		}
	}
	h.cfg.EventBus.Publish(ev)
}

func parseSummaryDocument(raw json.RawMessage) *core.BackupSummary {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var wrapped struct {
		Restic *core.BackupSummary `json:"restic"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Restic != nil {
		return wrapped.Restic
	}
	var direct core.BackupSummary
	if err := json.Unmarshal(raw, &direct); err == nil {
		if direct != (core.BackupSummary{}) {
			return &direct
		}
	}
	return nil
}

func coreSummaryFromProto(summary *agentproto.BackupSummary) *core.BackupSummary {
	if summary == nil {
		return nil
	}
	return &core.BackupSummary{
		FilesNew:            summary.FilesNew,
		FilesChanged:        summary.FilesChanged,
		FilesUnmodified:     summary.FilesUnmodified,
		DirsNew:             summary.DirsNew,
		DirsChanged:         summary.DirsChanged,
		DirsUnmodified:      summary.DirsUnmodified,
		DataBlobs:           summary.DataBlobs,
		TreeBlobs:           summary.TreeBlobs,
		DataAdded:           summary.DataAdded,
		DataAddedPacked:     summary.DataAddedPacked,
		TotalFilesProcessed: summary.TotalFilesProcessed,
		TotalBytesProcessed: summary.TotalBytesProcessed,
		TotalDuration:       summary.TotalDuration,
		BackupStart:         summary.BackupStart,
		BackupEnd:           summary.BackupEnd,
		SnapshotID:          summary.SnapshotID,
		DryRun:              summary.DryRun,
	}
}

// CancelRun asks the owning Agent connection to cancel an in-flight run. A run
// that is still starting (for example waiting for the repository lock) records
// a pending cancel so it is aborted before dispatch instead of silently
// dropping the request.
func (h *Hub) CancelRun(ctx context.Context, runID, reason string) error {
	if h == nil {
		return ErrRunNotActive
	}
	runID = strings.TrimSpace(runID)
	if strings.TrimSpace(reason) == "" {
		reason = "canceled by operator"
	}
	h.mu.Lock()
	run := h.runs[runID]
	if run == nil {
		if _, starting := h.starting[runID]; starting {
			h.starting[runID] = reason
			h.mu.Unlock()
			return nil
		}
		h.mu.Unlock()
		return ErrRunNotActive
	}
	h.mu.Unlock()
	frame, err := agentproto.NewFrame(agentproto.FrameRunCancel, agentproto.RunCancelPayload{
		RunID:  run.runID,
		Reason: reason,
	})
	if err != nil {
		return err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if err := run.conn.writeFrame(run.conn.ctx, frame); err != nil {
		return fmt.Errorf("agenthub: send run.cancel: %w", err)
	}
	return nil
}

// DisconnectAgent closes the active WebSocket connection of an agent (for
// example after its token is revoked) and synchronously runs disconnect
// cleanup for all runs owned by that connection.
func (h *Hub) DisconnectAgent(agentID, reason string) {
	if h == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if strings.TrimSpace(reason) == "" {
		reason = "agent disconnected"
	}
	h.mu.Lock()
	if h.disconnecting == nil {
		h.disconnecting = make(map[string]struct{})
	}
	// Block concurrent registrations for the duration of the disconnect and
	// clear any cached live metadata.
	h.disconnecting[agentID] = struct{}{}
	delete(h.metadata, agentID)
	h.mu.Unlock()

	for {
		h.mu.Lock()
		conn := h.conns[agentID]
		if conn == nil {
			h.mu.Unlock()
			break
		}
		h.mu.Unlock()
		conn.shutdown(reason)
		conn.cleanup(reason)
	}
	if h.cfg.Ephemeral != nil {
		h.cfg.Ephemeral.RevokeByAgent(agentID)
	}
	h.mu.Lock()
	delete(h.disconnecting, agentID)
	h.mu.Unlock()
}

// Close closes all active Agent connections and interrupts their in-flight
// runs. It is safe to call more than once.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	conns := make([]*connection, 0, len(h.conns))
	for _, conn := range h.conns {
		conns = append(conns, conn)
	}
	h.mu.Unlock()
	for _, conn := range conns {
		conn.cleanup("server shutting down")
	}
}

// runPersistFailureMessage builds a secret-free error description for a failed
// terminal run/log persistence transaction.
func runPersistFailureMessage(err error, secrets ...string) string {
	message := "run log persistence failed"
	if err != nil {
		if detail := strings.TrimSpace(sanitizeSecrets(err.Error(), secrets...)); detail != "" {
			message += ": " + detail
		}
	}
	return message
}

func sanitizeSecrets(text string, secrets ...string) string {
	return redact.Secrets(text, secrets...)
}

func parseBearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="drey"`)
	writeAuthError(w, http.StatusUnauthorized, "invalid or missing agent token")
}

func writeAuthError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    http.StatusText(status),
			"message": message,
		},
	})
}
