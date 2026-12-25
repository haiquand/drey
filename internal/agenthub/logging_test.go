package agenthub

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/logging"
)

type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func parseHubJSONLogs(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		out = append(out, entry)
	}
	return out
}

func TestHubLoggingLevelsAndRedaction(t *testing.T) {
	logs := &lockedLogBuffer{}
	env := newHubEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, logging.LevelTrace, logging.FormatJSON)
		cfg.HeartbeatInterval = 50 * time.Millisecond
		cfg.HeartbeatTimeout = 5 * time.Second
	})

	// 1. Unauthorized handshake emits WARN without leaking bad token.
	const badToken = "drey_ag_bad_handshake_secret_value"
	wsURL := "ws" + strings.TrimPrefix(env.server.URL, "http")
	_, resp, _ := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + badToken}},
	})
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token handshake resp = %v, want 401", resp)
	}

	// 2. Valid handshake emits INFO online, ping/pong emits TRACE, normal close emits INFO offline.
	conn := env.connectAgent(env.token)
	// Send ping and read pong.
	env.write(conn, agentproto.FramePing, agentproto.PingPayload{Nonce: "n-trace-1"})
	if pong := env.read(conn, 2*time.Second); pong.Type != agentproto.FramePong {
		t.Fatalf("expected pong, got %q", pong.Type)
	}
	// Close and force server cleanup via DisconnectAgent with normal reason.
	_ = conn.CloseNow()
	deadline := time.Now().Add(2 * time.Second)
	for env.hub.IsOnline(env.agent.ID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	raw := logs.String()
	for _, secret := range []string{badToken, env.token} {
		if strings.Contains(raw, secret) {
			t.Fatalf("agenthub TRACE logs leaked token %q:\n%s", secret, raw)
		}
	}
	entries := parseHubJSONLogs(t, raw)
	var sawAuthWarn, sawOnlineInfo, sawPingTrace, sawPongTrace, sawOfflineInfo bool
	for _, e := range entries {
		msg, _ := e["msg"].(string)
		lvl, _ := e["level"].(string)
		switch {
		case msg == "agent websocket authentication failed" && lvl == "WARN":
			sawAuthWarn = true
		case msg == "agent online" && lvl == "INFO":
			sawOnlineInfo = true
		case msg == "agent ws ping received" && lvl == "TRACE":
			sawPingTrace = true
		case msg == "agent ws pong sent" && lvl == "TRACE":
			sawPongTrace = true
		case msg == "agent offline" && lvl == "INFO":
			sawOfflineInfo = true
		}
	}
	if !sawAuthWarn || !sawOnlineInfo || !sawPingTrace || !sawPongTrace || !sawOfflineInfo {
		t.Fatalf("missing expected hub logs (auth=%v online=%v ping=%v pong=%v offline=%v):\n%s",
			sawAuthWarn, sawOnlineInfo, sawPingTrace, sawPongTrace, sawOfflineInfo, raw)
	}
}

func TestHubAbnormalDisconnectLogsWarn(t *testing.T) {
	logs := &lockedLogBuffer{}
	env := newHubEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelWarn, logging.FormatJSON)
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	env.hub.DisconnectAgent(env.agent.ID, "heartbeat timeout")

	raw := logs.String()
	entries := parseHubJSONLogs(t, raw)
	found := false
	for _, e := range entries {
		if e["msg"] == "agent disconnected abnormally" && e["level"] == "WARN" && e["reason"] == "heartbeat timeout" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected WARN abnormal disconnect log:\n%s", raw)
	}
}

func TestHubDebugSuppressesPingPong(t *testing.T) {
	logs := &lockedLogBuffer{}
	env := newHubEnv(t, func(cfg *Config) {
		cfg.Logger = logging.NewLogger(logs, slog.LevelDebug, logging.FormatJSON)
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	env.write(conn, agentproto.FramePing, agentproto.PingPayload{Nonce: "n-dbg-1"})
	_ = env.read(conn, 2*time.Second)

	raw := logs.String()
	if strings.Contains(raw, "agent ws ping received") || strings.Contains(raw, "agent ws pong sent") {
		t.Fatalf("DEBUG unexpectedly logged ping/pong heartbeat:\n%s", raw)
	}
}
