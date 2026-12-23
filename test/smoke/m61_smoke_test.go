//go:build smoke

package smoke

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type m61AuthStatus struct {
	Initialized        bool   `json:"initialized"`
	AuthEnabled        bool   `json:"auth_enabled"`
	SetupTokenRequired bool   `json:"setup_token_required"`
	Authenticated      bool   `json:"authenticated"`
	Username           string `json:"username"`
}

type m61AuthSession struct {
	Username string `json:"username"`
}

type m61PauseResponse struct {
	Paused                bool `json:"paused"`
	AffectedCount         int  `json:"affected_count"`
	GitopsUnaffectedCount int  `json:"gitops_unaffected_count"`
}

type m61ResumeResponse struct {
	Paused        bool `json:"paused"`
	AffectedCount int  `json:"affected_count"`
}

type m61RunLog struct {
	RunID     string `json:"run_id"`
	Content   string `json:"content"`
	SizeBytes int    `json:"size_bytes"`
	Available bool   `json:"available"`
}

type m61BackupListItem struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	ManagedBy string    `json:"managed_by"`
	Schedule  *schedule `json:"schedule,omitempty"`
}

type m61BackupList struct {
	Backups []m61BackupListItem `json:"backups"`
}

type m61RunList struct {
	Runs []run `json:"runs"`
}

func m61Request(
	t *testing.T,
	server *serverProcess,
	method, path string,
	payload any,
	headers map[string]string,
) *httpResult {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s %s payload: %v", method, path, err)
		}
		body = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, server.baseURL+path, body)
	if err != nil {
		t.Fatalf("build %s %s request: %v", method, path, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := server.anonClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	buffered, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	return &httpResult{
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   buffered,
	}
}

func m61ResponseCookies(res *httpResult) []*http.Cookie {
	return (&http.Response{Header: res.Header}).Cookies()
}

func m61FindCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func m61WaitForBackupRun(t *testing.T, server *serverProcess, backupID string) []run {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		runs := m61RunsForBackup(t, server, backupID)
		if len(runs) > 0 {
			return runs
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for scheduled run of backup %s", backupID)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func m61RunsForBackup(t *testing.T, server *serverProcess, backupID string) []run {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/runs?backup_id="+url.QueryEscape(backupID), nil)
	requireStatus(t, res, http.StatusOK)
	var list m61RunList
	res.decode(t, &list)
	return list.Runs
}

func TestM61OwnerAuthLifecycleSmoke(t *testing.T) {
	resticBin := requireRestic(t)

	t.Run("owner setup login logout and session auth", func(t *testing.T) {
		server := startDreyServerUninitialized(t, resticBin)

		statusRes := m61Request(t, server, http.MethodGet, "/api/v1/auth/status", nil, nil)
		requireStatus(t, statusRes, http.StatusOK)
		var status m61AuthStatus
		statusRes.decode(t, &status)
		if status.Initialized || status.AuthEnabled || status.SetupTokenRequired || status.Authenticated {
			t.Fatalf("initial auth status = %+v, want uninitialized/no-auth", status)
		}

		short := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
			"username": "owner", "password": "short",
		}, nil)
		requireStatus(t, short, http.StatusBadRequest)

		const ownerPassword = "smoke-owner-password-2026"
		setup := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
			"username": "owner", "password": ownerPassword,
		}, nil)
		requireStatus(t, setup, http.StatusOK)
		if strings.Contains(string(setup.Body), ownerPassword) || strings.Contains(string(setup.Body), "$2a$") {
			t.Fatalf("setup response leaked password material: %s", truncateBody(setup.Body))
		}
		if strings.Contains(string(setup.Body), `"token"`) {
			t.Fatalf("setup response must not contain a token field: %s", truncateBody(setup.Body))
		}
		var session m61AuthSession
		setup.decode(t, &session)
		if session.Username != "owner" {
			t.Fatalf("setup session = %+v", session)
		}
		cookie := m61FindCookie(m61ResponseCookies(setup), "drey_session")
		if cookie == nil || cookie.Value == "" || !cookie.HttpOnly ||
			cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
			t.Fatalf("setup cookie = %+v, want HttpOnly SameSite=Lax Path=/", cookie)
		}
		sessionToken := cookie.Value

		secondSetup := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
			"username": "other", "password": "another-owner-password",
		}, nil)
		requireStatus(t, secondSetup, http.StatusConflict)

		unauth := m61Request(t, server, http.MethodGet, "/api/v1/repos", nil, nil)
		requireStatus(t, unauth, http.StatusUnauthorized)
		cookieAuth := m61Request(t, server, http.MethodGet, "/api/v1/repos", nil, map[string]string{
			"Cookie": "drey_session=" + sessionToken,
		})
		requireStatus(t, cookieAuth, http.StatusOK)
		bearerAuth := m61Request(t, server, http.MethodGet, "/api/v1/repos", nil, map[string]string{
			"Authorization": "Bearer " + sessionToken,
		})
		requireStatus(t, bearerAuth, http.StatusOK)

		authedStatusRes := m61Request(t, server, http.MethodGet, "/api/v1/auth/status", nil, map[string]string{
			"Cookie": "drey_session=" + sessionToken,
		})
		requireStatus(t, authedStatusRes, http.StatusOK)
		authedStatusRes.decode(t, &status)
		if !status.Initialized || !status.AuthEnabled || !status.Authenticated || status.Username != "owner" {
			t.Fatalf("authenticated status = %+v", status)
		}

		for _, body := range []map[string]any{
			{"username": "owner", "password": "wrong-password"},
			{"username": "nobody", "password": "wrong-password"},
		} {
			badLogin := m61Request(t, server, http.MethodPost, "/api/v1/auth/login", body, nil)
			requireStatus(t, badLogin, http.StatusUnauthorized)
		}

		loginRes := m61Request(t, server, http.MethodPost, "/api/v1/auth/login", map[string]any{
			"username": "owner", "password": ownerPassword,
		}, nil)
		requireStatus(t, loginRes, http.StatusOK)
		if strings.Contains(string(loginRes.Body), `"token"`) {
			t.Fatalf("login response must not contain a token field: %s", truncateBody(loginRes.Body))
		}
		var secondSession m61AuthSession
		loginRes.decode(t, &secondSession)
		secondCookie := m61FindCookie(m61ResponseCookies(loginRes), "drey_session")
		if secondSession.Username != "owner" || secondCookie == nil || secondCookie.Value == "" || secondCookie.Value == sessionToken {
			t.Fatalf("login cookie did not rotate: %+v %+v", secondSession, secondCookie)
		}
		secondToken := secondCookie.Value

		logout := m61Request(t, server, http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
			"Cookie": "drey_session=" + sessionToken,
		})
		requireStatus(t, logout, http.StatusOK)
		cleared := m61FindCookie(m61ResponseCookies(logout), "drey_session")
		if cleared == nil || cleared.Value != "" || cleared.MaxAge >= 0 {
			t.Fatalf("logout cookie = %+v, want cleared", cleared)
		}
		revoked := m61Request(t, server, http.MethodGet, "/api/v1/repos", nil, map[string]string{
			"Cookie": "drey_session=" + sessionToken,
		})
		requireStatus(t, revoked, http.StatusUnauthorized)
		otherSession := m61Request(t, server, http.MethodGet, "/api/v1/repos", nil, map[string]string{
			"Authorization": "Bearer " + secondToken,
		})
		requireStatus(t, otherSession, http.StatusOK)
		unauthLogout := m61Request(t, server, http.MethodPost, "/api/v1/auth/logout", nil, nil)
		requireStatus(t, unauthLogout, http.StatusUnauthorized)

		logs := server.logs.String()
		if strings.Contains(logs, ownerPassword) || strings.Contains(logs, sessionToken) ||
			strings.Contains(logs, secondToken) {
			t.Fatal("server logs leaked owner credentials or session tokens")
		}
	})
}

func TestM61SetupTokenAndOwnerAPITokenSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	const (
		setupToken    = "smoke-setup-gate-2026"
		ownerPassword = "smoke-owner-password-2026"
	)
	server := startDreyServerUninitialized(t, resticBin, "DREY_SETUP_TOKEN="+setupToken)

	statusRes := m61Request(t, server, http.MethodGet, "/api/v1/auth/status", nil, nil)
	requireStatus(t, statusRes, http.StatusOK)
	var status m61AuthStatus
	statusRes.decode(t, &status)
	if !status.SetupTokenRequired || status.Initialized {
		t.Fatalf("initial setup token status = %+v", status)
	}

	missing := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": ownerPassword,
	}, nil)
	requireStatus(t, missing, http.StatusForbidden)
	wrong := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": ownerPassword, "setup_token": "wrong-setup-token-2026",
	}, nil)
	requireStatus(t, wrong, http.StatusForbidden)
	setup := m61Request(t, server, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"username": "owner", "password": ownerPassword, "setup_token": setupToken,
	}, nil)
	requireStatus(t, setup, http.StatusOK)
	cookie := m61FindCookie(m61ResponseCookies(setup), "drey_session")
	if cookie == nil || cookie.Value == "" {
		t.Fatal("setup with setup_token did not issue a session cookie")
	}

	// Personal API token: plaintext only on create, SHA-256 stored, revocable.
	created := m61Request(t, server, http.MethodPost, "/api/v1/auth/tokens", map[string]any{
		"name": "smoke-automation",
	}, map[string]string{"Cookie": "drey_session=" + cookie.Value})
	requireStatus(t, created, http.StatusCreated)
	var token struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Prefix      string `json:"prefix"`
		Fingerprint string `json:"fingerprint"`
		Token       string `json:"token"`
	}
	created.decode(t, &token)
	if token.ID == "" || token.Name != "smoke-automation" || token.Prefix == "" || token.Fingerprint == "" {
		t.Fatalf("created API token metadata incomplete: id_set=%v name_ok=%v prefix_set=%v fingerprint_set=%v token_len=%d",
			token.ID != "", token.Name == "smoke-automation", token.Prefix != "", token.Fingerprint != "", len(token.Token))
	}
	if !strings.HasPrefix(token.Token, "drey_pat_") {
		t.Fatalf("API token plaintext prefix mismatch: has_drey_pat_prefix=%v token_len=%d",
			strings.HasPrefix(token.Token, "drey_pat_"), len(token.Token))
	}

	list := m61Request(t, server, http.MethodGet, "/api/v1/auth/tokens", nil, map[string]string{
		"Cookie": "drey_session=" + cookie.Value,
	})
	requireStatus(t, list, http.StatusOK)
	if strings.Contains(string(list.Body), token.Token) {
		t.Fatal("API token list leaked plaintext")
	}

	patAuth := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer " + token.Token,
	})
	requireStatus(t, patAuth, http.StatusOK)

	// PATs cannot administer tokens; that requires a cookie session.
	patListDenied := m61Request(t, server, http.MethodGet, "/api/v1/auth/tokens", nil, map[string]string{
		"Authorization": "Bearer " + token.Token,
	})
	requireStatus(t, patListDenied, http.StatusForbidden)

	revoked := m61Request(t, server, http.MethodDelete, "/api/v1/auth/tokens/"+token.ID, nil, map[string]string{
		"Cookie": "drey_session=" + cookie.Value,
	})
	requireStatus(t, revoked, http.StatusNoContent)

	patAfterRevoke := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer " + token.Token,
	})
	requireStatus(t, patAfterRevoke, http.StatusUnauthorized)
}

func m61InitResticReposParallel(t *testing.T, resticBin string, dirs ...string) {
	t.Helper()
	type result struct {
		dir string
		err error
		out string
	}
	done := make(chan result, len(dirs))
	type initJob struct {
		dir string
		env []string
	}
	jobs := make([]initJob, 0, len(dirs))
	for _, dir := range dirs {
		jobs = append(jobs, initJob{dir: dir, env: resticPasswordEnv(t, smokeRepoPassword)})
	}
	for _, init := range jobs {
		go func(init initJob) {
			ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, resticBin, "-r", init.dir, "init")
			cmd.Env = append(filteredEnv("RESTIC_", "HOME"), init.env...)
			out, err := cmd.CombinedOutput()
			done <- result{dir: init.dir, err: err, out: string(out)}
		}(init)
	}
	for range dirs {
		res := <-done
		if res.err != nil {
			t.Fatalf("restic init %s failed: %v\n%s", res.dir, res.err, res.out)
		}
	}
}

func TestM61GlobalPauseSchedulerEffectSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	workRoot := t.TempDir()
	uiRepoDir := filepath.Join(workRoot, "ui-pause-repo")
	gitWorkRoot := filepath.Join(workRoot, "gitops-pause")
	gitRepoDir := filepath.Join(gitWorkRoot, "git-pause-repo")
	gitSourceDir := filepath.Join(gitWorkRoot, "git-pause-source")
	// Initialize both restic repositories in parallel; this is fixture setup
	// only (the test behavior under check is the scheduler/pause contract).
	m61InitResticReposParallel(t, resticBin, uiRepoDir, gitRepoDir)
	// Test-only acceleration hook: scheduled cron Next() advances by 200ms so
	// this black-box smoke completes in seconds instead of waiting on real
	// minute boundaries.
	server := startDreyServerWithEnv(t, resticBin, "DREY_TEST_MODE=1", "DREY_SCHEDULER_TEST_TICK_INTERVAL=200ms")

	// Real UI-managed repository, source and backups.
	uiRepoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "smoke-pause-ui-repo", "type": "local", "location": uiRepoDir,
		"origin": "attach", "password": smokeRepoPassword,
	})
	requireStatus(t, uiRepoRes, http.StatusCreated)
	var uiRepo repository
	uiRepoRes.decode(t, &uiRepo)

	uiSourceDir := filepath.Join(t.TempDir(), "ui-pause-source")
	writeFile(t, filepath.Join(uiSourceDir, "data.txt"), "pause scheduler payload\n")
	uiSourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "smoke-pause-ui-source", "paths": []string{uiSourceDir},
	})
	requireStatus(t, uiSourceRes, http.StatusCreated)
	var uiSource source
	uiSourceRes.decode(t, &uiSource)

	// Pause first so a minute-boundary tick can never race schedule creation.
	pauseEmpty := server.api(t, http.MethodPost, "/api/v1/backups/pause-all", nil)
	requireStatus(t, pauseEmpty, http.StatusOK)

	uiBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "smoke-pause-ui-backup", "repo_id": uiRepo.ID, "source_id": uiSource.ID,
		"sources": []string{uiSourceDir},
		"schedule": map[string]any{
			"enabled": true, "cron_expr": "* * * * *", "timezone": "UTC", "overlap_policy": "skip",
		},
	})
	requireStatus(t, uiBackupRes, http.StatusCreated)
	var uiBackup backup
	uiBackupRes.decode(t, &uiBackup)

	// An unscheduled UI backup must not be counted as a scheduled scope.
	manualRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "smoke-pause-ui-manual", "repo_id": uiRepo.ID, "source_id": uiSource.ID,
		"sources": []string{uiSourceDir},
	})
	requireStatus(t, manualRes, http.StatusCreated)

	// GitOps-managed scheduled backup created through the real sync flow.
	writeFile(t, filepath.Join(gitSourceDir, "data.txt"), "gitops pause payload\n")
	gitFixture := newGitopsSmokeGitRepo(t)
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: smoke-pause-git-repo
    type: local
    location: %q
    password: %q
sources:
  - name: smoke-pause-git-source
    paths:
      - %q
backups:
  - name: smoke-pause-git-backup
    repo_name: smoke-pause-git-repo
    source_name: smoke-pause-git-source
    on:
      cron: "* * * * *"
      timezone: UTC
      overlap: skip
`, gitRepoDir, smokeRepoPassword, gitSourceDir)
	commit := gitFixture.commit(map[string]string{"bundle/pause.yaml": bundle})
	createSyncRes := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
		"name": "smoke-pause-sync", "repo_url": gitFixture.bare, "branch": "main",
		"scan_paths": []string{"bundle"}, "auth_type": "none",
	})
	requireStatus(t, createSyncRes, http.StatusCreated)
	var syncInfo gitopsSmokeSync
	createSyncRes.decode(t, &syncInfo)
	planRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+syncInfo.ID+"/plan", nil)
	requireStatus(t, planRes, http.StatusOK)
	var plan gitopsSmokePlan
	planRes.decode(t, &plan)
	if plan.CommitSHA != commit {
		t.Fatalf("plan commit = %q, want %q", plan.CommitSHA, commit)
	}
	applyRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+syncInfo.ID+"/apply", map[string]any{
		"expected_commit_sha": plan.CommitSHA,
	})
	requireStatus(t, applyRes, http.StatusOK)

	listRes := server.api(t, http.MethodGet, "/api/v1/backups", nil)
	requireStatus(t, listRes, http.StatusOK)
	var list m61BackupList
	listRes.decode(t, &list)
	var gitBackup m61BackupListItem
	for _, item := range list.Backups {
		if item.Name == "smoke-pause-git-backup" {
			gitBackup = item
		}
	}
	if gitBackup.ID == "" || gitBackup.ManagedBy != "git:smoke-pause-sync" || gitBackup.Schedule == nil {
		t.Fatalf("gitops backup = %+v, want git-managed active schedule", gitBackup)
	}

	pauseRes := server.api(t, http.MethodPost, "/api/v1/backups/pause-all", nil)
	requireStatus(t, pauseRes, http.StatusOK)
	var paused m61PauseResponse
	pauseRes.decode(t, &paused)
	if !paused.Paused || paused.AffectedCount != 1 || paused.GitopsUnaffectedCount != 1 {
		t.Fatalf("pause-all response = %+v, want affected=1 gitops=1", paused)
	}
	state := getState(t, server)
	if !state.BackupsPaused {
		t.Fatal("state.backups_paused = false after pause-all")
	}
	listRes = server.api(t, http.MethodGet, "/api/v1/backups", nil)
	requireStatus(t, listRes, http.StatusOK)
	list = m61BackupList{}
	listRes.decode(t, &list)
	for _, item := range list.Backups {
		if item.Name == "smoke-pause-ui-backup" || item.Name == "smoke-pause-git-backup" {
			if item.Schedule == nil || !item.Schedule.Enabled {
				t.Fatalf("%s schedule.enabled was mutated by global pause: %+v", item.Name, item.Schedule)
			}
		}
	}

	// Next accelerated tick: GitOps backup must run, UI-managed backup must stay skipped.
	gitRuns := m61WaitForBackupRun(t, server, gitBackup.ID)
	uiRuns := m61RunsForBackup(t, server, uiBackup.ID)
	if len(uiRuns) != 0 {
		t.Fatalf("UI-managed backup triggered while globally paused: %+v", uiRuns)
	}
	_ = waitForRunTerminal(t, server, gitRuns[0].ID)

	resumeRes := server.api(t, http.MethodPost, "/api/v1/backups/resume-all", nil)
	requireStatus(t, resumeRes, http.StatusOK)
	var resumed m61ResumeResponse
	resumeRes.decode(t, &resumed)
	if resumed.Paused || resumed.AffectedCount != 1 {
		t.Fatalf("resume-all response = %+v, want affected=1", resumed)
	}
	state = getState(t, server)
	if state.BackupsPaused {
		t.Fatal("state.backups_paused = true after resume-all")
	}

	// Following accelerated tick: resumed UI-managed backup must trigger again.
	uiRuns = m61WaitForBackupRun(t, server, uiBackup.ID)
	_ = waitForRunTerminal(t, server, uiRuns[0].ID)
}

func TestM61RunLogsPersistenceAndCleanupSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin)

	repoDir := filepath.Join(t.TempDir(), "runlog-repo")
	repoRes := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "smoke-runlog-repo", "type": "local", "location": repoDir,
		"origin": "init", "password": smokeRepoPassword,
	})
	requireStatus(t, repoRes, http.StatusCreated)
	var repo repository
	repoRes.decode(t, &repo)

	sourceDir := filepath.Join(t.TempDir(), "runlog-source")
	writeFile(t, filepath.Join(sourceDir, "alpha.txt"), "runlog v1\n")
	sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "smoke-runlog-source", "paths": []string{sourceDir},
	})
	requireStatus(t, sourceRes, http.StatusCreated)
	var source source
	sourceRes.decode(t, &source)

	backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "smoke-runlog-backup", "repo_id": repo.ID, "source_id": source.ID,
		"sources": []string{sourceDir},
	})
	requireStatus(t, backupRes, http.StatusCreated)
	var backupRecord backup
	backupRes.decode(t, &backupRecord)

	firstRun := startBackup(t, server, backupRecord.ID)
	firstCompleted := waitForRunTerminal(t, server, firstRun.ID)
	requireCompletedRun(t, firstCompleted)

	logRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(firstRun.ID)+"/log", nil)
	requireStatus(t, logRes, http.StatusOK)
	var logBody m61RunLog
	logRes.decode(t, &logBody)
	if !logBody.Available || logBody.RunID != firstRun.ID || strings.TrimSpace(logBody.Content) == "" {
		t.Fatalf("persisted run log = %+v, want non-empty content", logBody)
	}
	if logBody.SizeBytes != len([]byte(logBody.Content)) {
		t.Fatalf("run log size_bytes = %d, want %d", logBody.SizeBytes, len([]byte(logBody.Content)))
	}
	if strings.Contains(logBody.Content, smokeRepoPassword) {
		t.Fatal("persisted run log leaked the repository password")
	}

	// Second snapshot so restic forget keep_last=1 removes the first one.
	writeFile(t, filepath.Join(sourceDir, "beta.txt"), "runlog v2\n")
	time.Sleep(1100 * time.Millisecond)
	secondRun := startBackup(t, server, backupRecord.ID)
	secondCompleted := waitForRunTerminal(t, server, secondRun.ID)
	requireCompletedRun(t, secondCompleted)

	secondLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(secondRun.ID)+"/log", nil)
	requireStatus(t, secondLogRes, http.StatusOK)
	var secondLog m61RunLog
	secondLogRes.decode(t, &secondLog)
	if !secondLog.Available || strings.TrimSpace(secondLog.Content) == "" {
		t.Fatalf("second run log = %+v, want available", secondLog)
	}

	// Run a real forget/prune job step: logs inside the 10-minute protection
	// window must remain readable even though the first snapshot is gone.
	forgetJob := createJob(t, server, map[string]any{
		"name": "smoke-runlog-forget", "mode": "graph",
		"definition": map[string]any{"steps": []any{
			map[string]any{
				"id": "forget", "action": "forget",
				"params": map[string]any{"repo_id": repo.ID, "keep_last": 1, "prune": true},
			},
		}},
	})
	jobRunID := runJob(t, server, forgetJob.ID)
	forgetRun := waitForJobRun(t, server, jobRunID, func(r jobRun) bool {
		return jobRunTerminal(r.Status)
	})
	if forgetRun.Status != "completed" && forgetRun.Status != "completed_with_warnings" {
		t.Fatalf("forget job status = %q, want completed (steps: %+v)", forgetRun.Status, forgetRun.Steps)
	}

	staleLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(firstRun.ID)+"/log", nil)
	requireStatus(t, staleLogRes, http.StatusOK)
	var staleLog m61RunLog
	staleLogRes.decode(t, &staleLog)
	if !staleLog.Available || staleLog.Content == "" {
		t.Fatalf("protected recent run log was deleted: %+v", staleLog)
	}

	// Age the runs/logs past the protection window, then drive a successful
	// direct restic snapshots refresh to trigger diff cleanup.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(server.dataDir, "data", "drey.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open smoke database: %v", err)
	}
	if _, err := db.Exec(`UPDATE run_logs SET created_at = '2026-01-01T00:00:00.000000000Z'`); err != nil {
		_ = db.Close()
		t.Fatalf("age run_logs: %v", err)
	}
	if _, err := db.Exec(`UPDATE runs SET started_at = started_at - 1200000, finished_at = CASE WHEN finished_at IS NULL THEN NULL ELSE finished_at - 1200000 END`); err != nil {
		_ = db.Close()
		t.Fatalf("age runs: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close smoke database: %v", err)
	}
	refreshed := listSnapshots(t, server, repo.ID)
	if refreshed.Count != 1 {
		t.Fatalf("snapshot count after refresh = %d, want 1", refreshed.Count)
	}
	staleLogRes = server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(firstRun.ID)+"/log", nil)
	requireStatus(t, staleLogRes, http.StatusOK)
	staleLog = m61RunLog{}
	staleLogRes.decode(t, &staleLog)
	if staleLog.Available || staleLog.Content != "" || staleLog.SizeBytes != 0 {
		t.Fatalf("stale snapshot run log was not cleaned up after protection window: %+v", staleLog)
	}
	liveLogRes := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(secondRun.ID)+"/log", nil)
	requireStatus(t, liveLogRes, http.StatusOK)
	var liveLog m61RunLog
	liveLogRes.decode(t, &liveLog)
	if !liveLog.Available || liveLog.Content != secondLog.Content {
		t.Fatalf("live snapshot run log was removed or changed: %+v", liveLog)
	}
	if snapshots := listSnapshots(t, server, repo.ID); snapshots.Count != 1 {
		t.Fatalf("snapshot count after forget = %d, want 1", snapshots.Count)
	}
}
