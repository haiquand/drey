package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/restserver"
	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/store/storetest"
)

// TestMVPEdgeToEndWithRestic drives the whole MVP against a real restic 0.18.1
// binary and a real HTTP server that mounts both the control plane and the
// restic REST backend:
//
//  1. External restic CLI: init -> backup -> snapshots -> restore through
//     /rest/{repo}/.
//  2. Internal API: create a backup, POST /api/v1/backups/{id}/backup and follow
//     /api/v1/runs/{id}/events (SSE) to completion.
//  3. The same shared repository contains the external and the internal
//     snapshots, visible both through GET /api/v1/repos/{id}/snapshots and
//     through the external CLI.
func TestMVPEdgeToEndWithRestic(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping restic integration test in -short mode")
	}
	t.Parallel()
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic binary not found in PATH; skipping MVP end-to-end test")
	}
	requireRestic(t, resticBin)

	ctx := context.Background()
	const repositoryPassword = "e2e-repository-password"

	// --- stack wiring (same as cmd/server) ---------------------------------
	st := storetest.OpenContext(t, ctx, store.WithSecretKey(testKey(t)))

	events := core.NewEventBus()
	defer events.Close()
	runner := core.NewRunner(core.RunnerConfig{ResticPath: resticBin, EventBus: events})

	adapter := restserver.NewStoreAdapter(st)
	restHandler, err := restserver.New(restserver.Options{
		Authenticator:  adapter,
		Repositories:   adapter,
		HandlerFactory: restserver.LocalRepoHandlerFactory{},
	})
	if err != nil {
		t.Fatalf("restserver.New() error = %v", err)
	}
	server, err := New(Config{
		Store:                st,
		Restic:               runner,
		Events:               events,
		InvalidateRepository: restHandler.InvalidateRepository,
		Version:              "e2e",
		Logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("api.New() error = %v", err)
	}
	defer server.Close()

	mux := http.NewServeMux()
	mux.Handle("/rest/", restHandler)
	mux.Handle("/", server.Router())
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()

	// The shared repository is registered without being initialised so the
	// external restic CLI can perform `init` through /rest/ itself.
	sharedDir := filepath.Join(t.TempDir(), "shared-repository")
	repository, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name:     "shared",
		Type:     store.RepoTypeLocal,
		Location: sharedDir,
		Origin:   store.RepoOriginAttach,
		Password: []byte(repositoryPassword),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}

	// The Agent token is minted through the API and its plaintext must only
	// appear in that one response.
	tokenRec := doJSON(t, httpServer.URL, http.MethodPost, "/api/v1/repos/"+repository.ID+"/tokens", map[string]any{
		"name": "external-cli",
	})
	if tokenRec.Code != http.StatusCreated {
		t.Fatalf("create token status = %d: %s", tokenRec.Code, tokenRec.Body.String())
	}
	var token tokenResponse
	if err := json.Unmarshal(tokenRec.Body.Bytes(), &token); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if token.Token == "" {
		t.Fatal("token response has no plaintext token")
	}
	if listed := doJSON(t, httpServer.URL, http.MethodGet, "/api/v1/repos/"+repository.ID+"/tokens", nil); strings.Contains(listed.Body.String(), token.Token) {
		t.Fatalf("token listing leaked the plaintext token: %s", listed.Body.String())
	}

	// --- part 1: external restic CLI through /rest/{repo}/ ------------------
	externalSource := filepath.Join(t.TempDir(), "external-source")
	writeFile(t, filepath.Join(externalSource, "hello.txt"), "external snapshot payload\n")
	writeFile(t, filepath.Join(externalSource, "nested", "note.txt"), "nested external payload\n")

	cli := newResticCLI(t, resticBin, httpServer.URL, repository.Name, repositoryPassword, token.Token)
	if out, err := cli.run("init"); err != nil {
		t.Fatalf("restic init through /rest/ failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(sharedDir, "config")); err != nil {
		t.Fatalf("repository config missing after external init: %v", err)
	}
	if out, err := cli.run("backup", externalSource); err != nil {
		t.Fatalf("restic backup through /rest/ failed: %v\n%s", err, out)
	}
	if out, err := cli.run("snapshots", "--json"); err != nil {
		t.Fatalf("restic snapshots through /rest/ failed: %v\n%s", err, out)
	} else if got := countSnapshots(t, out); got != 1 {
		t.Fatalf("external snapshots = %d, want 1", got)
	}
	restoreTarget := filepath.Join(t.TempDir(), "restored")
	if out, err := cli.run("restore", "latest", "--target", restoreTarget); err != nil {
		t.Fatalf("restic restore through /rest/ failed: %v\n%s", err, out)
	}
	restored, err := os.ReadFile(filepath.Join(restoreTarget, externalSource, "hello.txt"))
	if err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	if string(restored) != "external snapshot payload\n" {
		t.Fatalf("restored content = %q", restored)
	}

	// --- part 2: internal backup through the API ---------------------------
	internalSource := filepath.Join(t.TempDir(), "internal-source")
	writeFile(t, filepath.Join(internalSource, "app.log"), "internal snapshot payload\n")

	backupRec := doJSON(t, httpServer.URL, http.MethodPost, "/api/v1/backups", map[string]any{
		"name":    "e2e-backup",
		"repo_id": repository.ID,
		"sources": []string{internalSource},
		"tags":    []string{"internal"},
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("create backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backup backupResponse
	if err := json.Unmarshal(backupRec.Body.Bytes(), &backup); err != nil {
		t.Fatalf("decode backup: %v", err)
	}

	startRec := doJSON(t, httpServer.URL, http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if startRec.Code != http.StatusAccepted {
		t.Fatalf("start backup status = %d: %s", startRec.Code, startRec.Body.String())
	}
	var accepted runResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode run: %v", err)
	}

	frames := readSSEToTerminal(t, httpServer.URL, accepted.ID, 2*time.Minute)
	if len(frames) == 0 {
		t.Fatal("SSE stream produced no frames")
	}
	last := frames[len(frames)-1]
	if last.event != string(core.EventRunCompleted) {
		t.Fatalf("last SSE event = %q, want run.completed (frames: %+v)", last.event, frames)
	}
	if last.data["run_id"] != accepted.ID {
		t.Fatalf("terminal frame run_id = %v, want %q", last.data["run_id"], accepted.ID)
	}

	finished := waitForRunTerminal(t, httpServer.URL, accepted.ID, 5*time.Second)
	if finished.Status != string(store.RunStatusCompleted) {
		t.Fatalf("run status = %q, want completed", finished.Status)
	}
	if finished.SnapshotID == "" {
		t.Fatal("run has no snapshot id")
	}
	if finished.ExitCode == nil || *finished.ExitCode != 0 {
		t.Fatalf("run exit code = %v, want 0", finished.ExitCode)
	}

	// --- part 3: one shared repository holds both snapshots ----------------
	snapshotRec := doJSON(t, httpServer.URL, http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if snapshotRec.Code != http.StatusOK {
		t.Fatalf("list snapshots status = %d: %s", snapshotRec.Code, snapshotRec.Body.String())
	}
	var snapshots snapshotListResponse
	if err := json.Unmarshal(snapshotRec.Body.Bytes(), &snapshots); err != nil {
		t.Fatalf("decode snapshots: %v", err)
	}
	if snapshots.Count != 2 || len(snapshots.Snapshots) != 2 {
		t.Fatalf("API snapshots = %d, want 2 (external + internal): %+v", snapshots.Count, snapshots.Snapshots)
	}
	var sawExternal, sawInternal bool
	for _, snapshot := range snapshots.Snapshots {
		for _, path := range snapshot.Paths {
			if path == externalSource {
				sawExternal = true
			}
			if path == internalSource {
				sawInternal = true
			}
		}
	}
	if !sawExternal || !sawInternal {
		t.Fatalf("snapshots = %+v, want both %q and %q", snapshots.Snapshots, externalSource, internalSource)
	}
	if snapshots.Snapshots[0].ID == "" || snapshots.Snapshots[1].ID == "" {
		t.Fatal("snapshots are missing ids")
	}

	// The external CLI sees exactly the same shared repository contents.
	out, err := cli.run("snapshots", "--json")
	if err != nil {
		t.Fatalf("external snapshots after internal backup failed: %v\n%s", err, out)
	}
	if got := countSnapshots(t, out); got != 2 {
		t.Fatalf("external CLI sees %d snapshots, want 2 (shared repository)", got)
	}

	// --- part 4: API repository creation covers init and attach ------------
	apiRepoDir := filepath.Join(t.TempDir(), "api-init-repository")
	initRec := doJSON(t, httpServer.URL, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "api-init",
		"type":     "local",
		"location": apiRepoDir,
		"origin":   "init",
		"password": "api-init-password",
	})
	if initRec.Code != http.StatusCreated {
		t.Fatalf("origin=init status = %d: %s", initRec.Code, initRec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(apiRepoDir, "config")); err != nil {
		t.Fatalf("origin=init did not create a restic repository: %v", err)
	}
	var initRepo repositoryResponse
	if err := json.Unmarshal(initRec.Body.Bytes(), &initRepo); err != nil {
		t.Fatalf("decode repo: %v", err)
	}
	if initRepo.Password != maskedPassword {
		t.Fatalf("password = %q, want %q", initRepo.Password, maskedPassword)
	}
	if strings.Contains(initRec.Body.String(), "api-init-password") {
		t.Fatalf("repository response leaks its password: %s", initRec.Body.String())
	}

	attachRec := doJSON(t, httpServer.URL, http.MethodPost, "/api/v1/repos", map[string]any{
		"name":     "api-attach",
		"type":     "local",
		"location": apiRepoDir,
		"origin":   "attach",
		"password": "api-init-password",
	})
	if attachRec.Code != http.StatusCreated {
		t.Fatalf("origin=attach status = %d: %s", attachRec.Code, attachRec.Body.String())
	}

	listRec := doJSON(t, httpServer.URL, http.MethodGet, "/api/v1/repos", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list repos status = %d", listRec.Code)
	}
	if strings.Contains(listRec.Body.String(), "api-init-password") || strings.Contains(listRec.Body.String(), repositoryPassword) {
		t.Fatalf("repository listing leaks a password: %s", listRec.Body.String())
	}
}

// --- helpers ----------------------------------------------------------------

// httpResult mirrors the fields of httptest.ResponseRecorder for a real response.
type httpResult struct {
	Code   int
	Header http.Header
	Body   *bytes.Buffer
}

func doJSON(t *testing.T, baseURL, method, path string, payload any) *httpResult {
	t.Helper()
	var body *bytes.Reader
	if payload == nil {
		body = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, baseURL+path, body)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, path, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	response, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s error = %v", method, path, err)
	}
	// Buffer the body so callers can read it repeatedly and the connection closes.
	buffered, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatalf("read %s %s body: %v", method, path, err)
	}
	return &httpResult{Code: response.StatusCode, Header: response.Header, Body: bytes.NewBuffer(buffered)}
}

// waitForRunTerminal polls GET /api/v1/runs/{id} until the run leaves the
// running state. The EventBus publishes run.completed slightly before
// Server.runBackup persists the terminal row via finishRun, so reading the run
// immediately after the SSE stream ends can observe a stale "running" status.
func waitForRunTerminal(t *testing.T, baseURL, runID string, timeout time.Duration) runResponse {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last runResponse
	for {
		runRec := doJSON(t, baseURL, http.MethodGet, "/api/v1/runs/"+runID, nil)
		if runRec.Code != http.StatusOK {
			t.Fatalf("get run status = %d: %s", runRec.Code, runRec.Body.String())
		}
		if err := json.Unmarshal(runRec.Body.Bytes(), &last); err != nil {
			t.Fatalf("decode finished run: %v", err)
		}
		if last.Status != string(store.RunStatusRunning) {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s still %q after %s", runID, last.Status, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readSSEToTerminal(t *testing.T, baseURL, runID string, timeout time.Duration) []sseFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("NewRequest(events): %v", err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET events error = %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("events Content-Type = %q", got)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read events stream: %v", err)
	}
	return parseSSE(t, string(body))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func countSnapshots(t *testing.T, jsonOutput string) int {
	t.Helper()
	var snapshots []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(jsonOutput), &snapshots); err != nil {
		t.Fatalf("parse snapshots JSON: %v\n%s", err, jsonOutput)
	}
	return len(snapshots)
}

// resticCLI runs the real restic binary against the REST backend.
type resticCLI struct {
	t    *testing.T
	bin  string
	url  string
	home string
	env  []string
}

func newResticCLI(t *testing.T, bin, serverURL, repoName, password, token string) *resticCLI {
	t.Helper()
	return &resticCLI{
		t:    t,
		bin:  bin,
		url:  "rest:" + serverURL + "/rest/" + repoName,
		home: t.TempDir(),
		env: []string{
			"RESTIC_PASSWORD=" + password,
			"RESTIC_REST_USERNAME=agent",
			"RESTIC_REST_PASSWORD=" + token,
			"RESTIC_CACHE_DIR=" + t.TempDir(),
			"PATH=" + os.Getenv("PATH"),
		},
	}
}

func (c *resticCLI) run(args ...string) (string, error) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin, append([]string{"-r", c.url}, args...)...)
	cmd.Env = append([]string{"HOME=" + c.home}, c.env...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	err := cmd.Run()
	return output.String(), err
}

// requireRestic skips the test when restic is older than the 0.18 line this
// end-to-end test targets.
func requireRestic(t *testing.T, resticBin string) {
	t.Helper()
	out, err := exec.Command(resticBin, "version").Output()
	if err != nil {
		t.Fatalf("restic version failed: %v", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		t.Fatalf("unexpected restic version output: %q", string(out))
	}
	parts := strings.SplitN(fields[1], ".", 3)
	if len(parts) < 2 {
		t.Fatalf("cannot parse restic version %q", fields[1])
	}
	if parts[0] != "0" || parts[1] < "18" {
		t.Skipf("restic %s is older than 0.18; skipping MVP end-to-end test", fields[1])
	}
}
