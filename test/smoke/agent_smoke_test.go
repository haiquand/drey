//go:build smoke

package smoke

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The types below mirror the public /api/v1 JSON contract for remote Agent
// smoke coverage. They are declared locally so the test remains a black-box
// process-level test.

type smokeAgent struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	TokenPrefix      string     `json:"token_prefix"`
	TokenFingerprint string     `json:"token_fingerprint"`
	Masked           string     `json:"masked"`
	Hostname         string     `json:"hostname"`
	OS               string     `json:"os"`
	Arch             string     `json:"arch"`
	Version          string     `json:"version"`
	Online           bool       `json:"online"`
	LastSeenAt       *time.Time `json:"last_seen_at,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	GrantedRepoCount int        `json:"granted_repo_count"`
	Token            string     `json:"token,omitempty"`
}

type smokeAgentList struct {
	Agents []smokeAgent `json:"agents"`
}

type smokeGrant struct {
	ID         string `json:"id"`
	AgentID    string `json:"agent_id"`
	RepoID     string `json:"repo_id"`
	Permission string `json:"permission"`
}

type smokeGrantList struct {
	Grants []smokeGrant `json:"grants"`
}

type smokeRun struct {
	ID         string          `json:"id"`
	BackupID   *string         `json:"backup_id,omitempty"`
	RepoID     string          `json:"repo_id"`
	AgentID    string          `json:"agent_id,omitempty"`
	Operation  string          `json:"operation"`
	Status     string          `json:"status"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Summary    json.RawMessage `json:"summary"`
	Error      string          `json:"error,omitempty"`
	Cancelable bool            `json:"cancelable"`
}

type smokeStateAgentCount struct {
	OnlineAgents int `json:"online_agents"`
}

type smokeRunList struct {
	Runs []smokeRun `json:"runs"`
}

type smokeBackup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	RepoID   string   `json:"repo_id"`
	AgentID  string   `json:"agent_id,omitempty"`
	Sources  []string `json:"sources"`
	Excludes []string `json:"excludes"`
}

// agentProcess drives a real bin/drey-agent subprocess.
type agentProcess struct {
	t      *testing.T
	token  string
	cmd    *exec.Cmd
	logs   *syncBuffer
	exited chan struct{}

	exitMu     sync.Mutex
	exitedFlag bool
	stopOnce   sync.Once
}

func startDreyAgent(t *testing.T, server *serverProcess, token, resticBin string, extraEnv ...string) *agentProcess {
	t.Helper()
	root := repositoryRoot(t)
	bin := filepath.Join(root, "bin", "drey-agent")
	info, err := os.Stat(bin)
	if err != nil || info.IsDir() {
		t.Fatalf("compiled agent %q is missing; run `make build-agent` or `make smoke-test` first", bin)
	}

	workDir := t.TempDir()
	homeDir := filepath.Join(workDir, "home")
	cacheDir := filepath.Join(workDir, "restic-cache")
	for _, dir := range []string{homeDir, cacheDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}

	logs := &syncBuffer{}
	args := []string{
		"--server", server.baseURL,
		"--token", token,
		"--restic-bin", resticBin,
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = root
	agentEnv := []string{
		"HOME=" + homeDir,
		"RESTIC_CACHE_DIR=" + cacheDir,
	}
	agentEnv = append(agentEnv, extraEnv...)
	cmd.Env = append(filteredEnv("DREY_", "RESTIC_", "HOME"), agentEnv...)
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start drey-agent: %v", err)
	}

	p := &agentProcess{
		t:      t,
		token:  token,
		cmd:    cmd,
		logs:   logs,
		exited: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		p.exitMu.Lock()
		p.exitedFlag = true
		p.exitMu.Unlock()
		close(p.exited)
	}()
	t.Cleanup(p.stop)
	return p
}

func (p *agentProcess) hasExited() bool {
	p.exitMu.Lock()
	defer p.exitMu.Unlock()
	return p.exitedFlag
}

func (p *agentProcess) redactedLogs() string {
	if p == nil || p.logs == nil {
		return ""
	}
	out := p.logs.String()
	if p.token != "" {
		out = strings.ReplaceAll(out, p.token, "***")
	}
	return out
}

func (p *agentProcess) killHard() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
	}
}

func (p *agentProcess) stop() {
	p.stopOnce.Do(func() {
		if p.cmd == nil || p.cmd.Process == nil {
			return
		}
		if p.hasExited() {
			if p.t.Failed() {
				p.t.Logf("drey-agent logs:\n%s", p.redactedLogs())
			}
			return
		}
		_ = p.cmd.Process.Signal(os.Interrupt)
		select {
		case <-p.exited:
		case <-time.After(10 * time.Second):
			_ = p.cmd.Process.Kill()
			select {
			case <-p.exited:
			case <-time.After(5 * time.Second):
			}
		}
		if p.t.Failed() {
			p.t.Logf("drey-agent logs:\n%s", p.redactedLogs())
		}
	})
}

func createSmokeAgent(t *testing.T, server *serverProcess, name string) (smokeAgent, string) {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/agents", map[string]any{"name": name})
	requireStatus(t, res, http.StatusCreated)
	var created smokeAgent
	res.decode(t, &created)
	if created.ID == "" {
		t.Fatal("created agent has an empty id")
	}
	if !strings.HasPrefix(created.Token, "drey_ag_") {
		t.Fatal("created agent response did not include a one-time drey_ag_ token")
	}
	listed := listSmokeAgents(t, server)
	for _, item := range listed {
		if item.ID == created.ID && item.Token != "" {
			t.Fatal("GET /api/v1/agents leaked the plaintext agent token")
		}
	}
	return created, created.Token
}

func listSmokeAgents(t *testing.T, server *serverProcess) []smokeAgent {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/agents", nil)
	requireStatus(t, res, http.StatusOK)
	var listed smokeAgentList
	res.decode(t, &listed)
	return listed.Agents
}

func waitForAgentOnline(t *testing.T, server *serverProcess, agentID string, proc *agentProcess) smokeAgent {
	t.Helper()
	deadline := time.Now().Add(asyncTimeout)
	for time.Now().Before(deadline) {
		if proc != nil && proc.hasExited() {
			t.Fatalf("drey-agent exited before coming online\nlogs:\n%s", proc.redactedLogs())
		}
		for _, item := range listSmokeAgents(t, server) {
			if item.ID == agentID && item.Online {
				return item
			}
		}
		time.Sleep(pollInterval)
	}
	logs := ""
	if proc != nil {
		logs = proc.redactedLogs()
	}
	t.Fatalf("agent %s did not become online within %s\nagent logs:\n%s", agentID, asyncTimeout, logs)
	return smokeAgent{}
}

func waitForAgentOffline(t *testing.T, server *serverProcess, agentID string) {
	t.Helper()
	deadline := time.Now().Add(asyncTimeout)
	for time.Now().Before(deadline) {
		for _, item := range listSmokeAgents(t, server) {
			if item.ID == agentID && !item.Online {
				return
			}
		}
		time.Sleep(pollInterval)
	}
	t.Fatalf("agent %s did not become offline within %s", agentID, asyncTimeout)
}

func getSmokeRun(t *testing.T, server *serverProcess, runID string) smokeRun {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(runID), nil)
	requireStatus(t, res, http.StatusOK)
	var result smokeRun
	res.decode(t, &result)
	return result
}

func createSmokeRepo(t *testing.T, server *serverProcess, name string) repository {
	t.Helper()
	location := filepath.Join(server.dataDir, "restic-repos", name)
	res := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     name,
		"type":     "local",
		"location": location,
		"origin":   "init",
		"password": smokeRepoPassword,
	})
	requireStatus(t, res, http.StatusCreated)
	var repo repository
	res.decode(t, &repo)
	if repo.ID == "" {
		t.Fatal("created repository has an empty id")
	}
	return repo
}

func localResticSnapshotCount(t *testing.T, server *serverProcess, repoLocation string) int {
	t.Helper()
	output := strings.TrimSpace(runRestic(t, server.resticBin, repoLocation, resticCLIEnv(t), "snapshots", "--json"))
	if output == "" {
		return 0
	}
	var snapshots []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(output), &snapshots); err != nil {
		t.Fatalf("parse restic snapshots JSON: %v", err)
	}
	return len(snapshots)
}

func terminalFrameCount(frames []sseFrame) int {
	count := 0
	for _, frame := range frames {
		switch frame.Event {
		case "run.completed", "run.failed", "run.canceled", "run.interrupted":
			count++
		}
	}
	return count
}

func TestDreyAgentSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	repo := createSmokeRepo(t, server, "smoke-agent-repo")
	agent, agentToken := createSmokeAgent(t, server, "smoke-agent")

	var proc *agentProcess
	sourceDir := filepath.Join(t.TempDir(), "agent-source")
	writeFile(t, filepath.Join(sourceDir, "alpha.txt"), "alpha from remote agent\n")
	writeFile(t, filepath.Join(sourceDir, "nested", "beta.txt"), "beta from remote agent\n")

	var remoteBackup smokeBackup

	t.Run("connect, unauthorized rejection, grant and real remote backup", func(t *testing.T) {
		proc = startDreyAgent(t, server, agentToken, resticBin)
		online := waitForAgentOnline(t, server, agent.ID, proc)
		if online.Hostname == "" || online.OS == "" || online.Arch == "" || online.Version == "" {
			t.Fatalf("online agent metadata incomplete: host=%q os=%q arch=%q version=%q",
				online.Hostname, online.OS, online.Arch, online.Version)
		}

		// GET /api/v1/state must expose the online agent count.
		stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
		requireStatus(t, stateRes, http.StatusOK)
		var agentState smokeStateAgentCount
		stateRes.decode(t, &agentState)
		if agentState.OnlineAgents < 1 {
			t.Fatalf("state online_agents = %d, want >= 1", agentState.OnlineAgents)
		}

		createRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":     "smoke-agent-remote-backup",
			"repo_id":  repo.ID,
			"agent_id": agent.ID,
			"sources":  []string{sourceDir},
			"tags":     []string{"remote-smoke"},
		})
		requireStatus(t, createRes, http.StatusCreated)
		createRes.decode(t, &remoteBackup)
		if remoteBackup.ID == "" || remoteBackup.AgentID != agent.ID {
			t.Fatalf("remote backup response = id %q agent_id %q", remoteBackup.ID, remoteBackup.AgentID)
		}

		// Unauthorized: no repository grant exists yet. Dispatch must fail fast
		// with 403, persist a terminal failed run with a clear error message,
		// and write no snapshot.
		rejected := server.api(t, http.MethodPost, "/api/v1/backups/"+url.PathEscape(remoteBackup.ID)+"/backup", nil)
		requireStatus(t, rejected, http.StatusForbidden)
		requireBodyContains(t, rejected, "not authorized")
		if count := localResticSnapshotCount(t, server, repo.Location); count != 0 {
			t.Fatalf("unauthorized remote backup created %d restic snapshot(s), want 0", count)
		}
		runsRes := server.api(t, http.MethodGet, "/api/v1/runs?backup_id="+url.QueryEscape(remoteBackup.ID), nil)
		requireStatus(t, runsRes, http.StatusOK)
		var rejectedRuns smokeRunList
		runsRes.decode(t, &rejectedRuns)
		if len(rejectedRuns.Runs) != 1 || rejectedRuns.Runs[0].Status != "failed" || !strings.Contains(rejectedRuns.Runs[0].Error, "not authorized") {
			t.Fatalf("unauthorized remote backup runs = %+v, want 1 failed preflight run mentioning 'not authorized'", rejectedRuns.Runs)
		}
		if strings.Contains(rejectedRuns.Runs[0].Error, agentToken) {
			t.Fatalf("unauthorized preflight run leaked agent token")
		}

		// Grant append_only (default permission when the body omits permission).
		grantRes := server.api(t, http.MethodPut,
			"/api/v1/agents/"+url.PathEscape(agent.ID)+"/grants/"+url.PathEscape(repo.ID),
			map[string]any{})
		requireStatus(t, grantRes, http.StatusOK)
		var grant smokeGrant
		grantRes.decode(t, &grant)
		if grant.Permission != "append_only" || grant.AgentID != agent.ID || grant.RepoID != repo.ID {
			t.Fatalf("grant response = %+v, want append_only for agent/repo", grant)
		}

		accepted := startBackup(t, server, remoteBackup.ID)
		acceptedRun := getSmokeRun(t, server, accepted.ID)
		if acceptedRun.AgentID != agent.ID {
			t.Fatalf("accepted run agent_id = %q, want %q", acceptedRun.AgentID, agent.ID)
		}

		// Follow the live SSE stream and verify exactly one terminal event.
		frames := server.streamRunEvents(t, accepted.ID)
		requireTerminalEvent(t, frames, accepted.ID, "run.completed")
		terminals := terminalFrameCount(frames)
		if terminals != 1 {
			t.Fatalf("SSE stream delivered %d terminal events, want exactly 1", terminals)
		}
		nonTerminal := 0
		for _, frame := range frames {
			if frame.Event != "run.completed" && frame.Event != "run.failed" &&
				frame.Event != "run.canceled" && frame.Event != "run.interrupted" {
				nonTerminal++
			}
		}
		if nonTerminal == 0 {
			t.Fatal("SSE stream delivered no live non-terminal events for the remote backup")
		}

		completed := waitForRunTerminal(t, server, accepted.ID)
		requireCompletedRun(t, completed)
		completedRun := getSmokeRun(t, server, accepted.ID)
		if completedRun.Status != "completed" {
			t.Fatalf("remote run status = %q, want completed", completedRun.Status)
		}
		if completedRun.SnapshotID == "" {
			t.Fatal("remote run completed without a snapshot id")
		}
		if completedRun.AgentID != agent.ID {
			t.Fatalf("completed run agent_id = %q, want %q", completedRun.AgentID, agent.ID)
		}

		// Agent-reported output converges into the same run_logs API as local
		// runs, with secrets sanitized.
		logRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(accepted.ID)+"/log", nil)
		requireStatus(t, logRes, http.StatusOK)
		var remoteLog m61RunLog
		logRes.decode(t, &remoteLog)
		if !remoteLog.Available || strings.TrimSpace(remoteLog.Content) == "" {
			t.Fatalf("remote run log = %+v, want available non-empty content", remoteLog)
		}
		if strings.Contains(remoteLog.Content, smokeRepoPassword) {
			t.Fatal("remote run log leaked the repository password")
		}

		// Cross-check with the real restic CLI that the snapshot exists and has
		// the expected files from the source directory.
		cliSnapshots := runRestic(t, resticBin, repo.Location, resticCLIEnv(t), "snapshots", "--json")
		var parsedSnapshots []struct {
			ID    string   `json:"id"`
			Paths []string `json:"paths"`
		}
		if err := json.Unmarshal([]byte(cliSnapshots), &parsedSnapshots); err != nil {
			t.Fatalf("parse restic snapshots JSON: %v", err)
		}
		found := false
		for _, snap := range parsedSnapshots {
			if snap.ID == completedRun.SnapshotID {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("restic snapshots (%d total) do not contain run snapshot %q",
				len(parsedSnapshots), completedRun.SnapshotID)
		}
		lsOutput := runRestic(t, resticBin, repo.Location, resticCLIEnv(t), "ls", completedRun.SnapshotID, "--json")
		for _, want := range []string{"alpha.txt", filepath.ToSlash(filepath.Join("nested", "beta.txt"))} {
			if !strings.Contains(lsOutput, want) {
				t.Fatalf("remote snapshot listing does not contain %q", want)
			}
		}
	})

	t.Run("remote backup of externally protected REST repository passes Basic Auth with no leakage", func(t *testing.T) {
		restAgent, restAgentToken := createSmokeAgent(t, server, "smoke-agent-rest")
		restProc := startDreyAgent(t, server, restAgentToken, resticBin)
		waitForAgentOnline(t, server, restAgent.ID, restProc)
		gatewayRepo := createSmokeRepo(t, server, "smoke-agent-rest-gateway")
		tokenRes := server.api(t, http.MethodPost, "/api/v1/repos/"+url.PathEscape(gatewayRepo.ID)+"/tokens", map[string]any{
			"name": "smoke-agent-rest-gateway-token",
		})
		requireStatus(t, tokenRes, http.StatusCreated)
		var gatewayToken struct {
			Token string `json:"token"`
		}
		tokenRes.decode(t, &gatewayToken)
		if gatewayToken.Token == "" {
			t.Fatal("gateway repository token response missing plaintext token")
		}
		externalRepoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
			"name":              "smoke-agent-rest-external",
			"type":              "rest",
			"location":          "rest:" + server.baseURL + "/rest/" + gatewayRepo.Name,
			"origin":            "attach",
			"password":          smokeRepoPassword,
			"rest_auth_enabled": true,
			"rest_username":     "drey",
			"rest_password":     gatewayToken.Token,
		})
		requireStatus(t, externalRepoRes, http.StatusCreated)
		var externalRepo repository
		externalRepoRes.decode(t, &externalRepo)
		if externalRepo.ID == "" {
			t.Fatal("external REST repository has empty id")
		}
		grantExt := server.api(t, http.MethodPut,
			"/api/v1/agents/"+url.PathEscape(restAgent.ID)+"/grants/"+url.PathEscape(externalRepo.ID),
			map[string]any{"permission": "append_only"})
		requireStatus(t, grantExt, http.StatusOK)
		extBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":     "smoke-agent-rest-external-backup",
			"repo_id":  externalRepo.ID,
			"agent_id": restAgent.ID,
			"sources":  []string{sourceDir},
		})
		requireStatus(t, extBackupRes, http.StatusCreated)
		var extBackup smokeBackup
		extBackupRes.decode(t, &extBackup)
		run := startBackup(t, server, extBackup.ID)
		completed := waitForRunTerminal(t, server, run.ID)
		requireCompletedRun(t, completed)
		snapshots := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(externalRepo.ID)+"/snapshots", nil)
		requireStatus(t, snapshots, http.StatusOK)
		var snapBody snapshotList
		snapshots.decode(t, &snapBody)
		if snapBody.Count == 0 {
			t.Fatal("external REST remote backup produced no snapshot")
		}
		logRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(run.ID)+"/log", nil)
		requireStatus(t, logRes, http.StatusOK)
		var runLog m61RunLog
		logRes.decode(t, &runLog)
		logs := server.logs.String() + "\n" + restProc.redactedLogs() + "\n" + runLog.Content
		if strings.Contains(logs, gatewayToken.Token) || strings.Contains(logs, smokeRepoPassword) {
			t.Fatal("remote external REST backup leaked repository credentials in logs")
		}
	})

	t.Run("agent disconnect interrupts in-flight run and revokes ephemeral token", func(t *testing.T) {
		disconnectRepo := createSmokeRepo(t, server, "smoke-agent-disconnect-repo")
		disconnectAgent, disconnectToken := createSmokeAgent(t, server, "smoke-agent-disconnect")

		grantRes := server.api(t, http.MethodPut,
			"/api/v1/agents/"+url.PathEscape(disconnectAgent.ID)+"/grants/"+url.PathEscape(disconnectRepo.ID),
			map[string]any{"permission": "append_only"})
		requireStatus(t, grantRes, http.StatusOK)

		backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":     "smoke-agent-disconnect-backup",
			"repo_id":  disconnectRepo.ID,
			"agent_id": disconnectAgent.ID,
			"sources":  []string{"/remote/disconnect-source"},
		})
		requireStatus(t, backupRes, http.StatusCreated)
		var disconnectBackup smokeBackup
		backupRes.decode(t, &disconnectBackup)

		// A wrapper restic reports its PID and the run-scoped repository URL to
		// the test over an in-memory FIFO (never a regular file), then holds the
		// backup open until the Agent is killed.
		wrapperDir := t.TempDir()
		fifoPath := filepath.Join(wrapperDir, "capture.fifo")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatalf("create capture fifo: %v", err)
		}
		captureCh := startWrapperCaptureReader(t, fifoPath)
		var wrapperPID int
		t.Cleanup(func() {
			killProcessGroup(wrapperPID)
		})

		scriptPath := filepath.Join(wrapperDir, "restic-wrapper.sh")
		script := `#!/bin/sh
if [ "$1" = "backup" ]; then
  printf '%s\n%s\n%s\n%s\n%s\n' "$$" "$RESTIC_REPOSITORY" "$RESTIC_REST_USERNAME" "$RESTIC_REST_PASSWORD" "$RESTIC_PASSWORD" > "$DREY_SMOKE_CAPTURE_FIFO"
  printf '%s\n' '{"message_type":"status","percent_done":0.1,"total_files":1,"files_done":0}'
  sleep 30
  exit 0
fi
exec "$DREY_SMOKE_REAL_RESTIC" "$@"
`
		writeFile(t, scriptPath, script)
		if err := os.Chmod(scriptPath, 0o700); err != nil {
			t.Fatalf("make restic wrapper executable: %v", err)
		}

		wrapperAgent := startDreyAgent(t, server, disconnectToken, scriptPath,
			"DREY_SMOKE_CAPTURE_FIFO="+fifoPath,
			"DREY_SMOKE_REAL_RESTIC="+resticBin,
		)
		waitForAgentOnline(t, server, disconnectAgent.ID, wrapperAgent)

		accepted := startBackup(t, server, disconnectBackup.ID)

		captured := waitForWrapperCapture(t, captureCh, asyncTimeout, wrapperAgent)
		wrapperPID = captured.pid
		assertRepoURLHasNoCredentials(t, captured.repository)
		if captured.restUsername == "" {
			t.Fatal("captured RESTIC_REST_USERNAME is empty")
		}
		ephemeralToken := captured.restPassword
		if !strings.HasPrefix(ephemeralToken, "drey_ep_") {
			t.Fatal("captured RESTIC_REST_PASSWORD is not a drey_ep_ token")
		}
		if captured.repoPassword != smokeRepoPassword {
			t.Fatal("captured RESTIC_PASSWORD did not match repository password")
		}

		// Hard-kill the Agent while the wrapper still holds the run open, then
		// stop the wrapper process group so no sleep child can linger.
		wrapperAgent.killHard()
		killProcessGroup(wrapperPID)
		waitForAgentOffline(t, server, disconnectAgent.ID)

		interrupted := waitForRunTerminal(t, server, accepted.ID)
		if interrupted.Status != "interrupted" {
			t.Fatalf("in-flight run status after agent kill = %q, want interrupted", interrupted.Status)
		}
		interruptedRun := getSmokeRun(t, server, accepted.ID)
		if interruptedRun.Status != "interrupted" {
			t.Fatalf("stored run status after agent kill = %q, want interrupted", interruptedRun.Status)
		}

		// The ephemeral token must be revoked immediately after disconnect.
		status := probeRestBasicAuth(t, server, disconnectRepo.Name, ephemeralToken)
		if status != http.StatusUnauthorized {
			t.Fatalf("ephemeral token probe after disconnect status = %d, want 401", status)
		}
	})
}

type wrapperCapture struct {
	pid          int
	repository   string
	restUsername string
	restPassword string
	repoPassword string
	err          error
}

func startWrapperCaptureReader(t *testing.T, fifoPath string) <-chan wrapperCapture {
	t.Helper()
	reader, err := os.OpenFile(fifoPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open capture fifo: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	captureCh := make(chan wrapperCapture, 1)
	go func() {
		buffered := bufio.NewReader(reader)
		readLine := func() (string, error) {
			line, err := buffered.ReadString('\n')
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(line), nil
		}
		pidLine, err := readLine()
		if err != nil {
			captureCh <- wrapperCapture{err: err}
			return
		}
		repoLine, err := readLine()
		if err != nil {
			captureCh <- wrapperCapture{err: err}
			return
		}
		restUserLine, err := readLine()
		if err != nil {
			captureCh <- wrapperCapture{err: err}
			return
		}
		restPassLine, err := readLine()
		if err != nil {
			captureCh <- wrapperCapture{err: err}
			return
		}
		repoPassLine, err := readLine()
		if err != nil {
			captureCh <- wrapperCapture{err: err}
			return
		}
		pid, err := strconv.Atoi(pidLine)
		if err != nil || pid <= 0 {
			captureCh <- wrapperCapture{err: fmt.Errorf("invalid wrapper pid")}
			return
		}
		captureCh <- wrapperCapture{
			pid:          pid,
			repository:   repoLine,
			restUsername: restUserLine,
			restPassword: restPassLine,
			repoPassword: repoPassLine,
		}
	}()
	return captureCh
}

func waitForWrapperCapture(t *testing.T, captureCh <-chan wrapperCapture, timeout time.Duration, proc *agentProcess) wrapperCapture {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case captured := <-captureCh:
			if captured.err != nil {
				t.Fatalf("read wrapper capture fifo: %v", captured.err)
			}
			if strings.TrimSpace(captured.repository) == "" {
				t.Fatal("wrapper captured an empty repository URL")
			}
			return captured
		default:
		}
		if proc != nil && proc.hasExited() {
			t.Fatalf("drey-agent exited before wrapper captured repository URL\nlogs:\n%s", proc.redactedLogs())
		}
		time.Sleep(pollInterval)
	}
	if proc != nil {
		t.Fatalf("restic wrapper did not report capture within %s\nagent logs:\n%s",
			timeout, proc.redactedLogs())
	}
	t.Fatalf("restic wrapper did not report capture within %s", timeout)
	return wrapperCapture{}
}

// killProcessGroup kills the wrapper shell and any sleep child in its process
// group. The Agent runner starts restic with Setpgid, so the wrapper PID is the
// process group id.
func killProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func assertRepoURLHasNoCredentials(t *testing.T, raw string) {
	t.Helper()
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "rest:")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		t.Fatal("captured repository URL is not a valid URL")
	}
	if parsed.User != nil || strings.Contains(parsed.Host, "@") {
		t.Fatal("captured repository URL must not embed credentials")
	}
}

func probeRestBasicAuth(t *testing.T, server *serverProcess, repoName, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		server.baseURL+"/rest/"+url.PathEscape(repoName)+"/", nil)
	if err != nil {
		t.Fatalf("build rest probe request: %v", err)
	}
	req.SetBasicAuth("drey", token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("rest probe request failed: %v", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		_ = resp.Body.Close()
	}()
	return resp.StatusCode
}
