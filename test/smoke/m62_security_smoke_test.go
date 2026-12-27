//go:build smoke

package smoke

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func smokeSessionCookie(t *testing.T, server *serverProcess) string {
	t.Helper()
	u, err := url.Parse(server.baseURL)
	if err != nil {
		t.Fatalf("parse server base URL: %v", err)
	}
	for _, cookie := range server.client.Jar.Cookies(u) {
		if cookie.Name == "drey_session" && cookie.Value != "" {
			return cookie.Value
		}
	}
	t.Fatal("server cookiejar has no drey_session cookie")
	return ""
}

func smokeHTTPDo(server *serverProcess, method, path string, body []byte, headers map[string]string) (*httpResult, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, server.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := server.anonClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	buffered, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &httpResult{
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   buffered,
	}, nil
}

func smokeRawRequest(t *testing.T, server *serverProcess, method, path string, body []byte, headers map[string]string) *httpResult {
	t.Helper()
	res, err := smokeHTTPDo(server, method, path, body, headers)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

func runResticCLI(t *testing.T, bin, repoDir string, env []string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"-r", repoDir}, args...)...)
	cmd.Env = append(filteredEnv("RESTIC_", "HOME"), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestM62AdminTokenEnvIgnoredSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	const legacyToken = "legacy-admin-token-garbage-2026"
	server := startDreyServerWithEnv(t, resticBin, "DREY_ADMIN_TOKEN="+legacyToken)

	unauth := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, nil)
	requireStatus(t, unauth, http.StatusUnauthorized)
	legacyBearer := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer " + legacyToken,
	})
	requireStatus(t, legacyBearer, http.StatusUnauthorized)

	cookie := smokeSessionCookie(t, server)
	cookieState := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Cookie": "drey_session=" + cookie,
	})
	requireStatus(t, cookieState, http.StatusOK)
}

func TestM62CSRFProtectionSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin)
	cookie := smokeSessionCookie(t, server)

	crossHeaders := map[string]string{
		"Cookie":         "drey_session=" + cookie,
		"Origin":         "https://evil.example",
		"Sec-Fetch-Site": "cross-site",
	}
	sourcePath := filepath.Join(t.TempDir(), "csrf-source")
	cross := m61Request(t, server, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "csrf-cross-source", "paths": []string{sourcePath},
	}, crossHeaders)
	requireStatus(t, cross, http.StatusForbidden)

	list := server.api(t, http.MethodGet, "/api/v1/sources", nil)
	requireStatus(t, list, http.StatusOK)
	var sources sourceList
	list.decode(t, &sources)
	for _, existing := range sources.Sources {
		if existing.Name == "csrf-cross-source" {
			t.Fatalf("cross-origin cookie POST created a source: %+v", existing)
		}
	}

	sameHeaders := map[string]string{
		"Cookie":         "drey_session=" + cookie,
		"Sec-Fetch-Site": "same-origin",
	}
	same := m61Request(t, server, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "csrf-same-source", "paths": []string{sourcePath},
	}, sameHeaders)
	requireStatus(t, same, http.StatusCreated)

	// /hooks/* is outside the /api/v1 cookie CSRF scope: a cross-origin webhook
	// must reach signature validation (unknown sync is 404), never 403.
	hook := m61Request(t, server, http.MethodPost, "/hooks/github/sync/missing", map[string]any{
		"ref": "refs/heads/main",
	}, crossHeaders)
	if hook.Status == http.StatusForbidden {
		t.Fatalf("webhook POST was blocked by CrossOriginProtection: %s", truncateBody(hook.Body))
	}
	requireStatus(t, hook, http.StatusNotFound)

	// The Agent WebSocket upgrade path is not blocked by cookie CSRF.
	wsHeaders := map[string]string{
		"Cookie":         "drey_session=" + cookie,
		"Origin":         "https://evil.example",
		"Sec-Fetch-Site": "cross-site",
		"Upgrade":        "websocket",
		"Connection":     "Upgrade",
	}
	ws := m61Request(t, server, http.MethodGet, "/api/v1/agents/ws", nil, wsHeaders)
	if ws.Status == http.StatusForbidden {
		t.Fatalf("agent websocket path was blocked by CrossOriginProtection: %s", truncateBody(ws.Body))
	}
}

func TestM62EnvSecretAllowlistSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	const resolvedRepoPassword = "smoke-env-resolved-repo-password-2026"
	server := startDreyServerWithEnv(t, resticBin, "DREY_SECRET_SMOKE_REPO="+resolvedRepoPassword)

	for i, rawSecret := range []string{"env://DREY_ENCRYPTION_KEY", "env://PATH"} {
		repoDir := filepath.Join(t.TempDir(), fmt.Sprintf("bad-env-repo-%d", i))
		doc := fmt.Sprintf("version: 1\nname: bad-env-repo-%d\ntype: local\nlocation: %q\npassword: %q\n",
			i, repoDir, rawSecret)
		res := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": doc})
		if res.Status < 400 {
			t.Fatalf("repo YAML with %s status = %d, want rejection: %s", rawSecret, res.Status, truncateBody(res.Body))
		}
		requireBodyContains(t, res, "DREY_SECRET_")
		if strings.Contains(string(res.Body), "DREY_ENCRYPTION_KEY") || strings.Contains(string(res.Body), "env://PATH") {
			t.Fatalf("repo YAML error leaked forbidden env reference %q: %s", rawSecret, truncateBody(res.Body))
		}
	}

	repoDir := filepath.Join(t.TempDir(), "env-resolved-repo")
	repoDoc := fmt.Sprintf("version: 1\nname: env-resolved-repo\ntype: local\nlocation: %q\npassword: env://DREY_SECRET_SMOKE_REPO\n", repoDir)
	repoRes := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": repoDoc})
	requireStatus(t, repoRes, http.StatusCreated)
	if strings.Contains(string(repoRes.Body), resolvedRepoPassword) ||
		strings.Contains(string(repoRes.Body), "env://DREY_SECRET_SMOKE_REPO") {
		t.Fatalf("env:// resolved repo response leaked secret/ref: %s", truncateBody(repoRes.Body))
	}
	var repo repository
	repoRes.decode(t, &repo)

	sourceDir := filepath.Join(t.TempDir(), "env-source")
	writeFile(t, filepath.Join(sourceDir, "payload.txt"), "env secret resolved payload\n")
	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "env-resolved-source", "paths": []string{sourceDir},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var source source
	sourceRes.decode(t, &source)
	backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "env-resolved-backup", "repo_id": repo.ID, "source_id": source.ID,
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var backupRecord backup
	backupRes.decode(t, &backupRecord)

	for i, rawSecret := range []string{"env://DREY_ENCRYPTION_KEY", "env://PATH"} {
		jobDoc := fmt.Sprintf(`version: 1
name: bad-env-job-%d
hooks:
  on_success:
    - name: bad-env-hook
      http:
        url: https://hooks.example.test/env-bad
        secret: %q
steps:
  - id: run
    uses: backup
    with:
      backup_name: env-resolved-backup
`, i, rawSecret)
		res := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": jobDoc})
		if res.Status < 400 {
			t.Fatalf("job YAML with %s status = %d, want rejection: %s", rawSecret, res.Status, truncateBody(res.Body))
		}
		requireBodyContains(t, res, "DREY_SECRET_")
	}

	run := startBackup(t, server, backupRecord.ID)
	completed := waitForRunTerminal(t, server, run.ID)
	requireCompletedRun(t, completed)
	check := runRestic(t, resticBin, repoDir, resticPasswordEnv(t, resolvedRepoPassword), "check")
	if !strings.Contains(check, "no errors were found") {
		t.Fatalf("restic check with env:// resolved password failed:\n%s", check)
	}
}

func TestM62SelfBackupRejectionSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin)

	sourceDoc := fmt.Sprintf("version: 1\nname: self-data-source\npaths:\n  - %q\n", server.dataDir)
	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources/yaml", map[string]any{"yaml": sourceDoc})
	requireStatus(t, sourceRes, http.StatusBadRequest)
	requireBodyContains(t, sourceRes, "conflicts with protected drey state path")

	repoDir := filepath.Join(t.TempDir(), "self-repo")
	repoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "self-repo", "type": "local", "location": repoDir,
		"origin": "init", "password": smokeRepoPassword,
	})
	requireStatus(t, repoRes, http.StatusCreated)

	backupDoc := fmt.Sprintf(`version: 1
name: self-data-backup
repo_name: self-repo
paths:
  - %q
`, server.dataDir)
	backupRes := server.api(t, http.MethodPost, "/api/v1/backups/yaml", map[string]any{"yaml": backupDoc})
	requireStatus(t, backupRes, http.StatusBadRequest)
	requireBodyContains(t, backupRes, "conflicts with protected drey state path")

	// Bundle preflight must also reject a source at a repository location
	// declared in the same bundle, even with no backup entity.
	bundleRepoDir := filepath.Join(t.TempDir(), "bundle-self-repo")
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: bundle-self-repo
    type: local
    location: %q
    password: "bundle-self-repo-password"
sources:
  - name: bundle-self-source
    paths:
      - %q
`, bundleRepoDir, bundleRepoDir)
	for _, endpoint := range []string{"/api/v1/yaml/plan", "/api/v1/yaml/apply"} {
		res := server.api(t, http.MethodPost, endpoint, map[string]any{"yaml": bundle})
		requireStatus(t, res, http.StatusBadRequest)
		requireBodyContains(t, res, "conflicts with protected drey state path")
	}
	if _, err := os.Stat(bundleRepoDir); !os.IsNotExist(err) {
		t.Fatalf("rejected bundle touched the repository directory: %v", err)
	}

	repoListRes := server.api(t, http.MethodGet, "/api/v1/repos", nil)
	requireStatus(t, repoListRes, http.StatusOK)
	var repos repositoryList
	repoListRes.decode(t, &repos)
	for _, existing := range repos.Repositories {
		if existing.Name == "bundle-self-repo" {
			t.Fatalf("rejected bundle persisted repository: %+v", existing)
		}
	}
	sourceListRes := server.api(t, http.MethodGet, "/api/v1/sources", nil)
	requireStatus(t, sourceListRes, http.StatusOK)
	var sources sourceList
	sourceListRes.decode(t, &sources)
	for _, existing := range sources.Sources {
		if existing.Name == "self-data-source" || existing.Name == "bundle-self-source" {
			t.Fatalf("rejected YAML persisted source: %+v", existing)
		}
	}
}

func TestM62ResticKeyPasswdSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin)
	const (
		oldPassword = "smoke-key-passwd-old-2026"
		newPassword = "smoke-key-passwd-new-2026"
	)
	repoDir := filepath.Join(t.TempDir(), "key-passwd-repo")
	repoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "key-passwd-repo", "type": "local", "location": repoDir,
		"origin": "init", "password": oldPassword,
	})
	requireStatus(t, repoRes, http.StatusCreated)
	var repo repository
	repoRes.decode(t, &repo)

	sourceDir := filepath.Join(t.TempDir(), "key-passwd-source")
	writeFile(t, filepath.Join(sourceDir, "payload.txt"), "before key rotation\n")
	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "key-passwd-source", "paths": []string{sourceDir},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var source source
	sourceRes.decode(t, &source)
	backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "key-passwd-backup", "repo_id": repo.ID, "source_id": source.ID,
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var backupRecord backup
	backupRes.decode(t, &backupRecord)

	firstRun := startBackup(t, server, backupRecord.ID)
	firstDone := waitForRunTerminal(t, server, firstRun.ID)
	requireCompletedRun(t, firstDone)

	patchRes := server.api(t, http.MethodPatch, "/api/v1/repos/"+url.PathEscape(repo.ID), map[string]any{
		"password": newPassword,
	})
	requireStatus(t, patchRes, http.StatusOK)
	if strings.Contains(string(patchRes.Body), oldPassword) || strings.Contains(string(patchRes.Body), newPassword) {
		t.Fatalf("password rotation response leaked passwords: %s", truncateBody(patchRes.Body))
	}

	if out, err := runResticCLI(t, resticBin, repoDir, resticPasswordEnv(t, oldPassword), "check"); err == nil {
		t.Fatalf("old repository password still passed restic check:\n%s", out)
	}
	newEnv := resticPasswordEnv(t, newPassword)
	checkOut := runRestic(t, resticBin, repoDir, newEnv, "check")
	if !strings.Contains(checkOut, "no errors were found") {
		t.Fatalf("new repository password failed restic check:\n%s", checkOut)
	}

	writeFile(t, filepath.Join(sourceDir, "after-rotation.txt"), "after key rotation\n")
	secondRun := startBackup(t, server, backupRecord.ID)
	secondDone := waitForRunTerminal(t, server, secondRun.ID)
	requireCompletedRun(t, secondDone)
	if secondDone.SnapshotID == "" {
		t.Fatal("backup after password rotation produced no snapshot")
	}
	snapshots := resticSnapshots(t, server, repoDir, newEnv)
	if findResticSnapshot(snapshots, secondDone.SnapshotID) == nil {
		t.Fatalf("restic snapshots with new password do not contain %q", secondDone.SnapshotID)
	}
	if logs := server.logs.String(); strings.Contains(logs, oldPassword) || strings.Contains(logs, newPassword) {
		t.Fatal("server logs leaked repository passwords across rotation")
	}
}

func TestM62SecureDefaultsExternalModeSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithOptionsSession(t, resticBin, serverStartOptions{
		omitDefaultEnv: []string{"DREY_HOOK_ALLOWED_HOSTS", "DREY_GITOPS_ALLOW_LOCAL_REPOS"},
	})

	t.Run("hook SSRF blocks loopback metadata and private targets", func(t *testing.T) {
		var hits atomic.Int64
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(target.Close)

		cases := []struct {
			name string
			url  string
		}{
			{"loopback", target.URL + "/hook"},
			{"metadata", "http://169.254.169.254/latest/meta-data"},
			{"private", "http://10.0.0.1/internal"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := server.api(t, http.MethodPost, "/api/v1/hooks/test", map[string]any{
					"url": tc.url, "method": http.MethodGet,
				})
				if res.Status < 400 {
					t.Fatalf("external-mode hook to %s status = %d, want rejection: %s",
						tc.url, res.Status, truncateBody(res.Body))
				}
			})
		}
		if got := hits.Load(); got != 0 {
			t.Fatalf("blocked hook reached the local target %d time(s)", got)
		}
	})

	t.Run("gitops local repository paths denied by default", func(t *testing.T) {
		localRepo := filepath.Join(t.TempDir(), "local.git")
		for i, repoURL := range []string{localRepo, "file://" + localRepo} {
			res := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
				"name": fmt.Sprintf("local-denied-%d", i), "repo_url": repoURL,
				"branch": "main", "scan_paths": []string{"bundle"}, "auth_type": "none",
			})
			requireStatus(t, res, http.StatusBadRequest)
			requireBodyContains(t, res, "DREY_GITOPS_ALLOW_LOCAL_REPOS")
		}
		listRes := server.api(t, http.MethodGet, "/api/v1/syncs", nil)
		requireStatus(t, listRes, http.StatusOK)
		var list struct {
			Syncs []map[string]any `json:"syncs"`
		}
		listRes.decode(t, &list)
		if len(list.Syncs) != 0 {
			t.Fatalf("denied local-repo syncs persisted: %+v", list.Syncs)
		}
	})
}

func TestM62DumpConcurrencySemaphoreSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	if abs, err := filepath.Abs(resticBin); err == nil {
		resticBin = abs
	}
	wrapperDir := t.TempDir()
	startDir := filepath.Join(wrapperDir, "started")
	releaseFile := filepath.Join(wrapperDir, "release")
	if err := os.MkdirAll(startDir, 0o750); err != nil {
		t.Fatalf("create dump start dir: %v", err)
	}
	wrapperPath := filepath.Join(wrapperDir, "restic-wrapper.sh")
	script := `#!/bin/sh
case " $* " in
  *" dump "*)
    : > "$DREY_SMOKE_DUMP_START_DIR/started.$$"
    while [ ! -f "$DREY_SMOKE_DUMP_RELEASE" ]; do sleep 0.05; done
    ;;
esac
exec "$DREY_SMOKE_REAL_RESTIC" "$@"
`
	writeFile(t, wrapperPath, script)
	if err := os.Chmod(wrapperPath, 0o750); err != nil {
		t.Fatalf("make restic wrapper executable: %v", err)
	}
	server := startDreyServerWithEnv(t, resticBin,
		"DREY_RESTIC_PATH="+wrapperPath,
		"DREY_SMOKE_REAL_RESTIC="+resticBin,
		"DREY_SMOKE_DUMP_START_DIR="+startDir,
		"DREY_SMOKE_DUMP_RELEASE="+releaseFile,
	)
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = os.WriteFile(releaseFile, []byte("go"), 0o600)
	}
	t.Cleanup(release)

	repoDir := filepath.Join(t.TempDir(), "dump-repo")
	repoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "dump-repo", "type": "local", "location": repoDir,
		"origin": "init", "password": smokeRepoPassword,
	})
	requireStatus(t, repoRes, http.StatusCreated)
	var repo repository
	repoRes.decode(t, &repo)

	sourceDir := filepath.Join(t.TempDir(), "dump-source")
	writeFile(t, filepath.Join(sourceDir, "payload.txt"), "dump payload\n")
	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "dump-source", "paths": []string{sourceDir},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var source source
	sourceRes.decode(t, &source)
	backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "dump-backup", "repo_id": repo.ID, "source_id": source.ID,
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var backupRecord backup
	backupRes.decode(t, &backupRecord)
	run := startBackup(t, server, backupRecord.ID)
	completed := waitForRunTerminal(t, server, run.ID)
	requireCompletedRun(t, completed)
	if completed.SnapshotID == "" {
		t.Fatal("dump smoke backup produced no snapshot")
	}

	target := "/api/v1/repos/" + url.PathEscape(repo.ID) + "/snapshots/" +
		url.PathEscape(completed.SnapshotID) + "/file?path=" +
		url.QueryEscape(filepath.Join(sourceDir, "payload.txt"))
	cookie := smokeSessionCookie(t, server)
	headers := map[string]string{"Cookie": "drey_session=" + cookie}

	type asyncResult struct {
		res *httpResult
		err error
	}
	results := make(chan asyncResult, 3)
	for i := 0; i < 3; i++ {
		go func() {
			res, err := smokeHTTPDo(server, http.MethodGet, target, nil, headers)
			results <- asyncResult{res: res, err: err}
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		entries, err := os.ReadDir(startDir)
		if err != nil {
			t.Fatalf("read dump start markers: %v", err)
		}
		if len(entries) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for 3 in-flight dumps; markers=%d", len(entries))
		}
		time.Sleep(20 * time.Millisecond)
	}

	fourth, err := smokeHTTPDo(server, http.MethodGet, target, nil, headers)
	if err != nil {
		t.Fatalf("fourth dump request: %v", err)
	}
	requireStatus(t, fourth, http.StatusTooManyRequests)
	requireBodyContains(t, fourth, "too many concurrent snapshot downloads")

	release()
	for i := 0; i < 3; i++ {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatalf("in-flight dump request: %v", result.err)
			}
			requireStatus(t, result.res, http.StatusOK)
			if string(result.res.Body) != "dump payload\n" {
				t.Fatalf("dump body = %q, want %q", string(result.res.Body), "dump payload\n")
			}
		case <-time.After(20 * time.Second):
			t.Fatal("timed out waiting for in-flight dump responses")
		}
	}
	entries, err := os.ReadDir(startDir)
	if err != nil {
		t.Fatalf("read final dump start markers: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("restic dump wrapper started %d time(s), want exactly 3", len(entries))
	}
}
