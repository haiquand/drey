package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/haiquand/drey/internal/agenthub"
	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
)

type remoteJobLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *remoteJobLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *remoteJobLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type remoteJobLogEnv struct {
	t          *testing.T
	ctx        context.Context
	st         *store.Store
	server     *httptest.Server
	logs       *remoteJobLogBuffer
	repo       *store.Repository
	agent      *store.Agent
	backup     *store.Backup
	job        *store.Job
	conn       *websocket.Conn
	password   string
	agentToken string
}

func newRemoteJobLogEnv(t *testing.T) *remoteJobLogEnv {
	t.Helper()
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st := storetest.OpenContext(t, ctx, store.WithSecretKey(key))

	const password = "remote-job-log-repo-password"
	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:     "remote-job-log-repo",
		Type:     store.RepoTypeLocal,
		Location: filepath.Join(t.TempDir(), "restic-repo"),
		Origin:   store.RepoOriginInit,
		Password: []byte(password),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	agent, agentToken, err := st.CreateAgent(ctx, store.CreateAgentParams{Name: "remote-job-log-agent"})
	if err != nil {
		t.Fatalf("CreateAgent() error = %v", err)
	}
	if _, err := st.UpsertGrant(ctx, store.UpsertGrantParams{
		AgentID: agent.ID, RepoID: repo.ID, Permission: store.GrantPermissionAppendOnly,
	}); err != nil {
		t.Fatalf("UpsertGrant() error = %v", err)
	}
	source, err := st.CreateSource(ctx, store.CreateSourceParams{
		Name: "remote-job-log-source", Paths: []string{"/remote/data"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	backup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name: "remote-job-log-backup", RepoID: repo.ID, AgentID: agent.ID,
		SourceID: source.ID, Sources: source.Paths,
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}
	job, err := st.CreateJob(ctx, store.CreateJobParams{
		Name: "remote-job-log-job", Mode: store.JobModeGraph,
		Definition: map[string]any{"steps": []any{
			map[string]any{
				"id": "backup", "action": "backup",
				"params": map[string]any{"backup_id": backup.ID},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}

	bus := core.NewEventBus()
	t.Cleanup(bus.Close)
	locker := core.NewRepoLocker()
	ephemeral := restserver.NewEphemeralTokenStore()
	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator:  restserver.NewChainAuthenticator(ephemeral, adapter),
		Repositories:   adapter,
		HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("restserver.New() error = %v", err)
	}
	runner := core.NewRunner(core.RunnerConfig{EventBus: bus, Locker: locker})
	snapshotCache := core.NewSnapshotCache(core.DefaultSnapshotCacheTTL, time.Now)
	logs := &remoteJobLogBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	hub, err := agenthub.New(agenthub.Config{
		Store: st, EventBus: bus, Ephemeral: ephemeral, Locker: locker,
		ServerVersion: "test-version", Logger: logger,
		SnapshotInvalidator: func(repoID string) { snapshotCache.Delete(repoID) },
	})
	if err != nil {
		t.Fatalf("agenthub.New() error = %v", err)
	}
	deps, err := newM3DependenciesWithGitOps(st, runner, bus, restHandler, "", "", false, logger, hub, snapshotCache, "", "")
	if err != nil {
		hub.Close()
		t.Fatalf("newM3DependenciesWithGitOps() error = %v", err)
	}
	t.Cleanup(func() {
		_ = deps.runtime.Close(context.Background())
		_ = deps.scheduler.Stop(context.Background())
		_ = deps.hooks.Close()
		deps.apiServer.Close()
		hub.Close()
	})
	server := httptest.NewServer(newMux(deps.apiServer.Router(), restHandler, http.NotFoundHandler()))
	t.Cleanup(server.Close)

	conn := dialRemoteJobAgent(t, server.URL, agentToken)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return &remoteJobLogEnv{
		t: t, ctx: ctx, st: st, server: server, logs: logs,
		repo: repo, agent: agent, backup: backup, job: job,
		conn: conn, password: password, agentToken: agentToken,
	}
}

func dialRemoteJobAgent(t *testing.T, serverURL, token string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/v1/agents/ws"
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
		t.Fatalf("websocket.Dial() error = %v status = %d", err, status)
	}
	writeRemoteJobAgentFrame(t, conn, agentproto.FrameHello, agentproto.HelloPayload{
		Hostname: "job-edge", OS: "linux", Arch: "amd64", Version: "2.0.0",
		Capabilities: []string{"restic.backup"},
	})
	if ack := readRemoteJobAgentFrame(t, conn); ack.Type != agentproto.FrameHelloAck {
		t.Fatalf("hello ack frame type = %q", ack.Type)
	}
	return conn
}

func writeRemoteJobAgentFrame(t *testing.T, conn *websocket.Conn, typ agentproto.FrameType, payload any) {
	t.Helper()
	frame, err := agentproto.NewFrame(typ, payload)
	if err != nil {
		t.Fatalf("NewFrame(%s): %v", typ, err)
	}
	data, err := agentproto.Encode(frame)
	if err != nil {
		t.Fatalf("Encode(%s): %v", typ, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("Write(%s): %v", typ, err)
	}
}

func readRemoteJobAgentFrame(t *testing.T, conn *websocket.Conn) *agentproto.Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("Read(): %v", err)
	}
	frame, err := agentproto.Decode(data)
	if err != nil {
		t.Fatalf("Decode(): %v", err)
	}
	return frame
}

func (e *remoteJobLogEnv) startJobAndReadDispatch() agentproto.RunDispatchPayload {
	e.t.Helper()
	resp, err := http.Post(e.server.URL+"/api/v1/jobs/"+e.job.ID+"/run", "application/json", nil)
	if err != nil {
		e.t.Fatalf("POST job run error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("POST job run status = %d: %s", resp.StatusCode, body)
	}
	dispatchFrame := readRemoteJobAgentFrame(e.t, e.conn)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		e.t.Fatalf("dispatch frame type = %q", dispatchFrame.Type)
	}
	dispatch, err := agentproto.DecodePayload[agentproto.RunDispatchPayload](dispatchFrame)
	if err != nil {
		e.t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.RepoAuth == nil || !strings.HasPrefix(dispatch.RepoAuth.Token, "drey_ep_") {
		e.t.Fatalf("dispatch repo_auth = %+v, want ephemeral token", dispatch.RepoAuth)
	}
	return dispatch
}

func (e *remoteJobLogEnv) waitJobRun(want store.JobRunStatus) *store.JobRun {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var run *store.JobRun
	for {
		runs, err := e.st.ListJobRuns(e.ctx, 10)
		if err != nil {
			e.t.Fatalf("ListJobRuns() error = %v", err)
		}
		for i := range runs {
			if runs[i].JobID != nil && *runs[i].JobID == e.job.ID {
				run = &runs[i]
				break
			}
		}
		if run != nil && run.Status == want {
			return run
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job run = %+v, want status %q", run, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *remoteJobLogEnv) runLogForJobStep(run *store.JobRun) (runID string, body struct {
	RunID     string `json:"run_id"`
	Content   string `json:"content"`
	SizeBytes int    `json:"size_bytes"`
	Available bool   `json:"available"`
}) {
	e.t.Helper()
	steps, err := e.st.ListJobStepRuns(e.ctx, run.ID)
	if err != nil {
		e.t.Fatalf("ListJobStepRuns() error = %v", err)
	}
	for i := range steps {
		if steps[i].RunID != nil && *steps[i].RunID != "" {
			runID = *steps[i].RunID
			break
		}
	}
	if runID == "" {
		e.t.Fatalf("job steps = %+v, want linked backup run", steps)
	}
	resp, err := http.Get(e.server.URL + "/api/v1/runs/" + runID + "/log")
	if err != nil {
		e.t.Fatalf("GET run log error = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("GET run log status = %d: %s", resp.StatusCode, payload)
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		e.t.Fatalf("decode run log: %v", err)
	}
	return runID, body
}

func TestRemoteJobStepPersistsRunLogSecretFreeAndWarns(t *testing.T) {
	t.Parallel()
	env := newRemoteJobLogEnv(t)
	dispatch := env.startJobAndReadDispatch()

	large := strings.Repeat("x", store.RunLogSizeWarnThreshold+1024)
	output := "remote job backup started\npassword=" + env.password + " token=" + dispatch.RepoAuth.Token +
		"\n" + large + "\nremote job backup finished\n"
	writeRemoteJobAgentFrame(t, env.conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: dispatch.RunID, Status: "completed", ExitCode: 0,
		SnapshotID: "snap-remote-job-log", Output: output,
	})
	jobRun := env.waitJobRun(store.JobRunCompleted)

	runID, body := env.runLogForJobStep(jobRun)
	if !body.Available || body.RunID != runID {
		t.Fatalf("remote job run log = %+v, want available for %s", body, runID)
	}
	if body.Content == "" || !strings.HasPrefix(body.Content, "remote job backup started") ||
		!strings.HasSuffix(body.Content, "remote job backup finished\n") {
		t.Fatalf("remote job run log lost output: %q", body.Content)
	}
	if strings.Contains(body.Content, env.password) || strings.Contains(body.Content, dispatch.RepoAuth.Token) {
		t.Fatalf("remote job run log leaked secrets: %q", body.Content)
	}
	if !strings.Contains(body.Content, "***") {
		t.Fatalf("remote job run log missing redaction marker: %q", body.Content)
	}
	if body.SizeBytes <= store.RunLogSizeWarnThreshold || body.SizeBytes != len([]byte(body.Content)) {
		t.Fatalf("remote job run log size = %d, want full content of %d bytes", body.SizeBytes, len([]byte(body.Content)))
	}
	warnDeadline := time.Now().Add(time.Second)
	for !strings.Contains(env.logs.String(), `msg="run log exceeds 256KB threshold"`) && time.Now().Before(warnDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	logged := env.logs.String()
	if !strings.Contains(logged, `msg="run log exceeds 256KB threshold"`) ||
		!strings.Contains(logged, "run_id="+runID) ||
		!strings.Contains(logged, "backup_id="+env.backup.ID) ||
		!strings.Contains(logged, fmt.Sprintf("bytes=%d", body.SizeBytes)) {
		t.Fatalf("remote job run log warning missing from logs: %s", logged)
	}
}

func TestRemoteJobStepRunLogFallsBackToSanitizedError(t *testing.T) {
	t.Parallel()
	env := newRemoteJobLogEnv(t)
	dispatch := env.startJobAndReadDispatch()

	writeRemoteJobAgentFrame(t, env.conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: dispatch.RunID, Status: "failed", ExitCode: 1,
		Error: "remote backup failed password=" + env.password + " token=" + dispatch.RepoAuth.Token,
	})
	jobRun := env.waitJobRun(store.JobRunFailed)

	_, body := env.runLogForJobStep(jobRun)
	if !body.Available || body.Content == "" {
		t.Fatalf("remote job failed run log = %+v, want available error output", body)
	}
	if !strings.Contains(body.Content, "remote backup failed") || !strings.Contains(body.Content, "***") {
		t.Fatalf("remote job failed run log = %q, want sanitized error message", body.Content)
	}
	if strings.Contains(body.Content, env.password) || strings.Contains(body.Content, dispatch.RepoAuth.Token) {
		t.Fatalf("remote job failed run log leaked secrets: %q", body.Content)
	}
}

func installRemoteJobRunLogFailure(t *testing.T, st *store.Store) {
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

func TestRemoteJobStepFailsWhenRunLogPersistenceFails(t *testing.T) {
	t.Parallel()
	env := newRemoteJobLogEnv(t)
	dispatch := env.startJobAndReadDispatch()
	installRemoteJobRunLogFailure(t, env.st)

	writeRemoteJobAgentFrame(t, env.conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: dispatch.RunID, Status: "completed", ExitCode: 0,
		SnapshotID: "snap-unpersisted-log",
		Output: "remote job backup finished password=" + env.password +
			" token=" + dispatch.RepoAuth.Token,
	})
	jobRun := env.waitJobRun(store.JobRunFailed)

	steps, err := env.st.ListJobStepRuns(env.ctx, jobRun.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("job steps = %+v, %v, want 1", steps, err)
	}
	step := steps[0]
	if step.Status != store.JobStepFailed {
		t.Fatalf("job step status = %q, want failed", step.Status)
	}
	if !strings.Contains(step.ErrorMsg, "run log persistence failed") ||
		!strings.Contains(step.ErrorMsg, dispatch.RunID) {
		t.Fatalf("job step error = %q, want persistence failure and run id", step.ErrorMsg)
	}
	if strings.Contains(step.ErrorMsg, env.password) || strings.Contains(step.ErrorMsg, dispatch.RepoAuth.Token) {
		t.Fatalf("job step error leaked secrets: %q", step.ErrorMsg)
	}
	if step.RunID == nil || *step.RunID != dispatch.RunID {
		t.Fatalf("job step linked run = %v, want %q", step.RunID, dispatch.RunID)
	}
	run, err := env.st.GetRun(env.ctx, dispatch.RunID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != store.RunStatusRunning || run.FinishedAt != nil || run.SnapshotID != "" {
		t.Fatalf("stored run after failed persistence = %+v, want running", run)
	}
	if run.SourceName != "remote-job-log-source" {
		t.Fatalf("remote job step run SourceName = %q, want %q", run.SourceName, "remote-job-log-source")
	}
	if _, err := env.st.GetRunLog(env.ctx, dispatch.RunID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRunLog() error = %v, want ErrNotFound", err)
	}
	logged := env.logs.String()
	if !strings.Contains(logged, "run log persistence failed") ||
		!strings.Contains(logged, "run_id="+dispatch.RunID) {
		t.Fatalf("persistence failure not logged with run id: %s", logged)
	}
	if strings.Contains(logged, env.password) || strings.Contains(logged, dispatch.RepoAuth.Token) {
		t.Fatalf("logs leaked secrets: %s", logged)
	}
}
