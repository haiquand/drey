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
	// Normal closure (CloseNormalClosure) emits INFO agent offline.
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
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

func TestHubAbnormalCloseAndProtocolErrorsLogWarn(t *testing.T) {
	t.Run("abrupt close (CloseNow)", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
		})
		conn := env.connectAgent(env.token)
		_ = conn.CloseNow()
		deadline := time.Now().Add(2 * time.Second)
		for env.hub.IsOnline(env.agent.ID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		entries := parseHubJSONLogs(t, logs.String())
		var sawWarn bool
		for _, e := range entries {
			if e["msg"] == "agent offline" {
				t.Fatalf("abrupt close must not log INFO agent offline:\n%s", logs.String())
			}
			if e["msg"] == "agent disconnected abnormally" && e["level"] == "WARN" {
				sawWarn = true
			}
		}
		if !sawWarn {
			t.Fatalf("expected WARN agent disconnected abnormally:\n%s", logs.String())
		}
	})

	t.Run("abnormal close status 1011", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
		})
		conn := env.connectAgent(env.token)
		_ = conn.Close(websocket.StatusInternalError, "crash")
		deadline := time.Now().Add(2 * time.Second)
		for env.hub.IsOnline(env.agent.ID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		entries := parseHubJSONLogs(t, logs.String())
		var sawWarn bool
		for _, e := range entries {
			if e["msg"] == "agent offline" {
				t.Fatalf("1011 close must not log INFO agent offline:\n%s", logs.String())
			}
			if e["msg"] == "agent disconnected abnormally" && e["level"] == "WARN" &&
				strings.Contains(e["reason"].(string), "abnormal close (1011)") {
				sawWarn = true
			}
		}
		if !sawWarn {
			t.Fatalf("expected WARN abnormal close (1011):\n%s", logs.String())
		}
	})

	t.Run("invalid frame decode error", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
		})
		conn := env.connectAgent(env.token)
		defer conn.CloseNow()
		_ = conn.Write(context.Background(), websocket.MessageText, []byte("{not-json"))
		deadline := time.Now().Add(2 * time.Second)
		for env.hub.IsOnline(env.agent.ID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		entries := parseHubJSONLogs(t, logs.String())
		var sawWarn bool
		for _, e := range entries {
			if e["msg"] == "agent offline" {
				t.Fatalf("invalid frame must not log INFO agent offline:\n%s", logs.String())
			}
			if e["msg"] == "agent disconnected abnormally" && e["level"] == "WARN" && e["reason"] == "invalid frame" {
				sawWarn = true
			}
		}
		if !sawWarn {
			t.Fatalf("expected WARN invalid frame:\n%s", logs.String())
		}
	})

	t.Run("non-text frame error", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelInfo, logging.FormatJSON)
		})
		conn := env.connectAgent(env.token)
		defer conn.CloseNow()
		_ = conn.Write(context.Background(), websocket.MessageBinary, []byte{1, 2, 3})
		deadline := time.Now().Add(2 * time.Second)
		for env.hub.IsOnline(env.agent.ID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		entries := parseHubJSONLogs(t, logs.String())
		var sawWarn bool
		for _, e := range entries {
			if e["msg"] == "agent offline" {
				t.Fatalf("binary frame must not log INFO agent offline:\n%s", logs.String())
			}
			if e["msg"] == "agent disconnected abnormally" && e["level"] == "WARN" && e["reason"] == "expected text frame" {
				sawWarn = true
			}
		}
		if !sawWarn {
			t.Fatalf("expected WARN expected text frame:\n%s", logs.String())
		}
	})
}

func TestHubConnectionReplacementAndHandshakeFailureLogs(t *testing.T) {
	t.Run("replaced connection logs DEBUG not INFO offline", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelDebug, logging.FormatJSON)
		})
		conn1 := env.connectAgent(env.token)
		defer conn1.CloseNow()
		conn2 := env.connectAgent(env.token)
		defer conn2.Close(websocket.StatusNormalClosure, "bye")

		deadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(logs.String(), `"msg":"agent connection replaced"`) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		entries := parseHubJSONLogs(t, logs.String())
		var sawReplacedDebug bool
		for _, e := range entries {
			msg, _ := e["msg"].(string)
			lvl, _ := e["level"].(string)
			if msg == "agent offline" || msg == "agent disconnected abnormally" {
				t.Fatalf("replacement must not log %q before conn2 closes:\n%s", msg, logs.String())
			}
			if msg == "agent connection replaced" && lvl == "DEBUG" {
				sawReplacedDebug = true
			}
		}
		if !sawReplacedDebug {
			t.Fatalf("expected DEBUG agent connection replaced:\n%s", logs.String())
		}
	})

	t.Run("handshake failure logs handshake event not offline", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = logging.NewLogger(logs, slog.LevelDebug, logging.FormatJSON)
		})
		conn := env.dial(env.token)
		_ = conn.Write(context.Background(), websocket.MessageText, []byte("{bad-hello"))
		deadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(logs.String(), `"msg":"agent handshake failed"`) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		_ = conn.CloseNow()

		entries := parseHubJSONLogs(t, logs.String())
		var sawHandshakeWarn bool
		for _, e := range entries {
			msg, _ := e["msg"].(string)
			lvl, _ := e["level"].(string)
			if msg == "agent offline" || msg == "agent disconnected abnormally" {
				t.Fatalf("handshake failure must not log %q:\n%s", msg, logs.String())
			}
			if msg == "agent handshake failed" && lvl == "WARN" {
				sawHandshakeWarn = true
			}
		}
		if !sawHandshakeWarn {
			t.Fatalf("expected WARN agent handshake failed:\n%s", logs.String())
		}
	})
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
