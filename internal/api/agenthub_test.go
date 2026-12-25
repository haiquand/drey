package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/store"
)

type apiHubEnv struct {
	*testEnv
	hub       *agenthub.Hub
	ephemeral *restserver.EphemeralTokenStore
	http      *httptest.Server
}

func newAPIHubEnv(t *testing.T, mutate ...func(*Config)) *apiHubEnv {
	t.Helper()
	ephemeral := restserver.NewEphemeralTokenStore()
	var hub *agenthub.Hub
	extra := append([]func(*Config){}, mutate...)
	extra = append(extra, func(cfg *Config) {
		h, err := agenthub.New(agenthub.Config{
			Store:         cfg.Store,
			EventBus:      cfg.Events,
			Ephemeral:     ephemeral,
			Locker:        core.NewRepoLocker(),
			ServerVersion: "test-version",
			Logger:        cfg.Logger,
		})
		if err != nil {
			t.Fatalf("agenthub.New() error = %v", err)
		}
		hub = h
		cfg.AgentHub = h
	})
	env := newTestEnv(t, extra...)
	server := httptest.NewServer(env.server.Router())
	t.Cleanup(func() {
		hub.Close()
		server.Close()
	})
	return &apiHubEnv{testEnv: env, hub: hub, ephemeral: ephemeral, http: server}
}

func (e *apiHubEnv) createAgentViaAPI(name string) (agentResponse, string) {
	e.t.Helper()
	rec := e.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": name})
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create agent status = %d: %s", rec.Code, rec.Body.String())
	}
	var agent agentResponse
	decodeBody(e.t, rec, &agent)
	return agent, agent.Token
}

func (e *apiHubEnv) dialAgent(token string) *websocket.Conn {
	e.t.Helper()
	wsURL := "ws" + strings.TrimPrefix(e.http.URL, "http") + "/api/v1/agents/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		e.t.Fatalf("websocket.Dial() error = %v status = %d", err, status)
	}
	frame, err := agentproto.NewFrame(agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "api-edge", OS: "linux", Arch: "amd64", Version: "2.0.0",
		Capabilities: []string{"restic.backup"},
	})
	if err != nil {
		e.t.Fatalf("NewFrame(hello): %v", err)
	}
	data, _ := agentproto.Encode(frame)
	writeCtx, writeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer writeCancel()
	if err := conn.Write(writeCtx, websocket.MessageText, data); err != nil {
		e.t.Fatalf("write hello: %v", err)
	}
	readCtx, readCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer readCancel()
	_, ackData, err := conn.Read(readCtx)
	if err != nil {
		e.t.Fatalf("read hello_ack: %v", err)
	}
	ack, err := agentproto.Decode(ackData)
	if err != nil || ack.Type != agentproto.FrameHelloAck {
		e.t.Fatalf("hello_ack = %v err=%v", ack, err)
	}
	return conn
}

func (e *apiHubEnv) writeAgentFrame(conn *websocket.Conn, typ agentproto.FrameType, payload any) {
	e.t.Helper()
	frame, err := agentproto.NewFrame(typ, payload)
	if err != nil {
		e.t.Fatalf("NewFrame(%s): %v", typ, err)
	}
	data, _ := agentproto.Encode(frame)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		e.t.Fatalf("write %s: %v", typ, err)
	}
}

func (e *apiHubEnv) readAgentFrame(conn *websocket.Conn) *agentproto.Frame {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		e.t.Fatalf("read frame: %v", err)
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		e.t.Fatalf("decode frame: %v", err)
	}
	return frame
}

func TestAgentWebSocketReflectsOnlineStateAndRevokeKick(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	agent, token := env.createAgentViaAPI("ws-agent")

	// Empty state reports zero online agents.
	var state stateResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/state", nil), &state)
	if state.OnlineAgents != 0 {
		t.Fatalf("online_agents = %d, want 0", state.OnlineAgents)
	}

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	var listed agentListResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/agents", nil), &listed)
	if len(listed.Agents) != 1 || !listed.Agents[0].Online {
		t.Fatalf("agents after hello = %+v, want online", listed.Agents)
	}
	if listed.Agents[0].Hostname != "api-edge" || listed.Agents[0].OS != "linux" ||
		listed.Agents[0].Arch != "amd64" || listed.Agents[0].Version != "2.0.0" {
		t.Fatalf("live metadata = %+v", listed.Agents[0])
	}
	decodeBody(t, env.request(http.MethodGet, "/api/v1/state", nil), &state)
	if state.OnlineAgents != 1 {
		t.Fatalf("online_agents = %d, want 1", state.OnlineAgents)
	}

	revoked := env.request(http.MethodPost, "/api/v1/agents/"+agent.ID+"/revoke", nil)
	if revoked.Code != http.StatusOK {
		t.Fatalf("revoke status = %d: %s", revoked.Code, revoked.Body.String())
	}
	var got agentResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil), &got)
	if got.Online {
		t.Fatal("revoked agent still reports online")
	}
	decodeBody(t, env.request(http.MethodGet, "/api/v1/state", nil), &state)
	if state.OnlineAgents != 0 {
		t.Fatalf("online_agents after revoke = %d, want 0", state.OnlineAgents)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("active WebSocket was not closed by revoke")
	}
}

func TestAgentWebSocketBypassesOwnerAuthWithOwnToken(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	ownerToken := env.initializeOwner(t)
	agent, token := env.createAgentViaAPIWithOwner(t, "admin-ws-agent", ownerToken)
	_ = agent

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("state without owner auth status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", ownerToken); rec.Code != http.StatusOK {
		t.Fatalf("state with owner auth status = %d, want 200", rec.Code)
	}
}

func (e *apiHubEnv) createAgentViaAPIWithOwner(t *testing.T, name, ownerToken string) (agentResponse, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name})
	req, _ := http.NewRequest(http.MethodPost, e.http.URL+"/api/v1/agents", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", SessionCookieName+"="+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create agent request error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create agent status = %d", resp.StatusCode)
	}
	var agent agentResponse
	if err := json.NewDecoder(resp.Body).Decode(&agent); err != nil {
		t.Fatalf("decode agent: %v", err)
	}
	return agent, agent.Token
}

func TestAPIManualRemoteBackupDispatchCancelAndGrantGuard(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	repo := env.createRepositoryViaStore("remote-api-repo", "/srv/restic/remote-api", "remote-api-pw")
	agent, token := env.createAgentViaAPI("remote-node")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}
	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "remote-api-backup", "repo_id": repo.ID, "agent_id": agent.ID,
		"sources": []string{"/remote/data"},
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backup backupResponse
	decodeBody(t, backupRec, &backup)

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	runRec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if runRec.Code != http.StatusAccepted {
		t.Fatalf("start remote backup status = %d: %s", runRec.Code, runRec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, runRec, &accepted)
	if accepted.Status != string(store.RunStatusRunning) || !accepted.Cancelable || accepted.AgentID != agent.ID {
		t.Fatalf("accepted remote run = %+v", accepted)
	}

	dispatchFrame := env.readAgentFrame(conn)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RunID != accepted.ID || dispatch.RepoURL != "/rest/remote-api-repo/" {
		t.Fatalf("dispatch = %+v", dispatch)
	}
	if dispatch.RepoAuth == nil || !strings.HasPrefix(dispatch.RepoAuth.Token, "drey_ep_") {
		t.Fatalf("repo_auth = %+v", dispatch.RepoAuth)
	}
	if env.ephemeral.Len() != 1 {
		t.Fatalf("ephemeral tokens = %d, want 1", env.ephemeral.Len())
	}

	// Cancel through the HTTP API delivers run.cancel to the agent.
	cancelRec := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil)
	if cancelRec.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d: %s", cancelRec.Code, cancelRec.Body.String())
	}
	cancelFrame := env.readAgentFrame(conn)
	if cancelFrame.Type != agentproto.FrameRunCancel {
		t.Fatalf("cancel frame type = %q", cancelFrame.Type)
	}
	cancelPayload, err := agentproto.DecodePayload[agentproto.RunCancelPayload](cancelFrame)
	if err != nil || cancelPayload.RunID != accepted.ID {
		t.Fatalf("cancel payload = %+v err=%v", cancelPayload, err)
	}
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "canceled", ExitCode: -1, Error: "canceled",
	})
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCanceled, 5*time.Second)
	if run.Status != store.RunStatusCanceled {
		t.Fatalf("run status = %q, want canceled", run.Status)
	}
	if env.ephemeral.Len() != 0 {
		t.Fatalf("ephemeral tokens after cancel = %d, want 0", env.ephemeral.Len())
	}

	// A backup bound to an agent without a grant fails preflight immediately:
	// returns 403, leaves no running row, and persists a failed run with a
	// clear error message for run history / recent issues visibility.
	otherRepo := env.createRepositoryViaStore("ungranted-api-repo", "/srv/restic/ungranted-api", "pw")
	ungrantedBackup := env.createBackupViaStore("ungranted-backup", otherRepo, "/remote/data")
	if _, err := env.store.UpdateBackup(t.Context(), ungrantedBackup.ID, store.UpdateBackupParams{
		AgentID: &agent.ID,
	}); err != nil {
		t.Fatalf("UpdateBackup(agent) error = %v", err)
	}
	before, _ := env.store.ListRunsByBackup(t.Context(), ungrantedBackup.ID)
	rejected := env.request(http.MethodPost, "/api/v1/backups/"+ungrantedBackup.ID+"/backup", nil)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("ungranted dispatch status = %d, want 403: %s", rejected.Code, rejected.Body.String())
	}
	after, _ := env.store.ListRunsByBackup(t.Context(), ungrantedBackup.ID)
	if len(after) != len(before)+1 {
		t.Fatalf("ungranted dispatch created %d run rows, want 1 failed preflight run", len(after)-len(before))
	}
	if after[0].Status != store.RunStatusFailed || !strings.Contains(after[0].ErrorMsg, "not authorized") {
		t.Fatalf("preflight run = %+v, want failed with 'not authorized'", after[0])
	}
	if strings.Contains(after[0].ErrorMsg, token) {
		t.Fatalf("preflight run error leaked agent token: %s", after[0].ErrorMsg)
	}
}

func TestAPIRemoteBackupRunLogPersistedAndSanitized(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newAPIHubEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	const password = "remote-log-repo-pw"
	repo := env.createRepositoryViaStore("remote-log-repo", "/srv/restic/remote-log", password)
	agent, token := env.createAgentViaAPI("remote-log-agent")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}
	backup := env.createBackupViaStore("remote-log-backup", repo, "/remote/data")
	if _, err := env.store.UpdateBackup(t.Context(), backup.ID, store.UpdateBackupParams{AgentID: &agent.ID}); err != nil {
		t.Fatalf("UpdateBackup(agent) error = %v", err)
	}

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start remote backup status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	dispatchFrame := env.readAgentFrame(conn)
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
	large := strings.Repeat("x", store.RunLogSizeWarnThreshold+1024)
	output := "remote backup started\npassword=" + password + " token=" + dispatch.RepoAuth.Token + "\n" + large + "\nremote backup finished\n"
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-remote-log",
		Output: output,
	})
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)

	var body runLogResponse
	deadline := time.Now().Add(2 * time.Second)
	for {
		logRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/log", nil)
		if logRec.Code != http.StatusOK {
			t.Fatalf("log status = %d: %s", logRec.Code, logRec.Body.String())
		}
		decodeBody(t, logRec, &body)
		if body.Available || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !body.Available || body.RunID != run.ID {
		t.Fatalf("remote run log = %+v, want available", body)
	}
	if !strings.HasPrefix(body.Content, "remote backup started") || !strings.HasSuffix(body.Content, "remote backup finished\n") {
		t.Fatalf("remote run log lost output: %q", body.Content)
	}
	if strings.Contains(body.Content, password) || strings.Contains(body.Content, dispatch.RepoAuth.Token) {
		t.Fatalf("remote run log leaked secrets: %q", body.Content)
	}
	if !strings.Contains(body.Content, "***") {
		t.Fatalf("remote run log missing redaction marker: %q", body.Content)
	}
	if body.SizeBytes <= store.RunLogSizeWarnThreshold || body.SizeBytes != len([]byte(body.Content)) {
		t.Fatalf("remote run log size = %d, want full %d+ byte sanitized content", body.SizeBytes, store.RunLogSizeWarnThreshold)
	}
	warnDeadline := time.Now().Add(time.Second)
	for !strings.Contains(logs.String(), `msg="run log exceeds 256KB threshold"`) && time.Now().Before(warnDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	logged := logs.String()
	if !strings.Contains(logged, `msg="run log exceeds 256KB threshold"`) ||
		!strings.Contains(logged, "run_id="+run.ID) || !strings.Contains(logged, "backup_id="+backup.ID) {
		t.Fatalf("remote run log warning missing from logs: %s", logged)
	}
}

func TestAPIRemoteBackupRunLogOlderAgentWithoutOutput(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	repo := env.createRepositoryViaStore("remote-old-repo", "/srv/restic/remote-old", "old-pw")
	agent, token := env.createAgentViaAPI("remote-old-agent")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}
	backup := env.createBackupViaStore("remote-old-backup", repo, "/remote/data")
	if _, err := env.store.UpdateBackup(t.Context(), backup.ID, store.UpdateBackupParams{AgentID: &agent.ID}); err != nil {
		t.Fatalf("UpdateBackup(agent) error = %v", err)
	}

	conn := env.dialAgent(token)
	defer conn.CloseNow()

	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start remote backup status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	if frame := env.readAgentFrame(conn); frame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame type = %q", frame.Type)
	}
	// Older Agent result payload without the output field must still complete.
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-old",
	})
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	logRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/log", nil)
	if logRec.Code != http.StatusOK {
		t.Fatalf("log status = %d: %s", logRec.Code, logRec.Body.String())
	}
	var body runLogResponse
	decodeBody(t, logRec, &body)
	if body.Available || body.Content != "" || body.SizeBytes != 0 {
		t.Fatalf("old agent log body = %+v, want unavailable empty log", body)
	}
}

func TestDeleteOnlineAgentDisconnectsWebSocket(t *testing.T) {
	t.Parallel()
	env := newAPIHubEnv(t)
	agent, token := env.createAgentViaAPI("delete-ws-agent")
	conn := env.dialAgent(token)
	defer conn.CloseNow()
	if env.hub.OnlineCount() != 1 {
		t.Fatalf("OnlineCount() = %d, want 1", env.hub.OnlineCount())
	}

	rec := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if env.hub.IsOnline(agent.ID) || env.hub.OnlineCount() != 0 {
		t.Fatalf("deleted agent still connected: online=%v count=%d", env.hub.IsOnline(agent.ID), env.hub.OnlineCount())
	}
	if _, ok := env.hub.AgentMetadata(agent.ID); ok {
		t.Fatal("deleted agent metadata was not cleared")
	}
	var state stateResponse
	decodeBody(t, env.request(http.MethodGet, "/api/v1/state", nil), &state)
	if state.OnlineAgents != 0 {
		t.Fatalf("online_agents = %d, want 0", state.OnlineAgents)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("active WebSocket was not closed by agent delete")
	}
}

func installAPIRunLogInsertFailure(t *testing.T, st *store.Store) {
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

func TestAPIRemoteBackupPersistFailureSurfacesErrorAndKeepsRunRunning(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newAPIHubEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	const password = "remote-persist-fail-pw"
	repo := env.createRepositoryViaStore("remote-persist-fail-repo", "/srv/restic/remote-persist-fail", password)
	agent, token := env.createAgentViaAPI("remote-persist-fail-agent")
	if rec := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}
	backup := env.createBackupViaStore("remote-persist-fail-backup", repo, "/remote/data")
	if _, err := env.store.UpdateBackup(t.Context(), backup.ID, store.UpdateBackupParams{AgentID: &agent.ID}); err != nil {
		t.Fatalf("UpdateBackup(agent) error = %v", err)
	}

	env.server.SnapshotCache().Set(repo.ID, core.SnapshotCacheEntry{Count: 7})
	generationBefore := env.server.SnapshotCache().Generation(repo.ID)

	conn := env.dialAgent(token)
	defer conn.CloseNow()
	sub := env.events.SubscribeRun(t.Context(), "", 16)
	defer sub.Close()

	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start remote backup status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)

	dispatchFrame := env.readAgentFrame(conn)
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
	installAPIRunLogInsertFailure(t, env.store)
	env.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: accepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-unpersisted",
		Output: "remote backup finished password=" + password + " token=" + dispatch.RepoAuth.Token,
	})

	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(logs.String(), "remote run persistence failed") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	logged := logs.String()
	if !strings.Contains(logged, "remote run persistence failed") ||
		!strings.Contains(logged, "run_id="+accepted.ID) {
		t.Fatalf("persistence failure not logged with run id: %s", logged)
	}
	if strings.Contains(logged, password) || strings.Contains(logged, dispatch.RepoAuth.Token) {
		t.Fatalf("logs leaked secrets: %s", logged)
	}

	run, err := env.store.GetRun(t.Context(), accepted.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != store.RunStatusRunning || run.FinishedAt != nil || run.SnapshotID != "" {
		t.Fatalf("stored run after failed persistence = %+v, want running", run)
	}
	if _, err := env.store.GetRunLog(t.Context(), accepted.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRunLog() error = %v, want ErrNotFound", err)
	}
	if gen := env.server.SnapshotCache().Generation(repo.ID); gen != generationBefore {
		t.Fatalf("snapshot cache generation = %d, want %d (no invalidation)", gen, generationBefore)
	}
	if entry, ok := env.server.SnapshotCache().Get(repo.ID); !ok || entry.Count != 7 {
		t.Fatalf("snapshot cache entry = %+v, %v, want preserved count 7", entry, ok)
	}

	// SSE must never receive a false terminal event for a run whose terminal
	// state was not persisted.
	quiet := time.After(150 * time.Millisecond)
	for done := false; !done; {
		select {
		case ev := <-sub.C():
			if ev.RunID == accepted.ID && (ev.Type == core.EventRunCompleted || ev.Type == core.EventRunFailed) {
				t.Fatalf("terminal event published without persisted run/log: %+v", ev)
			}
		case <-quiet:
			done = true
		}
	}
}
