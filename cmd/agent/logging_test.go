package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/logging"
)

func TestAgentTraceLogsWSPingPongWithoutSecrets(t *testing.T) {
	const token = "drey_ag_agent_trace_heartbeat_secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		// Read hello.
		_, _, err = ws.Read(r.Context())
		if err != nil {
			return
		}
		ack, _ := agentproto.NewFrame(agentproto.FrameHelloAck, agentproto.HelloAckPayload{
			AgentID: "a1", AgentName: "edge", HeartbeatIntervalSec: 60, ServerVersion: "0.1.2",
		})
		ackBytes, _ := agentproto.Encode(ack)
		_ = ws.Write(r.Context(), websocket.MessageText, ackBytes)
		// Send ping and expect pong.
		ping, _ := agentproto.NewFrame(agentproto.FramePing, agentproto.PingPayload{Nonce: "srv-nonce-1"})
		pingBytes, _ := agentproto.Encode(ping)
		_ = ws.Write(r.Context(), websocket.MessageText, pingBytes)
		_, _, _ = ws.Read(r.Context())
		time.Sleep(100 * time.Millisecond)
		_ = ws.Close(websocket.StatusNormalClosure, "bye")
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	logger := logging.NewLogger(logs, logging.LevelTrace, logging.FormatJSON)
	opts := defaultAgentOptions()
	opts.DialTimeout = 2 * time.Second
	opts.HelloTimeout = 2 * time.Second
	opts.WriteTimeout = 2 * time.Second
	opts.GracefulTimeout = time.Second
	opts.CloseTimeout = time.Second
	client := newAgentClient(config{
		ServerURL:  u,
		Token:      token,
		ResticPath: "restic",
		LogLevel:   logging.LevelTrace,
		LogFormat:  logging.FormatJSON,
	}, logger, opts)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(logs.String(), `"msg":"agent ws pong sent"`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("agent run did not exit after cancel")
	}

	raw := logs.String()
	if strings.Contains(raw, token) {
		t.Fatalf("agent TRACE logs leaked token:\n%s", raw)
	}
	var sawPing, sawPong bool
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		if entry["level"] == "TRACE" && entry["msg"] == "agent ws ping received" {
			sawPing = true
		}
		if entry["level"] == "TRACE" && entry["msg"] == "agent ws pong sent" {
			sawPong = true
		}
	}
	if !sawPing || !sawPong {
		t.Fatalf("expected TRACE ping/pong logs (ping=%v pong=%v):\n%s", sawPing, sawPong, raw)
	}
}
