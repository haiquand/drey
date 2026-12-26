package agenthub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	raw := make([]byte, secret.KeySize)
	for i := range raw {
		raw[i] = byte(0x40 + i*3)
	}
	key, err := secret.NewKey(raw)
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	return storetest.OpenContext(t, t.Context(), store.WithSecretKey(key))
}

type hubEnv struct {
	t           *testing.T
	store       *store.Store
	hub         *Hub
	ephemeral   *restserver.EphemeralTokenStore
	locker      *core.RepoLocker
	events      *core.EventBus
	server      *httptest.Server
	agent       *store.Agent
	token       string
	repo        *store.Repository
	invalidated []string
}

func newHubEnv(t *testing.T, mutate ...func(*Config)) *hubEnv {
	t.Helper()
	st := testStore(t)
	repo, err := st.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name:     "hub-repo",
		Type:     store.RepoTypeLocal,
		Location: filepath.Join(t.TempDir(), "restic-repo"),
		Origin:   store.RepoOriginInit,
		Password: []byte("super-secret-repo-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	agent, token, err := st.CreateAgent(t.Context(), store.CreateAgentParams{Name: "edge-agent"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	if _, err := st.UpsertGrant(t.Context(), store.UpsertGrantParams{
		AgentID: agent.ID, RepoID: repo.ID, Permission: store.GrantPermissionAppendOnly,
	}); err != nil {
		t.Fatalf("UpsertGrant() error = %v", err)
	}
	env := &hubEnv{t: t, store: st, ephemeral: restserver.NewEphemeralTokenStore(), locker: core.NewRepoLocker(), events: core.NewEventBus(), agent: agent, token: token, repo: repo}
	cfg := Config{
		Store:         st,
		EventBus:      env.events,
		Ephemeral:     env.ephemeral,
		Locker:        env.locker,
		ServerVersion: "test-server",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		SnapshotInvalidator: func(repoID string) {
			env.invalidated = append(env.invalidated, repoID)
		},
	}
	for _, m := range mutate {
		m(&cfg)
	}
	hub, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	env.hub = hub
	env.server = httptest.NewServer(hub)
	t.Cleanup(func() {
		hub.Close()
		env.server.Close()
		env.events.Close()
	})
	return env
}

func (e *hubEnv) wsURL() string {
	return "ws" + strings.TrimPrefix(e.server.URL, "http") + "/api/v1/agents/ws"
}

func (e *hubEnv) dial(token string) *websocket.Conn {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, e.wsURL(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		e.t.Fatalf("websocket.Dial() error = %v status = %d", err, status)
	}
	return conn
}

func (e *hubEnv) connectAgent(token string) *websocket.Conn {
	e.t.Helper()
	conn := e.dial(token)
	e.write(conn, agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "edge-host", OS: "linux", Arch: "arm64", Version: "1.0.0",
		Capabilities: []string{"restic.backup"},
	})
	ack := e.read(conn, 2*time.Second)
	if ack.Type != agentproto.FrameHelloAck {
		e.t.Fatalf("frame type = %q, want hello_ack", ack.Type)
	}
	payload, err := agentproto.DecodePayload[agentproto.HelloAckPayload](ack)
	if err != nil {
		e.t.Fatalf("decode hello_ack: %v", err)
	}
	if payload.AgentID != e.agent.ID || payload.AgentName != e.agent.Name {
		e.t.Fatalf("hello_ack = %+v", payload)
	}
	if payload.HeartbeatIntervalSec <= 0 {
		e.t.Fatalf("heartbeat_interval_sec = %d, want positive", payload.HeartbeatIntervalSec)
	}
	// Wait until the hub marks the connection ready (after writeFrame(ack)) so
	// callers like DisconnectAgent do not race ahead of markReady().
	deadline := time.Now().Add(2 * time.Second)
	for {
		e.hub.mu.Lock()
		hubConn := e.hub.conns[e.agent.ID]
		ready := hubConn != nil && hubConn.online.Load()
		e.hub.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for agent %s to become ready on hub", e.agent.ID)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return conn
}

func (e *hubEnv) write(conn *websocket.Conn, typ agentproto.FrameType, payload any) {
	e.t.Helper()
	frame, err := agentproto.NewFrame(typ, payload)
	if err != nil {
		e.t.Fatalf("NewFrame(%s): %v", typ, err)
	}
	data, err := agentproto.Encode(frame)
	if err != nil {
		e.t.Fatalf("Encode(%s): %v", typ, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		e.t.Fatalf("Write(%s): %v", typ, err)
	}
}

func (e *hubEnv) read(conn *websocket.Conn, timeout time.Duration) *agentproto.Frame {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	msgType, data, err := conn.Read(ctx)
	if err != nil {
		e.t.Fatalf("Read(): %v", err)
	}
	if msgType != websocket.MessageText {
		e.t.Fatalf("message type = %v, want text", msgType)
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		e.t.Fatalf("Decode(): %v", err)
	}
	return frame
}

func (e *hubEnv) createRun(agentID string) *store.Run {
	e.t.Helper()
	run, err := e.store.CreateRun(context.Background(), store.CreateRunParams{
		RepoID:    e.repo.ID,
		AgentID:   agentID,
		Operation: string(core.OperationBackup),
	})
	if err != nil {
		e.t.Fatalf("CreateRun() error = %v", err)
	}
	return run
}

func (e *hubEnv) waitRunStatus(runID string, want store.RunStatus, timeout time.Duration) *store.Run {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		run, err := e.store.GetRun(context.Background(), runID)
		if err == nil && run.Status == want {
			return run
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, _ := e.store.GetRun(context.Background(), runID)
	e.t.Fatalf("run status = %v, want %v", run, want)
	return nil
}

func TestWSAuthRejectsMissingInvalidAndRevokedTokens(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	endpoint := env.server.URL + "/api/v1/agents/ws"

	for name, header := range map[string]string{
		"missing":      "",
		"invalid":      "Bearer drey_ag_not-a-real-token",
		"wrong-scheme": "Basic abc",
	} {
		req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s request error = %v", name, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", name, resp.StatusCode)
		}
	}

	if err := env.store.RevokeAgent(t.Context(), env.agent.ID); err != nil {
		t.Fatalf("RevokeAgent() error = %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
	req.Header.Set("Authorization", "Bearer "+env.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("revoked request error = %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked status = %d, want 401", resp.StatusCode)
	}
}

func TestFakeAgentLifecycleDispatchEventsResult(t *testing.T) {
	t.Parallel()
	var (
		activeRunID     atomic.Value
		statusOnInval   atomic.Value
		invalidatedRepo string
		invalMu         sync.Mutex
	)
	env := newHubEnv(t)
	env.hub.cfg.SnapshotInvalidator = func(repoID string) {
		invalMu.Lock()
		invalidatedRepo = repoID
		env.invalidated = append(env.invalidated, repoID)
		invalMu.Unlock()
		if id, ok := activeRunID.Load().(string); ok && id != "" {
			if stored, err := env.store.GetRun(context.Background(), id); err == nil && stored != nil {
				statusOnInval.Store(string(stored.Status))
			}
		}
	}
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	if !env.hub.IsOnline(env.agent.ID) || env.hub.OnlineCount() != 1 {
		t.Fatalf("online state: online=%v count=%d", env.hub.IsOnline(env.agent.ID), env.hub.OnlineCount())
	}
	if ids := env.hub.OnlineAgentIDs(); len(ids) != 1 || ids[0] != env.agent.ID {
		t.Fatalf("OnlineAgentIDs = %v", ids)
	}
	meta, ok := env.hub.AgentMetadata(env.agent.ID)
	if !ok || meta.Hostname != "edge-host" || meta.OS != "linux" || meta.Arch != "arm64" || meta.Version != "1.0.0" {
		t.Fatalf("metadata = %+v ok=%v", meta, ok)
	}
	// Default hello_ack advertises the 30s heartbeat interval.
	env.write(conn, agentproto.FramePing, agentproto.PingPayload{Nonce: "interval"})
	_ = env.read(conn, 2*time.Second)

	// Ping / pong heartbeat.
	env.write(conn, agentproto.FramePing, agentproto.PingPayload{Nonce: "nonce-1"})
	pong := env.read(conn, 2*time.Second)
	if pong.Type != agentproto.FramePong {
		t.Fatalf("pong type = %q", pong.Type)
	}
	pongPayload, err := agentproto.DecodePayload[agentproto.PongPayload](pong)
	if err != nil || pongPayload.Nonce != "nonce-1" {
		t.Fatalf("pong payload = %+v err=%v", pongPayload, err)
	}

	sub := env.events.SubscribeRun(t.Context(), "", 32)
	defer sub.Close()

	run := env.createRun(env.agent.ID)
	activeRunID.Store(run.ID)
	type result struct {
		out RunOutcome
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
			Excludes: []string{"*.tmp"}, Tags: []string{"nightly"},
		})
		done <- result{out, err}
	}()

	dispatchFrame := env.read(conn, 3*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RunID != run.ID || dispatch.Operation != "backup" {
		t.Fatalf("dispatch = %+v", dispatch)
	}
	if dispatch.RepoURL != "/rest/hub-repo/" {
		t.Fatalf("repo_url = %q, want relative /rest/hub-repo/", dispatch.RepoURL)
	}
	if dispatch.RepoAuth == nil || dispatch.RepoAuth.Username != "drey" || !strings.HasPrefix(dispatch.RepoAuth.Token, "drey_ep_") {
		t.Fatalf("repo_auth = %+v", dispatch.RepoAuth)
	}
	if dispatch.ResticPassword != "super-secret-repo-password" {
		t.Fatalf("restic_password mismatch")
	}
	if len(dispatch.Sources) != 1 || dispatch.Sources[0] != "/remote/data" {
		t.Fatalf("sources = %v", dispatch.Sources)
	}
	if env.ephemeral.Len() != 1 {
		t.Fatalf("ephemeral token count = %d, want 1", env.ephemeral.Len())
	}
	principal, err := env.ephemeral.Authenticate(t.Context(), restserver.Credentials{
		Username: "drey", Password: dispatch.RepoAuth.Token,
	})
	if err != nil || principal.RepoID != env.repo.ID || !principal.AppendOnly {
		t.Fatalf("ephemeral principal = %+v err=%v", principal, err)
	}

	env.write(conn, agentproto.FrameRunEvent, agentproto.RunEventPayload{
		RunID: run.ID, Type: "run.progress", Operation: "backup",
		Message:  "backup progress",
		Progress: &agentproto.Progress{PercentDone: 0.5, FilesDone: 2, TotalFiles: 4},
	})
	select {
	case ev := <-sub.C():
		if ev.RunID != run.ID || ev.Type != core.EventRunProgress || ev.Progress == nil || ev.Progress.PercentDone != 0.5 {
			t.Fatalf("bridged event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bridged run.event")
	}

	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0,
		SnapshotID: "snap-123",
		Summary:    json.RawMessage(`{"snapshot_id":"snap-123","restic":{"files_new":4}}`),
	})

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("RunBackup() error = %v", res.err)
		}
		if res.out.Status != store.RunStatusCompleted || res.out.SnapshotID != "snap-123" {
			t.Fatalf("RunBackup outcome = %+v", res.out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote run result")
	}

	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusCompleted || stored.SnapshotID != "snap-123" || stored.ExitCode == nil || *stored.ExitCode != 0 {
		t.Fatalf("stored run = %+v", stored)
	}
	if !strings.Contains(string(stored.Summary), `"snapshot_id":"snap-123"`) {
		t.Fatalf("stored summary = %s", stored.Summary)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens still present after completion: %d", env.ephemeral.Len())
	}
	if len(env.invalidated) != 1 || env.invalidated[0] != env.repo.ID {
		t.Fatalf("snapshot invalidations = %v", env.invalidated)
	}
	invalMu.Lock()
	gotInvalRepo := invalidatedRepo
	invalMu.Unlock()
	if gotInvalRepo != env.repo.ID {
		t.Fatalf("invalidated repo = %q, want %q", gotInvalRepo, env.repo.ID)
	}
	if gotStatus, _ := statusOnInval.Load().(string); gotStatus != string(store.RunStatusRunning) {
		t.Fatalf("run status during SnapshotInvalidator = %q, want %q (must invalidate before committing terminal state)", gotStatus, store.RunStatusRunning)
	}
	// Repository lock must be released.
	lockCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := env.locker.Acquire(lockCtx, repoLockKey(env.repo.Location))
	if err != nil {
		t.Fatalf("repository lock was not released: %v", err)
	}
	release()

	// Terminal event is published (earlier event may still be buffered).
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-sub.C():
			if ev.RunID == run.ID && ev.Type == core.EventRunCompleted && ev.SnapshotID == "snap-123" {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for terminal run.completed event")
		}
	}
}

func TestDispatchRejectsMissingGrantAndOfflineAgent(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	otherRepo, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "ungranted", Type: store.RepoTypeLocal,
		Location: filepath.Join(t.TempDir(), "ungranted"), Origin: store.RepoOriginInit,
		Password: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	run := env.createRun(env.agent.ID)
	out, err := env.hub.RunBackup(t.Context(), RunRequest{
		RunID: run.ID, AgentID: env.agent.ID, RepoID: otherRepo.ID,
		Operation: "backup", Sources: []string{"/data"},
	})
	if !errors.Is(err, ErrAgentNotGranted) {
		t.Fatalf("RunBackup(no grant) error = %v, want ErrAgentNotGranted", err)
	}
	if out.Status != store.RunStatusFailed {
		t.Fatalf("outcome = %+v, want failed", out)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusFailed {
		t.Fatalf("stored run status = %q, want failed (not stuck running)", stored.Status)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens issued without grant: %d", env.ephemeral.Len())
	}

	// Offline agent rejected cleanly as well.
	offlineRun := env.createRun(env.agent.ID)
	env.hub.DisconnectAgent(env.agent.ID, "test")
	if env.hub.IsOnline(env.agent.ID) {
		t.Fatal("agent still online after DisconnectAgent")
	}
	out, err = env.hub.RunBackup(t.Context(), RunRequest{
		RunID: offlineRun.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
		Operation: "backup", Sources: []string{"/data"},
	})
	if !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("RunBackup(offline) error = %v, want ErrAgentOffline", err)
	}
	if out.Status != store.RunStatusFailed {
		t.Fatalf("offline outcome = %+v", out)
	}
}

func TestConnectionReplacementDoesNotEvictNewConnectionOrKillNewRun(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn1 := env.connectAgent(env.token)

	run1 := env.createRun(env.agent.ID)
	oldDone := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run1.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/old"},
		})
		oldDone <- out
	}()
	dispatch1 := env.read(conn1, 2*time.Second)
	if dispatch1.Type != agentproto.FrameRunDispatch {
		t.Fatalf("conn1 dispatch type = %q", dispatch1.Type)
	}

	// A new connection for the same agent replaces the old one.
	conn2 := env.connectAgent(env.token)
	defer conn2.CloseNow()
	select {
	case out := <-oldDone:
		if out.Status != store.RunStatusInterrupted {
			t.Fatalf("old run outcome = %+v, want interrupted", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("old connection cleanup did not interrupt its run")
	}
	_ = conn1.CloseNow()

	if !env.hub.IsOnline(env.agent.ID) || env.hub.OnlineCount() != 1 {
		t.Fatalf("new connection was evicted: online=%v count=%d", env.hub.IsOnline(env.agent.ID), env.hub.OnlineCount())
	}

	// Start a run owned by the new connection; the old connection's deferred
	// cleanup must never interrupt it.
	run2 := env.createRun(env.agent.ID)
	newDone := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run2.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/new"},
		})
		newDone <- out
	}()
	dispatch2 := env.read(conn2, 2*time.Second)
	if dispatch2.Type != agentproto.FrameRunDispatch {
		t.Fatalf("conn2 dispatch type = %q", dispatch2.Type)
	}
	env.write(conn2, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run2.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-new",
	})
	select {
	case out := <-newDone:
		if out.Status != store.RunStatusCompleted {
			t.Fatalf("new run outcome = %+v, want completed", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("new run did not complete")
	}
	if !env.hub.IsOnline(env.agent.ID) {
		t.Fatal("new connection evicted by old cleanup")
	}
}

func TestRunBackupOutcomeCarriesSanitizedLogOutput(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
		})
		done <- out
	}()

	dispatchFrame := env.read(conn, 3*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RepoAuth == nil {
		t.Fatal("dispatch missing ephemeral repo auth")
	}
	rawOutput := "restic backup started\npassword=super-secret-repo-password token=" + dispatch.RepoAuth.Token + "\nrestic backup finished\n"
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-log",
		Output: rawOutput,
	})

	select {
	case out := <-done:
		if out.Status != store.RunStatusCompleted {
			t.Fatalf("outcome status = %q, want completed", out.Status)
		}
		if !strings.Contains(out.Output, "restic backup started") || !strings.Contains(out.Output, "restic backup finished") {
			t.Fatalf("outcome output lost content: %q", out.Output)
		}
		if strings.Contains(out.Output, "super-secret-repo-password") || strings.Contains(out.Output, dispatch.RepoAuth.Token) {
			t.Fatalf("outcome output leaked secrets: %q", out.Output)
		}
		if !strings.Contains(out.Output, "***") {
			t.Fatalf("outcome output missing redaction marker: %q", out.Output)
		}
		// #136: the sanitized log is persisted before the terminal run row is
		// visible, so it is readable immediately when RunBackup returns.
		entry, err := env.store.GetRunLog(context.Background(), run.ID)
		if err != nil {
			t.Fatalf("GetRunLog() immediately after terminal outcome error = %v", err)
		}
		if !strings.Contains(entry.Content, "restic backup started") || strings.Contains(entry.Content, "super-secret-repo-password") {
			t.Fatalf("persisted remote run log = %q", entry.Content)
		}
		stored, err := env.store.GetRun(t.Context(), run.ID)
		if err != nil || stored.Status != store.RunStatusCompleted {
			t.Fatalf("stored terminal run = %+v, %v", stored, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote run result")
	}
}

func TestTerminalEventPublishedAfterRunLogPersistedAtomically(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	sub := env.events.SubscribeRun(t.Context(), "", 16)
	defer sub.Close()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
		})
		done <- out
	}()

	dispatchFrame := env.read(conn, 3*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatal(err)
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-event-log",
		Output: "atomic-log-line password=super-secret-repo-password token=" + dispatch.RepoAuth.Token,
	})

	var terminal core.Event
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sub.C():
			if ev.RunID == run.ID && ev.Type == core.EventRunCompleted {
				terminal = ev
				goto gotTerminal
			}
		case <-deadline:
			t.Fatal("timed out waiting for terminal event")
		}
	}
gotTerminal:
	if terminal.SnapshotID != "snap-event-log" {
		t.Fatalf("terminal event = %+v", terminal)
	}
	entry, err := env.store.GetRunLog(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("GetRunLog() immediately after terminal event error = %v", err)
	}
	if !strings.Contains(entry.Content, "atomic-log-line") || strings.Contains(entry.Content, "super-secret-repo-password") ||
		strings.Contains(entry.Content, dispatch.RepoAuth.Token) {
		t.Fatalf("persisted run log = %q", entry.Content)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil || stored.Status != store.RunStatusCompleted {
		t.Fatalf("stored terminal run = %+v, %v", stored, err)
	}
	select {
	case out := <-done:
		if out.Status != store.RunStatusCompleted {
			t.Fatalf("outcome = %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RunBackup return")
	}
}

func installRunLogInsertFailure(t *testing.T, st *store.Store) {
	t.Helper()
	db, err := sql.Open("sqlite", st.Path())
	if err != nil {
		t.Fatalf("open trigger connection: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_run_log
		BEFORE INSERT ON run_logs
		BEGIN
			SELECT RAISE(ABORT, 'synthetic run log failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
}

func TestCompleteRunLeavesRunRunningWhenLogInsertFails(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	sub := env.events.SubscribeRun(t.Context(), "", 16)
	defer sub.Close()

	run := env.createRun(env.agent.ID)
	installRunLogInsertFailure(t, env.store)

	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
		})
		done <- out
	}()
	dispatchFrame := env.read(conn, 3*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatal(err)
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-failed-log",
		Output: "log pending insert failure password=super-secret-repo-password token=" + dispatch.RepoAuth.Token,
	})
	var outcome RunOutcome
	select {
	case outcome = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RunBackup return after persistence failure")
	}
	if !outcome.PersistFailed {
		t.Fatalf("outcome.PersistFailed = false, want true: %+v", outcome)
	}
	if !strings.Contains(outcome.ErrorMsg, "run log persistence failed") {
		t.Fatalf("outcome error = %q, want persistence failure", outcome.ErrorMsg)
	}
	if strings.Contains(outcome.ErrorMsg, "super-secret-repo-password") || strings.Contains(outcome.ErrorMsg, dispatch.RepoAuth.Token) {
		t.Fatalf("outcome error leaked secrets: %q", outcome.ErrorMsg)
	}

	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusRunning || stored.FinishedAt != nil || stored.SnapshotID != "" {
		t.Fatalf("stored run after failed log transaction = %+v, want running", stored)
	}
	if _, err := env.store.GetRunLog(t.Context(), run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRunLog() after rollback error = %v, want ErrNotFound", err)
	}
	// No terminal event may be published for a run whose terminal state did
	// not commit.
	select {
	case ev := <-sub.C():
		if ev.RunID == run.ID && ev.Type == core.EventRunCompleted {
			t.Fatalf("terminal event published without persisted run/log: %+v", ev)
		}
	case <-time.After(150 * time.Millisecond):
	}

	affected, err := env.store.MarkInterruptedRuns(t.Context())
	if err != nil || affected != 1 {
		t.Fatalf("MarkInterruptedRuns() = %d, %v, want 1", affected, err)
	}
	recovered, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil || recovered.Status != store.RunStatusInterrupted {
		t.Fatalf("recovered run = %+v, %v", recovered, err)
	}
}

func TestRemoteRunEventLogsConvergeIntoRunLogsWhenResultOutputOmitted(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, BackupID: "backup-remote", BackupName: "remote-backup",
			AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
		})
		done <- out
	}()
	dispatchFrame := env.read(conn, 3*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatal(err)
	}
	if dispatch.BackupID != "backup-remote" || dispatch.BackupName != "remote-backup" {
		t.Fatalf("dispatch backup metadata = %+v", dispatch)
	}
	env.write(conn, agentproto.FrameRunEvent, agentproto.RunEventPayload{
		RunID: run.ID, Type: "run.event", Message: "remote progress password=super-secret-repo-password token=" + dispatch.RepoAuth.Token,
	})
	time.Sleep(10 * time.Millisecond)
	// Older/partial agent omits run.result.output; the streamed run.event
	// message must still converge into run_logs.
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "failed", ExitCode: 1, Error: "backup failed token=" + dispatch.RepoAuth.Token,
	})
	select {
	case out := <-done:
		if out.Status != store.RunStatusFailed {
			t.Fatalf("outcome status = %q, want failed", out.Status)
		}
		entry, err := env.store.GetRunLog(context.Background(), run.ID)
		if err != nil {
			t.Fatalf("GetRunLog() error = %v", err)
		}
		if !strings.Contains(entry.Content, "remote progress") || !strings.Contains(entry.Content, "***") {
			t.Fatalf("run log did not converge run.event output: %q", entry.Content)
		}
		if strings.Contains(entry.Content, "super-secret-repo-password") || strings.Contains(entry.Content, dispatch.RepoAuth.Token) {
			t.Fatalf("run log leaked secrets: %q", entry.Content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote run result")
	}

	// When both streamed run.event lines and run.result.output exist, merge
	// rather than discard the streamed events.
	runWithBoth := env.createRun(env.agent.ID)
	doneBoth := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: runWithBoth.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote/data"},
		})
		doneBoth <- out
	}()
	dispatchFrameBoth := env.read(conn, 3*time.Second)
	if dispatchFrameBoth.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrameBoth.Type)
	}
	dispatchBoth, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrameBoth)
	if err != nil {
		t.Fatal(err)
	}
	env.write(conn, agentproto.FrameRunEvent, agentproto.RunEventPayload{
		RunID: runWithBoth.ID, Type: "run.event", Message: "streamed-event-line",
	})
	time.Sleep(10 * time.Millisecond)
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: runWithBoth.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-both",
		Output: "result-output-line token=" + dispatchBoth.RepoAuth.Token,
	})
	select {
	case out := <-doneBoth:
		if out.Status != store.RunStatusCompleted {
			t.Fatalf("outcome status = %q", out.Status)
		}
		entry, err := env.store.GetRunLog(context.Background(), runWithBoth.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(entry.Content, "result-output-line") || !strings.Contains(entry.Content, "streamed-event-line") {
			t.Fatalf("merged remote run log = %q, want both result and streamed event lines", entry.Content)
		}
		if strings.Contains(entry.Content, dispatchBoth.RepoAuth.Token) {
			t.Fatalf("merged remote run log leaked token: %q", entry.Content)
		}
		logs, err := env.store.ListRunLogs(context.Background(), 100)
		if err != nil {
			t.Fatal(err)
		}
		rowCount := 0
		for _, logEntry := range logs {
			if logEntry.RunID == runWithBoth.ID {
				rowCount++
			}
		}
		if rowCount != 1 {
			t.Fatalf("merged remote run has %d run_logs rows, want 1", rowCount)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for merged remote run result")
	}
}

func TestDisconnectCleanupInterruptsRunRevokesTokenAndReleasesLock(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)

	sub := env.events.SubscribeRun(t.Context(), "", 16)
	defer sub.Close()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- out
	}()
	dispatchFrame := env.read(conn, 2*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch type = %q", dispatchFrame.Type)
	}
	if env.ephemeral.Len() != 1 {
		t.Fatalf("ephemeral count = %d, want 1", env.ephemeral.Len())
	}

	// The repository lock must be held while the remote run is in flight.
	lockCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	_, lockErr := env.locker.Acquire(lockCtx, repoLockKey(env.repo.Location))
	cancel()
	if lockErr == nil {
		t.Fatal("repository lock was not held during remote run")
	}

	// Simulate the agent dying mid-run.
	conn.CloseNow()

	select {
	case out := <-done:
		if out.Status != store.RunStatusInterrupted {
			t.Fatalf("outcome = %+v, want interrupted", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not finish remote run")
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusInterrupted {
		t.Fatalf("stored status = %q, want interrupted", stored.Status)
	}
	if !strings.Contains(stored.ErrorMsg, "interrupted") {
		t.Fatalf("stored error = %q, want interruption message", stored.ErrorMsg)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens not revoked after disconnect: %d", env.ephemeral.Len())
	}
	lockCtx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	release, err := env.locker.Acquire(lockCtx2, repoLockKey(env.repo.Location))
	cancel2()
	if err != nil {
		t.Fatalf("repository lock not released: %v", err)
	}
	release()

	select {
	case ev := <-sub.C():
		if ev.RunID != run.ID || ev.Type != core.EventRunFailed {
			t.Fatalf("terminal event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing terminal event on disconnect")
	}
}

func TestDisconnectAgentRevokeKickClosesConnectionAndRevokesTokens(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- out
	}()
	if frame := env.read(conn, 2*time.Second); frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch type = %q", frame.Type)
	}
	if env.ephemeral.Len() != 1 {
		t.Fatalf("ephemeral count = %d, want 1", env.ephemeral.Len())
	}

	env.hub.DisconnectAgent(env.agent.ID, "agent token revoked")

	if env.hub.IsOnline(env.agent.ID) || env.hub.OnlineCount() != 0 {
		t.Fatalf("agent still online after revoke kick")
	}
	select {
	case out := <-done:
		if out.Status != store.RunStatusInterrupted {
			t.Fatalf("outcome = %+v, want interrupted", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revoke kick did not finish run")
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens still present after revoke: %d", env.ephemeral.Len())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err := conn.Read(ctx)
	if err == nil {
		t.Fatal("agent connection still readable after revoke kick")
	}
	_ = conn.CloseNow()
}

func TestCancelRunDeliversRunCancelFrame(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- out
	}()
	if frame := env.read(conn, 2*time.Second); frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch type = %q", frame.Type)
	}

	if err := env.hub.CancelRun(t.Context(), run.ID, "operator request"); err != nil {
		t.Fatalf("CancelRun() error = %v", err)
	}
	cancelFrame := env.read(conn, 2*time.Second)
	if cancelFrame.Type != agentproto.FrameRunCancel {
		t.Fatalf("cancel frame type = %q", cancelFrame.Type)
	}
	cancelPayload, err := agentproto.DecodePayload[agentproto.RunCancelPayload](cancelFrame)
	if err != nil {
		t.Fatalf("decode run.cancel: %v", err)
	}
	if cancelPayload.RunID != run.ID || cancelPayload.Reason != "operator request" {
		t.Fatalf("cancel payload = %+v", cancelPayload)
	}

	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "canceled", ExitCode: -1, Error: "canceled by user",
	})
	select {
	case out := <-done:
		if out.Status != store.RunStatusCanceled {
			t.Fatalf("outcome = %+v, want canceled", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled run did not finish")
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusCanceled {
		t.Fatalf("stored status = %q, want canceled", stored.Status)
	}
}

func TestPublicURLDerivationAndExternalRESTRepo(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) { cfg.PublicURL = "https://drey.example.com/" })
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/data"},
		})
		done <- out
	}()
	frame := env.read(conn, 2*time.Second)
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](frame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RepoURL != "rest:https://drey.example.com/rest/hub-repo/" {
		t.Fatalf("repo_url = %q, want absolute rest URL", dispatch.RepoURL)
	}
	if dispatch.RepoAuth == nil || !strings.HasPrefix(dispatch.RepoAuth.Token, "drey_ep_") {
		t.Fatalf("repo_auth = %+v, want ephemeral token", dispatch.RepoAuth)
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0,
	})
	<-done

	// External rest: repository uses its original Location and no ephemeral token.
	restRepo, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "external-rest", Type: store.RepoTypeREST,
		Location: "rest:https://backup.example.net/repo",
		Origin:   store.RepoOriginAttach,
		Password: []byte("external-pw"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(rest) error = %v", err)
	}
	if _, err := env.store.UpsertGrant(t.Context(), store.UpsertGrantParams{
		AgentID: env.agent.ID, RepoID: restRepo.ID, Permission: store.GrantPermissionAppendOnly,
	}); err != nil {
		t.Fatalf("UpsertGrant() error = %v", err)
	}
	restRun := env.createRun(env.agent.ID)
	restDone := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: restRun.ID, AgentID: env.agent.ID, RepoID: restRepo.ID,
			Operation: "backup", Sources: []string{"/data"},
		})
		restDone <- out
	}()
	restFrame := env.read(conn, 2*time.Second)
	restDispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](restFrame)
	if err != nil {
		t.Fatalf("decode rest dispatch: %v", err)
	}
	if restDispatch.RepoURL != "rest:https://backup.example.net/repo" {
		t.Fatalf("rest repo_url = %q", restDispatch.RepoURL)
	}
	if restDispatch.RepoAuth != nil {
		t.Fatalf("external REST repo must not receive repo_auth: %+v", restDispatch.RepoAuth)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("external REST repo must not issue ephemeral tokens: %d", env.ephemeral.Len())
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: restRun.ID, Status: "completed", ExitCode: 0,
	})
	<-restDone

	// Repository grants are locked to append_only: every local dispatch token
	// must be issued with appendOnly=true.
	lockedRepo, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "locked-repo", Type: store.RepoTypeLocal,
		Location: filepath.Join(t.TempDir(), "locked"), Origin: store.RepoOriginInit,
		Password: []byte("locked-pw"),
	})
	if err != nil {
		t.Fatalf("CreateRepository(locked) error = %v", err)
	}
	if _, err := env.store.UpsertGrant(t.Context(), store.UpsertGrantParams{
		AgentID: env.agent.ID, RepoID: lockedRepo.ID, Permission: store.GrantPermissionAppendOnly,
	}); err != nil {
		t.Fatalf("UpsertGrant(append_only) error = %v", err)
	}
	lockedRun := env.createRun(env.agent.ID)
	lockedDone := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: lockedRun.ID, AgentID: env.agent.ID, RepoID: lockedRepo.ID,
			Operation: "backup", Sources: []string{"/data"},
		})
		lockedDone <- out
	}()
	lockedFrame := env.read(conn, 2*time.Second)
	lockedDispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](lockedFrame)
	if err != nil {
		t.Fatalf("decode locked dispatch: %v", err)
	}
	principal, err := env.ephemeral.Authenticate(t.Context(), restserver.Credentials{
		Username: "drey", Password: lockedDispatch.RepoAuth.Token,
	})
	if err != nil {
		t.Fatalf("Authenticate(locked) error = %v", err)
	}
	if !principal.AppendOnly {
		t.Fatal("agent repository token must always be append_only")
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: lockedRun.ID, Status: "completed", ExitCode: 0,
	})
	<-lockedDone
}

func TestHeartbeatTimeoutKicksSilentConnection(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.HeartbeatTimeout = 120 * time.Millisecond
		cfg.HeartbeatInterval = time.Second
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	if !env.hub.IsOnline(env.agent.ID) {
		t.Fatal("agent not online after hello")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !env.hub.IsOnline(env.agent.ID) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("silent connection was not kicked by heartbeat timeout")
}

func TestPingKeepsConnectionAlive(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.HeartbeatTimeout = 150 * time.Millisecond
		cfg.HeartbeatInterval = time.Second
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	for range 4 {
		time.Sleep(60 * time.Millisecond)
		env.write(conn, agentproto.FramePing, agentproto.PingPayload{Nonce: "keep"})
		if frame := env.read(conn, time.Second); frame.Type != agentproto.FramePong {
			t.Fatalf("frame type = %q, want pong", frame.Type)
		}
	}
	if !env.hub.IsOnline(env.agent.ID) {
		t.Fatal("active connection was kicked despite pings")
	}
	var touched atomic.Bool
	agent, err := env.store.GetAgentByID(t.Context(), env.agent.ID)
	if err != nil {
		t.Fatalf("GetAgentByID() error = %v", err)
	}
	if agent.LastSeenAt != nil {
		touched.Store(true)
	}
	if !touched.Load() {
		t.Fatal("last_seen_at was not updated by hello/ping")
	}
}

func TestAgentRevokedDuringHandshakeIsNotRegistered(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)

	// Upgrade succeeds while the token is valid, then the agent is revoked
	// before the hello frame is processed/registered.
	conn := env.dial(env.token)
	defer conn.CloseNow()
	if err := env.store.RevokeAgent(t.Context(), env.agent.ID); err != nil {
		t.Fatalf("RevokeAgent() error = %v", err)
	}
	env.write(conn, agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "revoked-host", OS: "linux", Arch: "amd64", Version: "1.0.0",
		Capabilities: []string{"restic.backup"},
	})

	readCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, data, err := conn.Read(readCtx); err == nil {
		t.Fatalf("revoked agent received frame after hello: %s", string(data))
	}
	if env.hub.IsOnline(env.agent.ID) || env.hub.OnlineCount() != 0 {
		t.Fatalf("revoked agent stayed online: online=%v count=%d", env.hub.IsOnline(env.agent.ID), env.hub.OnlineCount())
	}
	if _, ok := env.hub.AgentMetadata(env.agent.ID); ok {
		t.Fatal("revoked agent metadata was registered")
	}

	// Dispatch must also be rejected and must not leave the run running.
	run := env.createRun(env.agent.ID)
	out, err := env.hub.RunBackup(t.Context(), RunRequest{
		RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
		Operation: "backup", Sources: []string{"/data"},
	})
	if !errors.Is(err, ErrAgentOffline) || !errors.Is(err, ErrAgentRevoked) {
		t.Fatalf("RunBackup(revoked) error = %v, want offline+revoked", err)
	}
	if out.Status != store.RunStatusFailed {
		t.Fatalf("outcome = %+v, want failed", out)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusFailed {
		t.Fatalf("stored run status = %q, want failed", stored.Status)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens issued for revoked agent: %d", env.ephemeral.Len())
	}
}

func TestValidateDispatchRejectsRevokedAgentWithStaleConnection(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	// Revoke in the store without notifying the Hub, simulating a stale
	// connection that has not been kicked yet.
	if err := env.store.RevokeAgent(t.Context(), env.agent.ID); err != nil {
		t.Fatalf("RevokeAgent() error = %v", err)
	}
	if !env.hub.IsOnline(env.agent.ID) {
		t.Fatal("test setup expected a stale online connection")
	}
	if err := env.hub.ValidateDispatch(t.Context(), env.agent.ID, env.repo.ID); !errors.Is(err, ErrAgentOffline) || !errors.Is(err, ErrAgentRevoked) {
		t.Fatalf("ValidateDispatch(revoked) error = %v, want offline+revoked", err)
	}

	run := env.createRun(env.agent.ID)
	out, err := env.hub.RunBackup(t.Context(), RunRequest{
		RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
		Operation: "backup", Sources: []string{"/data"},
	})
	if !errors.Is(err, ErrAgentRevoked) {
		t.Fatalf("RunBackup(revoked stale connection) error = %v, want ErrAgentRevoked", err)
	}
	if out.Status != store.RunStatusFailed {
		t.Fatalf("outcome = %+v, want failed", out)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusFailed {
		t.Fatalf("stored run status = %q, want failed", stored.Status)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens issued for revoked agent: %d", env.ephemeral.Len())
	}
}

func TestRunCancelContextWaitsForAgentResultDuringGrace(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.CancelGraceTimeout = 2 * time.Second
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out RunOutcome
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := env.hub.RunBackup(ctx, RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- result{out, err}
	}()
	if frame := env.read(conn, 2*time.Second); frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch type = %q", frame.Type)
	}

	cancel()
	cancelFrame := env.read(conn, 2*time.Second)
	if cancelFrame.Type != agentproto.FrameRunCancel {
		t.Fatalf("cancel frame type = %q", cancelFrame.Type)
	}
	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "canceled", ExitCode: -1, Error: "agent graceful cancel",
	})
	var res result
	select {
	case res = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RunBackup did not finish after agent result during grace window")
	}
	if res.err != nil {
		t.Fatalf("RunBackup() error = %v, want nil after agent result", res.err)
	}
	if res.out.Status != store.RunStatusCanceled || res.out.ErrorMsg != "agent graceful cancel" {
		t.Fatalf("outcome = %+v, want agent-reported cancel", res.out)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens not revoked: %d", env.ephemeral.Len())
	}
	lockCtx, lockCancel := context.WithTimeout(context.Background(), time.Second)
	release, err := env.locker.Acquire(lockCtx, repoLockKey(env.repo.Location))
	lockCancel()
	if err != nil {
		t.Fatalf("repository lock not released: %v", err)
	}
	release()
}

func TestCancelWhileWaitingForRepoLockPreventsDispatch(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	// Hold the repository lock so RunBackup blocks in acquireRepoLock.
	releaseLock, err := env.locker.Acquire(t.Context(), repoLockKey(env.repo.Location))
	if err != nil {
		t.Fatalf("Acquire(lock) error = %v", err)
	}

	run := env.createRun(env.agent.ID)
	type result struct {
		out RunOutcome
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- result{out: out, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		env.hub.mu.Lock()
		_, starting := env.hub.starting[run.ID]
		env.hub.mu.Unlock()
		if starting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RunBackup did not enter the starting phase")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := env.hub.CancelRun(context.Background(), run.ID, "operator cancel"); err != nil {
		t.Fatalf("CancelRun(starting run) error = %v, want nil", err)
	}
	releaseLock()

	var res result
	select {
	case res = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RunBackup did not abort after cancel while waiting for repo lock")
	}
	if res.out.Status != store.RunStatusCanceled {
		t.Fatalf("outcome = %+v, want canceled", res.out)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusCanceled {
		t.Fatalf("stored status = %q, want canceled", stored.Status)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens issued for canceled run: %d", env.ephemeral.Len())
	}
	if env.hub.IsRunActive(run.ID) {
		t.Fatal("canceled run is still active")
	}

	// No run.dispatch frame may reach the Agent after the cancel.
	readCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, data, err := conn.Read(readCtx); err == nil {
		t.Fatalf("unexpected frame after cancel while waiting for lock: %s", data)
	}
	if _, err := env.locker.Acquire(t.Context(), repoLockKey(env.repo.Location)); err != nil {
		t.Fatalf("repository lock was not released: %v", err)
	}
}

func TestHelloMetadataPersistsAcrossFreshHub(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	stored, err := env.store.GetAgentByID(t.Context(), env.agent.ID)
	if err != nil {
		t.Fatalf("GetAgentByID() error = %v", err)
	}
	if stored.Hostname != "edge-host" || stored.OS != "linux" || stored.Arch != "arm64" || stored.Version != "1.0.0" {
		t.Fatalf("persisted hello metadata = %+v", stored)
	}
	if stored.LastSeenAt == nil {
		t.Fatal("hello did not update last_seen_at")
	}

	fresh, err := New(Config{Store: env.store})
	if err != nil {
		t.Fatalf("New(fresh hub) error = %v", err)
	}
	defer fresh.Close()
	if fresh.IsOnline(env.agent.ID) {
		t.Fatal("fresh hub unexpectedly reports agent online")
	}
	meta, ok := fresh.AgentMetadata(env.agent.ID)
	if !ok || meta.Hostname != "edge-host" || meta.OS != "linux" || meta.Arch != "arm64" || meta.Version != "1.0.0" {
		t.Fatalf("fresh hub metadata = %+v ok=%v", meta, ok)
	}
}

func TestRunEventRedactsSecretsFromActorAndStepID(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	sub := env.events.SubscribeRun(t.Context(), "", 16)
	defer sub.Close()

	run := env.createRun(env.agent.ID)
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(context.Background(), RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- out
	}()

	dispatchFrame := env.read(conn, 2*time.Second)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RepoAuth == nil {
		t.Fatal("dispatch missing repo_auth ephemeral token")
	}
	secretPassword := dispatch.ResticPassword
	secretToken := dispatch.RepoAuth.Token

	env.write(conn, agentproto.FrameRunEvent, agentproto.RunEventPayload{
		RunID: run.ID, Type: "run.progress", Operation: "backup",
		Message: "progress",
		Actor:   "agent:" + secretPassword,
		StepID:  "step:" + secretToken,
	})

	var events []core.Event
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-sub.C():
			if ev.RunID == run.ID {
				events = append(events, ev)
				goto assert
			}
		case <-deadline:
			t.Fatal("timed out waiting for bridged run event")
		}
	}
assert:
	ev := events[0]
	if strings.Contains(ev.Actor, secretPassword) || strings.Contains(ev.StepID, secretToken) {
		t.Fatalf("event leaked secrets in Actor/StepID: actor=%q step=%q", ev.Actor, ev.StepID)
	}
	if ev.Actor != "agent:***" || ev.StepID != "step:***" {
		t.Fatalf("event Actor/StepID = %q/%q, want redacted", ev.Actor, ev.StepID)
	}

	env.write(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: run.ID, Status: "completed", ExitCode: 0,
	})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote run completion")
	}
}

func TestRunCancelContextGraceTimeoutForcesCanceled(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t, func(cfg *Config) {
		cfg.CancelGraceTimeout = 120 * time.Millisecond
	})
	conn := env.connectAgent(env.token)
	defer conn.CloseNow()

	run := env.createRun(env.agent.ID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan RunOutcome, 1)
	go func() {
		out, _ := env.hub.RunBackup(ctx, RunRequest{
			RunID: run.ID, AgentID: env.agent.ID, RepoID: env.repo.ID,
			Operation: "backup", Sources: []string{"/remote"},
		})
		done <- out
	}()
	if frame := env.read(conn, 2*time.Second); frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch type = %q", frame.Type)
	}

	start := time.Now()
	cancel()
	if frame := env.read(conn, 2*time.Second); frame.Type != agentproto.FrameRunCancel {
		t.Fatalf("cancel frame type = %q", frame.Type)
	}
	var out RunOutcome
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RunBackup did not respect bounded cancel grace timeout")
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("RunBackup returned before grace timeout elapsed: %v", elapsed)
	}
	if out.Status != store.RunStatusCanceled || out.ErrorMsg != "run canceled" {
		t.Fatalf("outcome = %+v, want forced canceled", out)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens not revoked after grace timeout: %d", env.ephemeral.Len())
	}
	lockCtx, lockCancel := context.WithTimeout(context.Background(), time.Second)
	release, err := env.locker.Acquire(lockCtx, repoLockKey(env.repo.Location))
	lockCancel()
	if err != nil {
		t.Fatalf("repository lock not released after grace timeout: %v", err)
	}
	release()
}

func TestFailUnstartedRunFlagsPersistFailureAndKeepsRunRunning(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	run := env.createRun(env.agent.ID)
	installRunLogInsertFailure(t, env.store)
	const secret = "super-secret-repo-password"
	out := env.hub.failUnstartedRun(RunRequest{RunID: run.ID}, store.RunStatusFailed, "dispatch failed: "+secret, secret)
	if !out.PersistFailed {
		t.Fatalf("outcome.PersistFailed = false, want true: %+v", out)
	}
	if !strings.Contains(out.ErrorMsg, "run log persistence failed") {
		t.Fatalf("outcome error = %q, want persistence failure", out.ErrorMsg)
	}
	if strings.Contains(out.ErrorMsg, secret) {
		t.Fatalf("outcome error leaked secret: %q", out.ErrorMsg)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != store.RunStatusRunning || stored.FinishedAt != nil {
		t.Fatalf("stored run after persistence failure = %+v, want running", stored)
	}
}

func TestFailUnstartedRunSanitizesSecrets(t *testing.T) {
	t.Parallel()
	env := newHubEnv(t)
	run := env.createRun(env.agent.ID)
	const secret = "super-secret-repo-password"
	out := env.hub.failUnstartedRun(RunRequest{RunID: run.ID}, store.RunStatusFailed, "dispatch failed: "+secret, secret)
	if strings.Contains(out.ErrorMsg, secret) || !strings.Contains(out.ErrorMsg, "***") {
		t.Fatalf("outcome error = %q, want secret masked", out.ErrorMsg)
	}
	stored, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if strings.Contains(stored.ErrorMsg, secret) || !strings.Contains(stored.ErrorMsg, "***") {
		t.Fatalf("stored error = %q, want secret masked", stored.ErrorMsg)
	}
	logEntry, err := env.store.GetRunLog(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRunLog() error = %v", err)
	}
	if strings.Contains(logEntry.Content, secret) || !strings.Contains(logEntry.Content, "***") {
		t.Fatalf("run log = %q, want secret masked", logEntry.Content)
	}
}

func newTestConnection(t *testing.T, hub *Hub, agentID, agentName string) *connection {
	t.Helper()
	serverConnCh := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			t.Errorf("websocket.Accept() error = %v", err)
			return
		}
		serverConnCh <- ws
	}))
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	clientWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("websocket.Dial() error = %v", err)
	}
	var serverWS *websocket.Conn
	select {
	case serverWS = <-serverConnCh:
	case <-time.After(2 * time.Second):
		_ = clientWS.CloseNow()
		srv.Close()
		t.Fatal("timed out waiting for server websocket")
	}
	connCtx, connCancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		connCancel()
		_ = serverWS.CloseNow()
		_ = clientWS.CloseNow()
		srv.Close()
	})
	return &connection{
		hub:       hub,
		agentID:   agentID,
		agentName: agentName,
		ws:        serverWS,
		ctx:       connCtx,
		cancel:    connCancel,
		ready:     make(chan struct{}),
	}
}

func assertNotReady(t *testing.T, conn *connection) {
	t.Helper()
	if conn.online.Load() {
		t.Fatal("connection unexpectedly marked online")
	}
	select {
	case <-conn.ready:
		t.Fatal("connection ready channel unexpectedly closed")
	default:
	}
}

func TestTryMarkReadyGuardsPostAckRace(t *testing.T) {
	t.Parallel()
	t.Run("disconnect before markReady rejects readiness", func(t *testing.T) {
		logs := &lockedLogBuffer{}
		env := newHubEnv(t, func(cfg *Config) {
			cfg.Logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
		})
		conn := newTestConnection(t, env.hub, env.agent.ID, env.agent.Name)
		if _, ok := env.hub.registerConnection(conn, AgentMetadata{}); !ok {
			t.Fatal("registerConnection() = false, want true")
		}
		env.hub.DisconnectAgent(env.agent.ID, "heartbeat timeout")

		if env.hub.tryMarkReady(conn) {
			t.Fatal("tryMarkReady() = true after DisconnectAgent, want false")
		}
		assertNotReady(t, conn)
		raw := logs.String()
		if strings.Contains(raw, `"msg":"agent online"`) {
			t.Fatalf("unexpected agent online log:\n%s", raw)
		}
		if !strings.Contains(raw, `"msg":"agent handshake failed"`) {
			t.Fatalf("expected agent handshake failed log:\n%s", raw)
		}
	})

	t.Run("disconnecting flag blocks markReady until cleared", func(t *testing.T) {
		env := newHubEnv(t)
		conn := newTestConnection(t, env.hub, env.agent.ID, env.agent.Name)
		if _, ok := env.hub.registerConnection(conn, AgentMetadata{}); !ok {
			t.Fatal("registerConnection() = false, want true")
		}
		env.hub.mu.Lock()
		env.hub.disconnecting[env.agent.ID] = struct{}{}
		env.hub.mu.Unlock()

		if env.hub.tryMarkReady(conn) {
			t.Fatal("tryMarkReady() = true while agent disconnecting, want false")
		}
		assertNotReady(t, conn)

		env.hub.mu.Lock()
		delete(env.hub.disconnecting, env.agent.ID)
		env.hub.mu.Unlock()

		if !env.hub.tryMarkReady(conn) {
			t.Fatal("tryMarkReady() = false after disconnecting cleared, want true")
		}
		if !conn.online.Load() {
			t.Fatal("conn.online = false after tryMarkReady() = true")
		}
		select {
		case <-conn.ready:
		default:
			t.Fatal("conn.ready not closed after tryMarkReady() = true")
		}
		conn.cleanup("connection closed")
	})

	t.Run("replaced connection cannot markReady", func(t *testing.T) {
		env := newHubEnv(t)
		conn1 := newTestConnection(t, env.hub, env.agent.ID, env.agent.Name)
		conn2 := newTestConnection(t, env.hub, env.agent.ID, env.agent.Name)
		if _, ok := env.hub.registerConnection(conn1, AgentMetadata{}); !ok {
			t.Fatal("registerConnection(conn1) = false, want true")
		}
		old, ok := env.hub.registerConnection(conn2, AgentMetadata{})
		if !ok || old != conn1 {
			t.Fatalf("registerConnection(conn2) = (%p, %v), want (%p, true)", old, ok, conn1)
		}

		if env.hub.tryMarkReady(conn1) {
			t.Fatal("tryMarkReady(conn1) = true after replacement, want false")
		}
		assertNotReady(t, conn1)
		if !env.hub.tryMarkReady(conn2) {
			t.Fatal("tryMarkReady(conn2) = false, want true")
		}
		if !conn2.online.Load() {
			t.Fatal("conn2.online = false after tryMarkReady(conn2) = true")
		}
		conn1.cleanup("replaced by new connection")
		conn2.cleanup("connection closed")
	})

	t.Run("closed hub rejects markReady", func(t *testing.T) {
		env := newHubEnv(t)
		conn := newTestConnection(t, env.hub, env.agent.ID, env.agent.Name)
		if _, ok := env.hub.registerConnection(conn, AgentMetadata{}); !ok {
			t.Fatal("registerConnection() = false, want true")
		}
		env.hub.Close()

		if env.hub.tryMarkReady(conn) {
			t.Fatal("tryMarkReady() = true after Close, want false")
		}
		assertNotReady(t, conn)
	})
}
