//go:build smoke

package smoke

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// TestM7AuthSessionMatrixSmoke covers the M7 Wave 2B auth/session gaps that
// are not already exercised by the owner/PAT lifecycle and CSRF smoke suites:
// PAT denial on cookie-only routes, PAT expiry, forged/malformed CSRF headers,
// and secret-free logs across all of them.
func TestM7AuthSessionMatrixSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)
	cookie := smokeSessionCookie(t, server)

	type ownerToken struct {
		ID        string     `json:"id"`
		Token     string     `json:"token"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
	}
	createToken := func(name string, expiresInDays int) ownerToken {
		t.Helper()
		res := m61Request(t, server, http.MethodPost, "/api/v1/auth/tokens", map[string]any{
			"name":            name,
			"expires_in_days": expiresInDays,
		}, map[string]string{"Cookie": "drey_session=" + cookie})
		requireStatus(t, res, http.StatusCreated)
		var token ownerToken
		res.decode(t, &token)
		if token.ID == "" || !strings.HasPrefix(token.Token, "drey_pat_") {
			t.Fatalf("created PAT metadata incomplete: id_set=%v prefix_ok=%v",
				token.ID != "", strings.HasPrefix(token.Token, "drey_pat_"))
		}
		return token
	}

	pat := createToken("m7-matrix-pat", 0)
	if pat.ExpiresAt != nil {
		t.Fatal("never-expiring PAT unexpectedly has expires_at")
	}

	// PATs are valid API credentials but cannot use cookie-only admin routes.
	denied := []struct {
		method  string
		path    string
		payload any
	}{
		{http.MethodGet, "/api/v1/auth/tokens", nil},
		{http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "m7-pat-must-not-create"}},
		{http.MethodDelete, "/api/v1/auth/tokens/" + url.PathEscape(pat.ID), nil},
		{http.MethodPost, "/api/v1/auth/password", map[string]any{
			"current_password": smokeOwnerPassword,
			"new_password":     "m7-matrix-new-owner-password-2026",
		}},
	}
	for _, tc := range denied {
		res := m61Request(t, server, tc.method, tc.path, tc.payload, map[string]string{
			"Authorization": "Bearer " + pat.Token,
		})
		requireStatus(t, res, http.StatusForbidden)
		requireBodyContains(t, res, "cookie_session_required")
	}
	stillOK := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer " + pat.Token,
	})
	requireStatus(t, stillOK, http.StatusOK)
	listRes := m61Request(t, server, http.MethodGet, "/api/v1/auth/tokens", nil, map[string]string{
		"Cookie": "drey_session=" + cookie,
	})
	requireStatus(t, listRes, http.StatusOK)
	if strings.Contains(string(listRes.Body), "m7-pat-must-not-create") {
		t.Fatal("PAT POST /auth/tokens was rejected but still created a token")
	}

	// Expired PATs are rejected with 401. The API only mints future expiry,
	// so age the stored row directly (same pattern as run-log retention).
	expiring := createToken("m7-matrix-expiring", 1)
	if expiring.ExpiresAt == nil {
		t.Fatal("expiring PAT is missing expires_at")
	}
	dbPath := filepath.Join(server.dataDir, "data", "drey.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open smoke database: %v", err)
	}
	result, err := db.Exec(`UPDATE owner_api_tokens SET expires_at = ? WHERE id = ?`,
		"2020-01-01T00:00:00.000000000Z", expiring.ID)
	if err != nil {
		_ = db.Close()
		t.Fatalf("age PAT expires_at: %v", err)
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		_ = db.Close()
		t.Fatalf("aged PAT rows affected = %d, err = %v, want 1", affected, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close smoke database: %v", err)
	}
	expiredProbe := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer " + expiring.Token,
	})
	requireStatus(t, expiredProbe, http.StatusUnauthorized)

	unknownProbe := m61Request(t, server, http.MethodGet, "/api/v1/state", nil, map[string]string{
		"Authorization": "Bearer drey_pat_m7_unknown_token_2026",
	})
	requireStatus(t, unknownProbe, http.StatusUnauthorized)

	// CSRF boundary: forged Origin without Sec-Fetch-Site, cross-site without
	// Origin, and an unrecognized Sec-Fetch-Site value must all be 403 and must
	// never persist a resource.
	csrfCases := []struct {
		name    string
		headers map[string]string
	}{
		{
			name: "forged origin without sec-fetch-site",
			headers: map[string]string{
				"Cookie": "drey_session=" + cookie,
				"Origin": "https://evil.example",
			},
		},
		{
			name: "cross-site without origin",
			headers: map[string]string{
				"Cookie":         "drey_session=" + cookie,
				"Sec-Fetch-Site": "cross-site",
			},
		},
		{
			name: "unrecognized sec-fetch-site",
			headers: map[string]string{
				"Cookie":         "drey_session=" + cookie,
				"Sec-Fetch-Site": "same-site",
				"Origin":         "https://evil.example",
			},
		},
	}
	for i, tc := range csrfCases {
		name := fmt.Sprintf("m7-csrf-rejected-%d", i)
		res := m61Request(t, server, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  name,
			"paths": []string{server.browseRoot},
		}, tc.headers)
		requireStatus(t, res, http.StatusForbidden)
	}
	sourceListRes := server.api(t, http.MethodGet, "/api/v1/sources", nil)
	requireStatus(t, sourceListRes, http.StatusOK)
	var sources sourceList
	sourceListRes.decode(t, &sources)
	for _, src := range sources.Sources {
		if strings.HasPrefix(src.Name, "m7-csrf-rejected-") {
			t.Fatalf("rejected CSRF request persisted source %q", src.Name)
		}
	}

	logs := server.logs.String()
	for _, secret := range []string{pat.Token, expiring.Token} {
		if strings.Contains(logs, secret) {
			t.Fatal("server logs leaked a PAT plaintext value")
		}
	}
}

// TestM7InputAndImmutabilityMatrixSmoke covers M7 Wave 2B input validation and
// reference/immutability boundaries that were previously only exercised by
// in-process unit tests.
func TestM7InputAndImmutabilityMatrixSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	repo := createSmokeRepo(t, server, "m7-matrix-repo")
	sourceDir := filepath.Join(t.TempDir(), "m7-matrix-source")
	writeFile(t, filepath.Join(sourceDir, "payload.txt"), "matrix payload\n")
	src := m63CreateSource(t, server, "m7-matrix-source", []string{sourceDir})

	t.Run("filesystem browse rejects encoded traversal and control characters", func(t *testing.T) {
		root := filepath.Join(server.browseRoot, "m7-matrix-tree")
		if err := os.MkdirAll(root, 0o750); err != nil {
			t.Fatalf("create browse fixture: %v", err)
		}
		writeFile(t, filepath.Join(root, "inside.txt"), "inside\n")
		encodedRoot := url.QueryEscape(root)
		cases := []struct {
			name  string
			query string
		}{
			{"percent-encoded dot-dot slash", encodedRoot + "%2F%2E%2E%2F"},
			{"mixed literal slash encoded dot-dot", encodedRoot + "/%2e%2e/"},
			{"encoded backslash traversal", encodedRoot + "%2F..%5C"},
			{"null byte path", encodedRoot + "%00"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := server.api(t, http.MethodGet, "/api/v1/fs/tree?path="+tc.query, nil)
				requireStatus(t, res, http.StatusBadRequest)
				if tc.name != "null byte path" {
					requireBodyContains(t, res, "..")
				}
			})
		}
	})

	t.Run("empty and illegal resource names are rejected without side effects", func(t *testing.T) {
		for _, name := range []string{"", "   ", "bad name!", "../escape", strings.Repeat("a", 65)} {
			res := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
				"name": name, "type": "local", "location": filepath.Join(t.TempDir(), "invalid-repo"),
				"origin": "init", "password": "m7-invalid-repo-password",
			})
			requireStatus(t, res, http.StatusBadRequest)
		}
		for _, name := range []string{"", "   "} {
			res := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
				"name": name, "paths": []string{server.browseRoot},
			})
			requireStatus(t, res, http.StatusBadRequest)
		}
		agentRes := server.api(t, http.MethodPost, "/api/v1/agents", map[string]any{"name": "   "})
		requireStatus(t, agentRes, http.StatusBadRequest)
		hookRes := server.api(t, http.MethodPost, "/api/v1/hooks", map[string]any{
			"name": "   ", "type": "http", "config": map[string]any{"url": "https://hooks.example.test/m7"},
		})
		requireStatus(t, hookRes, http.StatusBadRequest)
		syncRes := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
			"name": "   ", "repo_url": "https://example.invalid/m7/repo.git",
			"branch": "main", "auth_type": "none",
		})
		requireStatus(t, syncRes, http.StatusBadRequest)
		backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name": "   ", "repo_id": repo.ID, "source_id": src.ID,
		})
		requireStatus(t, backupRes, http.StatusBadRequest)
		providerRes := server.api(t, http.MethodPost, "/api/v1/git-providers", map[string]any{
			"name": "   ", "provider_type": "github", "base_url": "https://github.com", "auth_type": "none",
		})
		requireStatus(t, providerRes, http.StatusBadRequest)

		reposRes := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, reposRes, http.StatusOK)
		var repos repositoryList
		reposRes.decode(t, &repos)
		if len(repos.Repositories) != 1 || repos.Repositories[0].ID != repo.ID {
			t.Fatalf("invalid repo names persisted rows: %+v", repos.Repositories)
		}
		sourcesRes := server.api(t, http.MethodGet, "/api/v1/sources", nil)
		requireStatus(t, sourcesRes, http.StatusOK)
		var sources sourceList
		sourcesRes.decode(t, &sources)
		if len(sources.Sources) != 1 || sources.Sources[0].ID != src.ID {
			t.Fatalf("invalid source names persisted rows: %+v", sources.Sources)
		}
	})

	t.Run("invalid cron, timezone, overlap and duplicate backup names are rejected", func(t *testing.T) {
		base := func(name string, schedule map[string]any) map[string]any {
			return map[string]any{
				"name": name, "repo_id": repo.ID, "source_id": src.ID, "schedule": schedule,
			}
		}
		invalid := []struct {
			name     string
			schedule map[string]any
			want     string
		}{
			{"malformed", map[string]any{"enabled": true, "cron_expr": "not a cron", "timezone": "UTC", "overlap_policy": "skip"}, "cron_expr"},
			{"out of range", map[string]any{"enabled": true, "cron_expr": "0 25 * * *", "timezone": "UTC", "overlap_policy": "skip"}, "cron_expr"},
			{"cron tz prefix", map[string]any{"enabled": true, "cron_expr": "CRON_TZ=UTC 0 2 * * *", "timezone": "UTC", "overlap_policy": "skip"}, "CRON_TZ"},
			{"bad timezone", map[string]any{"enabled": true, "cron_expr": "0 2 * * *", "timezone": "Mars/Olympus", "overlap_policy": "skip"}, "timezone"},
			{"bad overlap", map[string]any{"enabled": true, "cron_expr": "0 2 * * *", "timezone": "UTC", "overlap_policy": "parallel"}, "overlap_policy"},
		}
		for i, tc := range invalid {
			res := server.api(t, http.MethodPost, "/api/v1/backups",
				base(fmt.Sprintf("m7-invalid-cron-%d", i), tc.schedule))
			requireStatus(t, res, http.StatusBadRequest)
			requireBodyContains(t, res, tc.want)
		}

		validRes := server.api(t, http.MethodPost, "/api/v1/backups", base("m7-valid-cron", map[string]any{
			"enabled": true, "cron_expr": "0 2 * * *", "timezone": "UTC", "overlap_policy": "skip",
		}))
		requireStatus(t, validRes, http.StatusCreated)
		var created backup
		validRes.decode(t, &created)
		if created.Schedule == nil || created.Schedule.CronExpr != "0 2 * * *" {
			t.Fatalf("created backup schedule = %+v", created.Schedule)
		}

		dupRes := server.api(t, http.MethodPost, "/api/v1/backups", base("m7-valid-cron", nil))
		requireStatus(t, dupRes, http.StatusConflict)

		badPatch := server.api(t, http.MethodPatch, "/api/v1/backups/"+url.PathEscape(created.ID), map[string]any{
			"schedule": map[string]any{"enabled": true, "cron_expr": "61 * * * *", "timezone": "UTC", "overlap_policy": "skip"},
		})
		requireStatus(t, badPatch, http.StatusBadRequest)
		requireBodyContains(t, badPatch, "cron_expr")
		storedRes := server.api(t, http.MethodGet, "/api/v1/backups/"+url.PathEscape(created.ID), nil)
		requireStatus(t, storedRes, http.StatusOK)
		var stored backup
		storedRes.decode(t, &stored)
		if stored.Schedule == nil || stored.Schedule.CronExpr != "0 2 * * *" {
			t.Fatalf("rejected schedule patch mutated stored schedule: %+v", stored.Schedule)
		}

		jobDoc := fmt.Sprintf(`version: 1
name: m7-invalid-cron-job
on:
  cron: "not a cron"
  timezone: UTC
steps:
  - id: check
    uses: check
    with:
      repo_name: %s
`, repo.Name)
		jobRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": jobDoc})
		requireStatus(t, jobRes, http.StatusBadRequest)
		requireBodyContains(t, jobRes, "cron")
	})

	t.Run("local repository location is immutable", func(t *testing.T) {
		movedLocation := filepath.Join(t.TempDir(), "m7-moved-repo")
		res := server.api(t, http.MethodPatch, "/api/v1/repos/"+url.PathEscape(repo.ID), map[string]any{
			"location": movedLocation,
		})
		requireStatus(t, res, http.StatusBadRequest)
		requireBodyContains(t, res, "local repository location cannot be changed")

		afterRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repo.ID), nil)
		requireStatus(t, afterRes, http.StatusOK)
		var after repository
		afterRes.decode(t, &after)
		if after.Location != repo.Location {
			t.Fatalf("rejected move changed repository location: %q -> %q", repo.Location, after.Location)
		}
		if _, err := os.Stat(movedLocation); !os.IsNotExist(err) {
			t.Fatalf("rejected move touched destination path: %v", err)
		}

		// An equivalent normalized spelling is accepted as a no-op.
		sameRes := server.api(t, http.MethodPatch, "/api/v1/repos/"+url.PathEscape(repo.ID), map[string]any{
			"location": strings.TrimRight(repo.Location, "/") + "//",
		})
		requireStatus(t, sameRes, http.StatusOK)
	})

	t.Run("referenced git provider delete returns 409", func(t *testing.T) {
		const providerSecret = "m7-provider-fake-pat-2026"
		createRes := server.api(t, http.MethodPost, "/api/v1/git-providers", map[string]any{
			"name":          "m7-matrix-provider",
			"provider_type": "github",
			"base_url":      "https://github.com",
			"auth_type":     "token",
			"auth_secret":   providerSecret,
		})
		requireStatus(t, createRes, http.StatusCreated)
		if strings.Contains(string(createRes.Body), providerSecret) {
			t.Fatal("git provider create response leaked auth secret")
		}
		var provider struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			HasAuthSecret bool   `json:"has_auth_secret"`
			UsedByCount   int    `json:"used_by_count"`
		}
		createRes.decode(t, &provider)
		if provider.ID == "" || provider.Name != "m7-matrix-provider" ||
			!provider.HasAuthSecret || provider.UsedByCount != 0 {
			t.Fatalf("created git provider = %+v", provider)
		}

		syncRes := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
			"name":        "m7-provider-sync",
			"repo_url":    "https://example.invalid/m7/provider.git",
			"branch":      "main",
			"scan_paths":  []string{"bundle"},
			"provider_id": provider.ID,
		})
		requireStatus(t, syncRes, http.StatusCreated)
		var syncInfo struct {
			ID         string `json:"id"`
			ProviderID string `json:"provider_id"`
		}
		syncRes.decode(t, &syncInfo)
		if syncInfo.ID == "" || syncInfo.ProviderID != provider.ID {
			t.Fatalf("bound sync = %+v, want provider_id %q", syncInfo, provider.ID)
		}

		blocked := server.api(t, http.MethodDelete, "/api/v1/git-providers/"+url.PathEscape(provider.ID), nil)
		requireStatus(t, blocked, http.StatusConflict)
		requireBodyContains(t, blocked, "referenced by a sync")
		stillProvider := server.api(t, http.MethodGet, "/api/v1/git-providers/"+url.PathEscape(provider.ID), nil)
		requireStatus(t, stillProvider, http.StatusOK)

		requireStatus(t, server.api(t, http.MethodDelete, "/api/v1/syncs/"+url.PathEscape(syncInfo.ID), nil), http.StatusNoContent)
		requireStatus(t, server.api(t, http.MethodDelete, "/api/v1/git-providers/"+url.PathEscape(provider.ID), nil), http.StatusNoContent)
	})
}

// TestM7GitOpsQueuedWebhook202Smoke proves that a signed webhook arriving while
// an apply is in flight is accepted and queued with HTTP 202 instead of racing
// the apply lock. A local HTTPS git smart-HTTP server (git http-backend behind
// httptest.NewTLSServer) deterministically blocks the apply fetch until the
// webhook has been delivered, while also verifying in-process PAT hygiene (PAT
// sent via HTTP BasicAuth in memory and never persisted to .git/config, the
// worktree, server logs, or API responses).
func TestM7GitOpsQueuedWebhook202Smoke(t *testing.T) {
	resticBin := requireRestic(t)
	execPathOut, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatalf("git --exec-path failed: %v", err)
	}
	backendPath := filepath.Join(strings.TrimSpace(string(execPathOut)), "git-http-backend")
	if _, err := os.Stat(backendPath); err != nil {
		t.Fatalf("git-http-backend not found at %s: %v", backendPath, err)
	}

	gitRepo := newGitopsSmokeGitRepo(t)
	gitRepo.run(gitRepo.bare, "config", "http.uploadpack", "true")

	const smokePAT = "ghp_m7_queued_smoke_pat_20261226"
	var (
		blockFetch  atomic.Bool
		fetchPaused atomic.Bool
		authSeen    atomic.Bool
		releaseCh   = make(chan struct{})
	)
	var releaseOnce atomic.Bool
	release := func() {
		if releaseOnce.CompareAndSwap(false, true) {
			close(releaseCh)
		}
	}
	t.Cleanup(release)

	gitHTTPS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "x-access-token" || pass != smokePAT {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		authSeen.Store(true)
		if blockFetch.Load() {
			fetchPaused.Store(true)
			select {
			case <-releaseCh:
			case <-r.Context().Done():
				return
			}
		}
		cgiHandler := &cgi.Handler{
			Path: backendPath,
			Dir:  gitRepo.root,
			Env: []string{
				"GIT_PROJECT_ROOT=" + gitRepo.root,
				"GIT_HTTP_EXPORT_ALL=1",
			},
		}
		cgiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(gitHTTPS.Close)

	caFile := filepath.Join(t.TempDir(), "git-ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: gitHTTPS.Certificate().Raw})
	writeFile(t, caFile, string(caPEM))

	server := startDreyServerWithEnv(t, resticBin,
		"SSL_CERT_FILE="+caFile,
		"DREY_LOG_LEVEL=debug",
	)

	sourceDirA := filepath.Join(t.TempDir(), "m7-queue-source-a")
	sourceDirB := filepath.Join(t.TempDir(), "m7-queue-source-b")
	for _, dir := range []string{sourceDirA, sourceDirB} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create source dir %s: %v", dir, err)
		}
	}
	writeFile(t, filepath.Join(sourceDirA, "a.txt"), "commit one payload\n")
	writeFile(t, filepath.Join(sourceDirB, "b.txt"), "commit two payload\n")

	bundleFor := func(paths ...string) string {
		var quoted []string
		for _, path := range paths {
			quoted = append(quoted, "      - "+fmt.Sprintf("%q", path))
		}
		return "version: 1\nsources:\n  - name: m7-queue-source\n    paths:\n" +
			strings.Join(quoted, "\n") + "\n"
	}
	commit1 := gitRepo.commit(map[string]string{"bundle/base.yaml": bundleFor(sourceDirA)})

	createRes := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
		"name":        "m7-queue-sync",
		"repo_url":    gitHTTPS.URL + "/repo.git",
		"branch":      "main",
		"scan_paths":  []string{"bundle"},
		"auth_type":   "token",
		"auth_secret": smokePAT,
		"auto_apply":  true,
	})
	requireStatus(t, createRes, http.StatusCreated)
	if strings.Contains(string(createRes.Body), smokePAT) {
		t.Fatal("sync create response leaked PAT")
	}
	var syncInfo gitopsSmokeSync
	createRes.decode(t, &syncInfo)
	if syncInfo.ID == "" || syncInfo.WebhookSecret == "" {
		t.Fatalf("created sync missing id or webhook secret: id_set=%v secret_set=%v",
			syncInfo.ID != "", syncInfo.WebhookSecret != "")
	}

	planRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+url.PathEscape(syncInfo.ID)+"/plan", nil)
	requireStatus(t, planRes, http.StatusOK)
	var initialPlan gitopsSmokePlan
	planRes.decode(t, &initialPlan)
	if initialPlan.CommitSHA != commit1 {
		t.Fatalf("initial plan commit = %q, want %q", initialPlan.CommitSHA, commit1)
	}
	if !authSeen.Load() {
		t.Fatal("HTTPS git server did not receive in-process BasicAuth PAT")
	}
	applyRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+url.PathEscape(syncInfo.ID)+"/apply", map[string]any{
		"expected_commit_sha": commit1,
	})
	requireStatus(t, applyRes, http.StatusOK)
	var initialApplied gitopsSmokeApplyResult
	applyRes.decode(t, &initialApplied)
	if initialApplied.Status != "succeeded" {
		t.Fatalf("initial apply status = %q, want succeeded", initialApplied.Status)
	}

	// Commit 2 adds a second source path; block the apply's HTTPS fetch so the
	// webhook below deterministically lands while Applying is true.
	commit2 := gitRepo.commit(map[string]string{"bundle/base.yaml": bundleFor(sourceDirA, sourceDirB)})
	blockFetch.Store(true)

	cookie := smokeSessionCookie(t, server)
	type applyOutcome struct {
		status int
		body   []byte
		err    error
	}
	applyCh := make(chan applyOutcome, 1)
	go func() {
		body, _ := json.Marshal(map[string]any{"expected_commit_sha": commit2})
		res, err := smokeHTTPDo(server, http.MethodPost,
			"/api/v1/syncs/"+url.PathEscape(syncInfo.ID)+"/apply", body,
			map[string]string{"Content-Type": "application/json", "Cookie": "drey_session=" + cookie})
		if err != nil {
			applyCh <- applyOutcome{err: err}
			return
		}
		applyCh <- applyOutcome{status: res.Status, body: res.Body}
	}()

	deadline := time.Now().Add(asyncTimeout)
	for time.Now().Before(deadline) {
		select {
		case outcome := <-applyCh:
			t.Fatalf("apply finished before blocking on git fetch: status=%d err=%v body=%s",
				outcome.status, outcome.err, truncateBody(outcome.body))
		default:
		}
		if fetchPaused.Load() {
			break
		}
		time.Sleep(pollInterval)
	}
	if !fetchPaused.Load() {
		t.Fatalf("HTTPS git fetch did not block within %s", asyncTimeout)
	}

	stateRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+url.PathEscape(syncInfo.ID), nil)
	requireStatus(t, stateRes, http.StatusOK)
	var applyState struct {
		Applying       bool `json:"applying"`
		QueuedWebhooks int  `json:"queued_webhooks"`
	}
	stateRes.decode(t, &applyState)
	if !applyState.Applying {
		t.Fatal("sync.applying = false while apply fetch is blocked")
	}

	webhookBody := []byte(fmt.Sprintf(`{"ref":"refs/heads/main","after":%q}`, commit2))
	webhookRes := gitopsSmokeRawRequest(t, server, http.MethodPost,
		"/hooks/generic/sync/"+url.PathEscape(syncInfo.Name), webhookBody,
		map[string]string{
			"Authorization": "Bearer " + syncInfo.WebhookSecret,
			"Content-Type":  "application/json",
		})
	requireStatus(t, webhookRes, http.StatusAccepted)
	var webhookResp struct {
		Status    string `json:"status"`
		SyncID    string `json:"sync_id"`
		Triggered bool   `json:"triggered"`
		Queued    bool   `json:"queued"`
	}
	webhookRes.decode(t, &webhookResp)
	if webhookResp.Status != "queued" || !webhookResp.Queued || webhookResp.Triggered ||
		webhookResp.SyncID != syncInfo.ID {
		t.Fatalf("webhook during apply = %+v, want queued 202 for sync %s", webhookResp, syncInfo.ID)
	}
	queuedRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+url.PathEscape(syncInfo.ID), nil)
	requireStatus(t, queuedRes, http.StatusOK)
	applyState = struct {
		Applying       bool `json:"applying"`
		QueuedWebhooks int  `json:"queued_webhooks"`
	}{}
	queuedRes.decode(t, &applyState)
	if applyState.QueuedWebhooks < 1 {
		t.Fatalf("sync queued_webhooks = %d, want >= 1", applyState.QueuedWebhooks)
	}

	blockFetch.Store(false)
	release()
	select {
	case outcome := <-applyCh:
		if outcome.err != nil {
			t.Fatalf("blocked apply request failed: %v", outcome.err)
		}
		if outcome.status != http.StatusOK {
			t.Fatalf("blocked apply status = %d, want 200: %s", outcome.status, truncateBody(outcome.body))
		}
		var applied gitopsSmokeApplyResult
		if err := json.Unmarshal(outcome.body, &applied); err != nil {
			t.Fatalf("decode blocked apply response: %v", err)
		}
		if applied.Status != "succeeded" || applied.CommitSHA != commit2 {
			t.Fatalf("blocked apply result = status %q commit %q, want succeeded/%s",
				applied.Status, applied.CommitSHA, commit2)
		}
	case <-time.After(asyncTimeout):
		t.Fatalf("blocked apply did not finish within %s after release", asyncTimeout)
	}

	// The coalesced queued-webhook refresh must run and converge the second
	// source path; poll for its webhook:queued audit instead of sleeping.
	deadline = time.Now().Add(asyncTimeout)
	queuedRefreshSeen := false
	for time.Now().Before(deadline) {
		auditRes := server.api(t, http.MethodGet,
			"/api/v1/syncs/"+url.PathEscape(syncInfo.ID)+"/audits?limit=100", nil)
		requireStatus(t, auditRes, http.StatusOK)
		var audits gitopsSmokeAuditList
		auditRes.decode(t, &audits)
		for _, entry := range audits.Audits {
			if entry.Action == "sync.plan" && entry.Actor == "webhook:queued" {
				queuedRefreshSeen = true
			}
		}
		if queuedRefreshSeen {
			break
		}
		time.Sleep(pollInterval)
	}
	if !queuedRefreshSeen {
		t.Fatal("queued webhook did not trigger a coalesced webhook:queued refresh plan")
	}

	sourcesRes := server.api(t, http.MethodGet, "/api/v1/sources", nil)
	requireStatus(t, sourcesRes, http.StatusOK)
	var sources sourceList
	sourcesRes.decode(t, &sources)
	var queueSource *source
	for i := range sources.Sources {
		if sources.Sources[i].Name == "m7-queue-source" {
			queueSource = &sources.Sources[i]
			break
		}
	}
	if queueSource == nil || len(queueSource.Paths) != 2 ||
		queueSource.Paths[0] != sourceDirA || queueSource.Paths[1] != sourceDirB {
		t.Fatalf("converged source = %+v, want both commit-2 paths", queueSource)
	}

	// Credential hygiene assertions for in-process go-git: neither the
	// plaintext PAT nor its BasicAuth base64 encoding may appear in .git/config,
	// .git metadata files (FETCH_HEAD, packed-refs, logs/**; skipping objects/),
	// any worktree file, DEBUG server logs, or API responses.
	smokePATBasic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + smokePAT))
	assertNoPAT := func(label string, data []byte) {
		t.Helper()
		text := string(data)
		if strings.Contains(text, smokePAT) || strings.Contains(text, smokePATBasic) {
			t.Fatalf("%s leaked GitOps PAT or BasicAuth encoding", label)
		}
	}
	assertNoPAT("sync create response", createRes.Body)
	assertNoPAT("sync plan response", planRes.Body)
	assertNoPAT("sync apply response", applyRes.Body)
	assertNoPAT("sync state response", stateRes.Body)
	assertNoPAT("sync queued response", queuedRes.Body)
	assertNoPAT("sync webhook response", webhookRes.Body)
	assertNoPAT("sources response", sourcesRes.Body)

	workDir := filepath.Join(server.dataDir, "gitops", syncInfo.ID)
	gitObjectsDir := filepath.Join(workDir, ".git", "objects")
	cfgBytes, err := os.ReadFile(filepath.Join(workDir, ".git", "config"))
	if err != nil {
		t.Fatalf("read sync .git/config: %v", err)
	}
	assertNoPAT("sync .git/config", cfgBytes)
	lowerCfg := strings.ToLower(string(cfgBytes))
	if strings.Contains(lowerCfg, "extraheader") || strings.Contains(lowerCfg, "authorization") {
		t.Fatalf("sync .git/config persisted auth header:\n%s", string(cfgBytes))
	}
	for _, meta := range []string{"config", "FETCH_HEAD", "packed-refs"} {
		metaPath := filepath.Join(workDir, ".git", meta)
		if data, readErr := os.ReadFile(metaPath); readErr == nil {
			assertNoPAT(".git/"+meta, data)
		} else if !os.IsNotExist(readErr) {
			t.Fatalf("read %s: %v", metaPath, readErr)
		}
	}
	if err := filepath.WalkDir(workDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == gitObjectsDir && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		assertNoPAT("workspace file "+path, data)
		return nil
	}); err != nil {
		t.Fatalf("scan sync workspace: %v", err)
	}
	assertNoPAT("server DEBUG logs", []byte(server.logs.String()))
}
