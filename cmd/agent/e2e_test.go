package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
)

func TestMain(m *testing.M) {
	if os.Getenv("DREY_TEST_FAKE_RESTIC") == "1" {
		os.Exit(fakeResticMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func emitFakeRestic(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintln(os.Stdout, string(data))
}

// fakeResticMain emulates the subset of `restic backup --json` exercised by
// the agent end-to-end test. Scenario selection uses the repository path so a
// single test process can drive warnings (exit 3), slow/cancel, fail and
// success runs.
func fakeResticMain(args []string) int {
	if os.Getenv("DREY_AGENT_TOKEN") != "" || os.Getenv("DREY_AGENT_TOKEN_FILE") != "" {
		fmt.Fprintln(os.Stderr, "fake restic: agent credentials leaked into child environment")
		return 90
	}
	if len(args) == 0 || args[0] != "backup" {
		fmt.Fprintln(os.Stderr, "fake restic: unsupported command")
		return 2
	}
	repo := os.Getenv("RESTIC_REPOSITORY")
	password := os.Getenv("RESTIC_PASSWORD")
	switch {
	case strings.Contains(repo, "/warnings/"):
		emitFakeRestic(map[string]any{
			"message_type":  "status",
			"percent_done":  0.5,
			"total_files":   2,
			"files_done":    1,
			"current_files": []string{"/data/a"},
		})
		emitFakeRestic(map[string]any{
			"message_type":          "summary",
			"snapshot_id":           "snap-warn",
			"files_new":             2,
			"total_files_processed": 2,
		})
		emitFakeRestic(map[string]any{
			"message_type": "error",
			"error": map[string]any{
				"message": fmt.Sprintf("cannot read %s password=%s token=drey_ep_fake_ephemeral", repo, password),
			},
			"during": "archival",
			"item":   "/data/secret",
		})
		return 3
	case strings.Contains(repo, "/slow/"):
		emitFakeRestic(map[string]any{
			"message_type": "status",
			"percent_done": 0.1,
			"total_files":  10,
			"files_done":   1,
		})
		time.Sleep(30 * time.Second)
		return 0
	case strings.Contains(repo, "/fail/"):
		fmt.Fprintf(os.Stderr, "failed to open %s password=%s token=drey_ep_fake_fail\n", repo, password)
		return 1
	default:
		emitFakeRestic(map[string]any{
			"message_type": "status",
			"percent_done": 1.0,
			"total_files":  1,
			"files_done":   1,
		})
		emitFakeRestic(map[string]any{
			"message_type": "summary",
			"snapshot_id":  "snap-ok",
			"files_new":    1,
		})
		return 0
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type observed struct {
	hellos  []agentproto.HelloPayload
	pings   []string
	pongs   []string
	events  map[string][]agentproto.RunEventPayload
	results map[string]agentproto.RunResultPayload
}

func newObserved() *observed {
	return &observed{
		events:  make(map[string][]agentproto.RunEventPayload),
		results: make(map[string]agentproto.RunResultPayload),
	}
}

type scenarioResult struct {
	obs *observed
	err error
}

func hubWriteFrame(ctx context.Context, ws *websocket.Conn, typ agentproto.FrameType, payload any, timeout time.Duration) error {
	frame, err := agentproto.NewFrame(typ, payload)
	if err != nil {
		return err
	}
	data, err := agentproto.Encode(frame)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ws.Write(wctx, websocket.MessageText, data)
}

func hubReadFrame(ctx context.Context, ws *websocket.Conn, timeout time.Duration) (*agentproto.Frame, error) {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	msgType, data, err := ws.Read(rctx)
	if err != nil {
		return nil, err
	}
	if msgType != websocket.MessageText {
		return nil, errors.New("unexpected websocket message type")
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("decode frame: %w", err)
	}
	return frame, nil
}

func hubHandleInbound(ctx context.Context, ws *websocket.Conn, frame *agentproto.Frame, obs *observed) error {
	switch frame.Type {
	case agentproto.FramePing:
		payload, err := agentproto.DecodePayload[agentproto.PingPayload](frame)
		if err != nil {
			return err
		}
		obs.pings = append(obs.pings, payload.Nonce)
		return hubWriteFrame(ctx, ws, agentproto.FramePong, agentproto.PongPayload{Nonce: payload.Nonce}, 2*time.Second)
	case agentproto.FramePong:
		payload, err := agentproto.DecodePayload[agentproto.PongPayload](frame)
		if err != nil {
			return err
		}
		obs.pongs = append(obs.pongs, payload.Nonce)
		return nil
	case agentproto.FrameRunEvent:
		payload, err := agentproto.DecodePayload[agentproto.RunEventPayload](frame)
		if err != nil {
			return err
		}
		obs.events[payload.RunID] = append(obs.events[payload.RunID], payload)
		return nil
	case agentproto.FrameRunResult:
		payload, err := agentproto.DecodePayload[agentproto.RunResultPayload](frame)
		if err != nil {
			return err
		}
		obs.results[payload.RunID] = payload
		return nil
	default:
		return nil
	}
}

func hubWaitForPong(ctx context.Context, ws *websocket.Conn, obs *observed, nonce string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		for _, got := range obs.pongs {
			if got == nonce {
				return nil
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for pong %q", nonce)
		}
		frame, err := hubReadFrame(ctx, ws, remaining)
		if err != nil {
			return fmt.Errorf("wait pong: %w", err)
		}
		if err := hubHandleInbound(ctx, ws, frame, obs); err != nil {
			return fmt.Errorf("handle frame while waiting for pong: %w", err)
		}
	}
}

func hubWaitForClientPing(ctx context.Context, ws *websocket.Conn, obs *observed, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if len(obs.pings) > 0 {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("timed out waiting for client ping")
		}
		frame, err := hubReadFrame(ctx, ws, remaining)
		if err != nil {
			return fmt.Errorf("wait client ping: %w", err)
		}
		if err := hubHandleInbound(ctx, ws, frame, obs); err != nil {
			return fmt.Errorf("handle frame while waiting for client ping: %w", err)
		}
	}
}

func eventSeen(obs *observed, runID, eventType string) bool {
	for _, ev := range obs.events[runID] {
		if ev.Type == eventType {
			return true
		}
	}
	return false
}

func hubWaitForEvent(ctx context.Context, ws *websocket.Conn, obs *observed, runID, eventType string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if eventSeen(obs, runID, eventType) {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for event %s/%s", runID, eventType)
		}
		frame, err := hubReadFrame(ctx, ws, remaining)
		if err != nil {
			return fmt.Errorf("wait event %s/%s: %w", runID, eventType, err)
		}
		if err := hubHandleInbound(ctx, ws, frame, obs); err != nil {
			return fmt.Errorf("handle frame while waiting for event: %w", err)
		}
	}
}

func hubWaitForResult(ctx context.Context, ws *websocket.Conn, obs *observed, runID string, timeout time.Duration) (agentproto.RunResultPayload, error) {
	deadline := time.Now().Add(timeout)
	for {
		if res, ok := obs.results[runID]; ok {
			return res, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return agentproto.RunResultPayload{}, fmt.Errorf("timed out waiting for result %s", runID)
		}
		frame, err := hubReadFrame(ctx, ws, remaining)
		if err != nil {
			return agentproto.RunResultPayload{}, fmt.Errorf("wait result %s: %w", runID, err)
		}
		if err := hubHandleInbound(ctx, ws, frame, obs); err != nil {
			return agentproto.RunResultPayload{}, fmt.Errorf("handle frame while waiting for result: %w", err)
		}
		if res, ok := obs.results[runID]; ok {
			return res, nil
		}
	}
}

func runE2EScenario(ws *websocket.Conn, obs *observed) error {
	ctx := context.Background()

	frame, err := hubReadFrame(ctx, ws, 3*time.Second)
	if err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if frame.Type != agentproto.FrameHello {
		return fmt.Errorf("first frame type = %q, want hello", frame.Type)
	}
	hello, err := agentproto.DecodePayload[agentproto.HelloPayload](frame)
	if err != nil {
		return fmt.Errorf("decode hello: %w", err)
	}
	obs.hellos = append(obs.hellos, hello)
	if hello.Hostname == "" || hello.OS == "" || hello.Arch == "" || hello.Version == "" {
		return fmt.Errorf("incomplete hello payload: %+v", hello)
	}
	capable := false
	for _, capName := range hello.Capabilities {
		if capName == "restic.backup" {
			capable = true
		}
	}
	if !capable {
		return fmt.Errorf("hello missing restic.backup capability: %v", hello.Capabilities)
	}

	if err := hubWriteFrame(ctx, ws, agentproto.FrameHelloAck, agentproto.HelloAckPayload{
		AgentID:              "agent-e2e",
		AgentName:            "e2e-agent",
		HeartbeatIntervalSec: 1,
		ServerVersion:        "test-server",
	}, 2*time.Second); err != nil {
		return fmt.Errorf("send hello_ack: %w", err)
	}

	// Server-initiated ping must receive a pong from the agent.
	if err := hubWriteFrame(ctx, ws, agentproto.FramePing, agentproto.PingPayload{Nonce: "hub-nonce-1"}, 2*time.Second); err != nil {
		return fmt.Errorf("send hub ping: %w", err)
	}
	if err := hubWaitForPong(ctx, ws, obs, "hub-nonce-1", 2*time.Second); err != nil {
		return err
	}
	// The agent must also send periodic pings; reply with pong.
	if err := hubWaitForClientPing(ctx, ws, obs, 3*time.Second); err != nil {
		return err
	}

	// Warnings run: restic exits 3 -> completed_with_warnings.
	if err := hubWriteFrame(ctx, ws, agentproto.FrameRunDispatch, agentproto.RunDispatchPayload{
		RunID:          "run-warn",
		Operation:      "backup",
		RepoURL:        "/rest/warnings/",
		RepoAuth:       &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_token_warnings"},
		ResticPassword: "restic_pw_warnings",
		Sources:        []string{"/data"},
		Excludes:       []string{"*.tmp"},
		Tags:           []string{"e2e"},
	}, 2*time.Second); err != nil {
		return fmt.Errorf("dispatch warnings run: %w", err)
	}
	res, err := hubWaitForResult(ctx, ws, obs, "run-warn", 5*time.Second)
	if err != nil {
		return err
	}
	if res.Status != "completed_with_warnings" || res.ExitCode != 3 || res.SnapshotID != "snap-warn" {
		return fmt.Errorf("warnings result = %+v", res)
	}
	if res.Output == "" || !strings.Contains(res.Output, "***") {
		return fmt.Errorf("warnings result missing sanitized output: %+v", res)
	}

	// Slow run canceled while active.
	if err := hubWriteFrame(ctx, ws, agentproto.FrameRunDispatch, agentproto.RunDispatchPayload{
		RunID:          "run-cancel",
		Operation:      "backup",
		RepoURL:        "/rest/slow/",
		RepoAuth:       &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_token_cancel"},
		ResticPassword: "restic_pw_cancel",
		Sources:        []string{"/data"},
	}, 2*time.Second); err != nil {
		return fmt.Errorf("dispatch slow run: %w", err)
	}
	if err := hubWaitForEvent(ctx, ws, obs, "run-cancel", "run.progress", 5*time.Second); err != nil {
		return err
	}
	if err := hubWriteFrame(ctx, ws, agentproto.FrameRunCancel, agentproto.RunCancelPayload{
		RunID:  "run-cancel",
		Reason: "operator cancel",
	}, 2*time.Second); err != nil {
		return fmt.Errorf("send run.cancel: %w", err)
	}
	res, err = hubWaitForResult(ctx, ws, obs, "run-cancel", 5*time.Second)
	if err != nil {
		return err
	}
	if res.Status != "canceled" {
		return fmt.Errorf("canceled result = %+v", res)
	}

	// Failing run whose stderr embeds credentials; result error must be sanitized.
	if err := hubWriteFrame(ctx, ws, agentproto.FrameRunDispatch, agentproto.RunDispatchPayload{
		RunID:          "run-fail",
		Operation:      "backup",
		RepoURL:        "/rest/fail/",
		RepoAuth:       &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_token_fail"},
		ResticPassword: "restic_pw_fail",
		Sources:        []string{"/data"},
	}, 2*time.Second); err != nil {
		return fmt.Errorf("dispatch fail run: %w", err)
	}
	res, err = hubWaitForResult(ctx, ws, obs, "run-fail", 5*time.Second)
	if err != nil {
		return err
	}
	if res.Status != "failed" || res.ExitCode != 1 || res.Error == "" {
		return fmt.Errorf("fail result = %+v", res)
	}
	if res.Output == "" {
		return fmt.Errorf("fail result missing output: %+v", res)
	}

	// Successful run.
	if err := hubWriteFrame(ctx, ws, agentproto.FrameRunDispatch, agentproto.RunDispatchPayload{
		RunID:          "run-ok",
		BackupID:       "backup-ok-id",
		BackupName:     "backup-ok-name",
		Operation:      "backup",
		RepoURL:        "/rest/success/",
		RepoAuth:       &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_token_ok"},
		ResticPassword: "restic_pw_ok",
		Sources:        []string{"/data"},
	}, 2*time.Second); err != nil {
		return fmt.Errorf("dispatch success run: %w", err)
	}
	res, err = hubWaitForResult(ctx, ws, obs, "run-ok", 5*time.Second)
	if err != nil {
		return err
	}
	if res.Status != "completed" || res.ExitCode != 0 || res.SnapshotID != "snap-ok" {
		return fmt.Errorf("success result = %+v", res)
	}
	if res.Output == "" {
		return fmt.Errorf("success result missing output: %+v", res)
	}

	return nil
}

func TestAgentEndToEndProtocolRunsCancelExit3AndSanitization(t *testing.T) {
	t.Setenv("DREY_TEST_FAKE_RESTIC", "1")
	token := "drey_ag_e2e_super_secret_token"
	// Simulate the daemon inheriting DREY_AGENT_TOKEN / DREY_AGENT_TOKEN_FILE
	// from its environment; restic children must never see either value.
	t.Setenv("DREY_AGENT_TOKEN", token)
	t.Setenv("DREY_AGENT_TOKEN_FILE", filepath.Join(t.TempDir(), "agent-token"))
	forbidden := []string{
		token, "drey_ag_", "drey_ep_",
		"restic_pw_warnings", "drey_ep_token_warnings",
		"restic_pw_cancel", "drey_ep_token_cancel",
		"restic_pw_fail", "drey_ep_token_fail",
		"restic_pw_ok", "drey_ep_token_ok",
		"drey_ep_fake_ephemeral", "drey_ep_fake_fail",
		"drey:",
	}

	resultCh := make(chan scenarioResult, 1)
	var accepted atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accepted.Add(1) != 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		obs := newObserved()
		var scenErr error
		defer func() { resultCh <- scenarioResult{obs: obs, err: scenErr} }()
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			scenErr = errors.New("unexpected Authorization header")
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			CompressionMode:    websocket.CompressionDisabled,
		})
		if err != nil {
			scenErr = fmt.Errorf("websocket.Accept: %w", err)
			return
		}
		defer ws.CloseNow()
		scenErr = runE2EScenario(ws, obs)
	})
	server := httptest.NewServer(handler)
	defer server.Close()

	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse(server.URL): %v", err)
	}
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, nil))
	cfg := config{
		ServerURL:  serverURL,
		Token:      token,
		ResticPath: os.Args[0],
	}
	client := newAgentClient(cfg, logger, defaultAgentOptions())
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- client.run(ctx) }()

	var sr scenarioResult
	select {
	case sr = <-resultCh:
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("timed out waiting for fake hub scenario")
	}
	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("agent run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent run() did not stop after cancel")
	}
	if sr.err != nil {
		t.Fatalf("fake hub scenario failed: %v", sr.err)
	}
	obs := sr.obs

	if len(obs.hellos) != 1 {
		t.Fatalf("hello frames = %d, want 1", len(obs.hellos))
	}
	if len(obs.pings) == 0 {
		t.Fatal("agent did not send periodic ping")
	}
	foundPong := false
	for _, nonce := range obs.pongs {
		if nonce == "hub-nonce-1" {
			foundPong = true
		}
	}
	if !foundPong {
		t.Fatalf("agent did not answer hub ping with pong: %v", obs.pongs)
	}

	requiredWarnEvents := []string{"run.started", "run.progress", "run.summary", "run.warning"}
	for _, typ := range requiredWarnEvents {
		if !eventSeen(obs, "run-warn", typ) {
			t.Fatalf("missing event %s for warnings run; got %+v", typ, obs.events["run-warn"])
		}
	}
	// Terminal state must come only from run.result, never run.event.
	for runID := range obs.events {
		for _, terminal := range []string{"run.completed", "run.failed", "run.canceled", "run.interrupted"} {
			if eventSeen(obs, runID, terminal) {
				t.Fatalf("agent forwarded terminal event %q for %s; events=%+v", terminal, runID, obs.events[runID])
			}
		}
	}
	if res := obs.results["run-cancel"]; res.Status != "canceled" {
		t.Fatalf("cancel result = %+v", res)
	}
	if res := obs.results["run-fail"]; res.Status != "failed" || res.Error == "" {
		t.Fatalf("fail result = %+v", res)
	}

	// Every event and result payload sent by the agent must be sanitized.
	var allPayloads []string
	for _, events := range obs.events {
		for _, ev := range events {
			data, err := json.Marshal(ev)
			if err != nil {
				t.Fatalf("marshal event: %v", err)
			}
			allPayloads = append(allPayloads, string(data))
		}
	}
	for _, res := range obs.results {
		data, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		allPayloads = append(allPayloads, string(data))
	}
	combined := strings.Join(allPayloads, "\n")
	if !strings.Contains(combined, "***") {
		t.Fatal("expected redaction markers in sanitized event/result payloads")
	}
	for _, needle := range forbidden {
		if strings.Contains(combined, needle) {
			t.Fatalf("agent payload leaked %q:\n%s", needle, combined)
		}
	}

	logs := logBuf.String()
	for _, needle := range forbidden {
		if strings.Contains(logs, needle) {
			t.Fatalf("agent logs leaked %q:\n%s", needle, logs)
		}
	}
	for _, want := range []string{
		`msg="agent connected"`,
		`msg="agent disconnected"`,
		`msg="agent run started"`,
		`msg="agent run finished"`,
		`backup_name=backup-ok-name`,
		`backup_id=backup-ok-id`,
		`run_id=run-ok`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("agent INFO lifecycle log missing %q:\n%s", want, logs)
		}
	}
}

func TestAgentRetriesAfterAuthFailureWithoutLeakingToken(t *testing.T) {
	token := "drey_ag_retry_secret_token"
	var attempts atomic.Int32
	connected := make(chan struct{}, 1)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			CompressionMode:    websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		frame, err := hubReadFrame(context.Background(), ws, 2*time.Second)
		if err != nil || frame.Type != agentproto.FrameHello {
			return
		}
		if _, err := agentproto.DecodePayload[agentproto.HelloPayload](frame); err != nil {
			return
		}
		if err := hubWriteFrame(context.Background(), ws, agentproto.FrameHelloAck, agentproto.HelloAckPayload{
			AgentID:              "agent-retry",
			AgentName:            "retry-agent",
			HeartbeatIntervalSec: 30,
			ServerVersion:        "test-server",
		}, 2*time.Second); err != nil {
			return
		}
		select {
		case connected <- struct{}{}:
		default:
		}
		for {
			if _, err := hubReadFrame(context.Background(), ws, 10*time.Second); err != nil {
				return
			}
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	opts := defaultAgentOptions()
	opts.DialTimeout = 2 * time.Second
	opts.HelloTimeout = 2 * time.Second
	opts.WriteTimeout = time.Second
	opts.GracefulTimeout = time.Second
	opts.CloseTimeout = time.Second
	opts.BackoffBase = 10 * time.Millisecond
	opts.BackoffCap = 20 * time.Millisecond
	opts.AuthBackoffBase = 10 * time.Millisecond
	opts.AuthBackoffCap = 20 * time.Millisecond
	opts.RandFloat64 = func() float64 { return 0 }

	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, nil))
	client := newAgentClient(config{
		ServerURL:  serverURL,
		Token:      token,
		ResticPath: "restic",
	}, logger, opts)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- client.run(ctx) }()

	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("agent did not reconnect after 401")
	}
	if attempts.Load() < 2 {
		t.Fatalf("attempts = %d, want at least 2", attempts.Load())
	}
	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run() did not stop after cancel")
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "authentication failed") {
		t.Fatalf("logs missing authentication failure message: %s", logs)
	}
	for _, needle := range []string{token, "drey_ag_"} {
		if strings.Contains(logs, needle) {
			t.Fatalf("logs leaked %q: %s", needle, logs)
		}
	}
}

func TestAgentGracefulShutdownCancelsActiveRun(t *testing.T) {
	t.Setenv("DREY_TEST_FAKE_RESTIC", "1")
	token := "drey_ag_shutdown_secret_token"
	progressSeen := make(chan struct{}, 1)
	resultCh := make(chan agentproto.RunResultPayload, 1)
	var accepted atomic.Int32

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accepted.Add(1) != 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			CompressionMode:    websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := context.Background()
		frame, err := hubReadFrame(ctx, ws, 2*time.Second)
		if err != nil || frame.Type != agentproto.FrameHello {
			return
		}
		if err := hubWriteFrame(ctx, ws, agentproto.FrameHelloAck, agentproto.HelloAckPayload{
			AgentID:              "agent-shutdown",
			AgentName:            "shutdown-agent",
			HeartbeatIntervalSec: 30,
			ServerVersion:        "test-server",
		}, 2*time.Second); err != nil {
			return
		}
		if err := hubWriteFrame(ctx, ws, agentproto.FrameRunDispatch, agentproto.RunDispatchPayload{
			RunID:          "run-shutdown",
			Operation:      "backup",
			RepoURL:        "/rest/slow/",
			RepoAuth:       &agentproto.RepoAuth{Username: "drey", Token: "drey_ep_token_shutdown"},
			ResticPassword: "restic_pw_shutdown",
			Sources:        []string{"/data"},
		}, 2*time.Second); err != nil {
			return
		}
		obs := newObserved()
		progressSignaled := false
		resultSent := false
		for {
			frame, err := hubReadFrame(ctx, ws, 10*time.Second)
			if err != nil {
				return
			}
			if err := hubHandleInbound(ctx, ws, frame, obs); err != nil {
				return
			}
			if !progressSignaled && eventSeen(obs, "run-shutdown", "run.progress") {
				progressSignaled = true
				select {
				case progressSeen <- struct{}{}:
				default:
				}
			}
			if !resultSent {
				if res, ok := obs.results["run-shutdown"]; ok {
					resultSent = true
					resultCh <- res
				}
			}
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := newAgentClient(config{
		ServerURL:  serverURL,
		Token:      token,
		ResticPath: os.Args[0],
	}, slog.New(slog.NewTextHandler(&lockedBuffer{}, nil)), defaultAgentOptions())
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- client.run(ctx) }()

	select {
	case <-progressSeen:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for slow run progress")
	}
	start := time.Now()
	cancel()

	select {
	case res := <-resultCh:
		if res.Status != "canceled" {
			t.Fatalf("shutdown result = %+v, want canceled", res)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for canceled run.result during shutdown")
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("agent did not shutdown gracefully")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("graceful shutdown took %v, want under 3s", elapsed)
	}
}

func TestAgentRapidPostHandshakeDropsStillBackOff(t *testing.T) {
	token := "drey_ag_drop_secret_token"
	var accepted atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accepted.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			CompressionMode:    websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		frame, err := hubReadFrame(context.Background(), ws, 2*time.Second)
		if err != nil || frame.Type != agentproto.FrameHello {
			return
		}
		if _, err := agentproto.DecodePayload[agentproto.HelloPayload](frame); err != nil {
			return
		}
		_ = hubWriteFrame(context.Background(), ws, agentproto.FrameHelloAck, agentproto.HelloAckPayload{
			AgentID:              "agent-drop",
			AgentName:            "drop-agent",
			HeartbeatIntervalSec: 30,
			ServerVersion:        "test-server",
		}, 2*time.Second)
		// Drop immediately after handshake without waiting for a healthy period.
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	opts := defaultAgentOptions()
	opts.DialTimeout = time.Second
	opts.HelloTimeout = time.Second
	opts.WriteTimeout = 500 * time.Millisecond
	opts.GracefulTimeout = 500 * time.Millisecond
	opts.CloseTimeout = 500 * time.Millisecond
	opts.BackoffBase = 10 * time.Millisecond
	opts.BackoffCap = 40 * time.Millisecond
	opts.BackoffResetAfter = time.Hour
	opts.RandFloat64 = func() float64 { return 0 }

	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client := newAgentClient(config{
		ServerURL:  serverURL,
		Token:      token,
		ResticPath: "restic",
	}, logger, opts)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- client.run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for accepted.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if accepted.Load() < 3 {
		cancel()
		t.Fatalf("accepted connections = %d, want at least 3", accepted.Load())
	}
	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run() did not stop after cancel")
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "retry_in=8ms") || !strings.Contains(logs, "retry_in=16ms") {
		t.Fatalf("rapid post-handshake drops did not increase backoff:\n%s", logs)
	}
	if !strings.Contains(logs, `msg="agent reconnect backoff"`) || !strings.Contains(logs, `msg="agent disconnected"`) {
		t.Fatalf("reconnect lifecycle logs missing:\n%s", logs)
	}
	for _, needle := range []string{token, "drey_ag_"} {
		if strings.Contains(logs, needle) {
			t.Fatalf("logs leaked %q: %s", needle, logs)
		}
	}
}
