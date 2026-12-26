//go:build smoke

// Package smoke drives a real drey-server binary as a black box: every
// assertion goes through HTTP, and repository contents are cross-checked with
// the real restic CLI. Build with `make smoke-test` (which also builds the web
// assets and bin/drey-server); a plain `go test ./...` never runs this package.
package smoke

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The response shapes below mirror the public /api/v1 JSON contract. The smoke
// test deliberately re-declares them instead of importing internal packages so
// it remains a genuine black-box test.
type versionInfo struct {
	Component string `json:"component"`
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
}

type stateCounts struct {
	Repos       int `json:"repos"`
	Backups     int `json:"backups"`
	Runs        int `json:"runs"`
	Running     int `json:"running"`
	Interrupted int `json:"interrupted"`
	Failed      int `json:"failed"`
	Jobs        int `json:"jobs"`
	JobRuns     int `json:"job_runs"`
	Snapshots   int `json:"snapshots"`
}

type stateIssue struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	Operation string    `json:"operation,omitempty"`
	Message   string    `json:"message"`
	Warnings  []string  `json:"warnings,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type stateResponse struct {
	Version            versionInfo    `json:"version"`
	DefaultRepoDir     string         `json:"default_repo_dir"`
	DefaultSourceDir   string         `json:"default_source_dir"`
	DefaultTimezone    string         `json:"default_timezone"`
	BackupsPaused      bool           `json:"backups_paused"`
	Repositories       []repository   `json:"repositories"`
	Backups            []backup       `json:"backups"`
	Counts             stateCounts    `json:"counts"`
	SnapshotsAvailable bool           `json:"snapshots_available"`
	SnapshotCounts     map[string]int `json:"snapshot_counts"`
	RecentIssues       []stateIssue   `json:"recent_issues"`
}

type repository struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Location  string `json:"location"`
	ManagedBy string `json:"managed_by"`
	Origin    string `json:"origin"`
	Password  string `json:"password"`
}

type repositoryList struct {
	Repositories []repository `json:"repositories"`
}

type schedule struct {
	Enabled       bool       `json:"enabled"`
	CronExpr      string     `json:"cron_expr"`
	Timezone      string     `json:"timezone"`
	OverlapPolicy string     `json:"overlap_policy"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
}

type backup struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	RepoID    string         `json:"repo_id"`
	SourceID  string         `json:"source_id,omitempty"`
	Sources   []string       `json:"sources"`
	Excludes  []string       `json:"excludes"`
	Tags      []string       `json:"tags"`
	Retention map[string]any `json:"retention,omitempty"`
	Schedule  *schedule      `json:"schedule,omitempty"`
}

type source struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Paths     []string `json:"paths"`
	Excludes  []string `json:"excludes"`
	ManagedBy string   `json:"managed_by"`
}

type sourceList struct {
	Sources []source `json:"sources"`
}

type fsTreeEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir"`
	HasChildren bool   `json:"has_children"`
}

type fsTreeResponse struct {
	Path      string        `json:"path"`
	Entries   []fsTreeEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
}

type jobYAMLResponse struct {
	YAML string `json:"yaml"`
}

type runWarning struct {
	Message string `json:"message"`
	Item    string `json:"item"`
	Source  string `json:"source"`
}

type runSummary struct {
	Warnings []runWarning `json:"warnings"`
}

type run struct {
	ID         string          `json:"id"`
	BackupID   *string         `json:"backup_id,omitempty"`
	RepoID     string          `json:"repo_id"`
	Operation  string          `json:"operation"`
	Status     string          `json:"status"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Summary    json.RawMessage `json:"summary"`
	Error      string          `json:"error,omitempty"`
	Cancelable bool            `json:"cancelable"`
}

type snapshot struct {
	ID       string `json:"id"`
	IsLatest bool   `json:"is_latest"`
}

type snapshotList struct {
	Snapshots []snapshot `json:"snapshots"`
	Count     int        `json:"count"`
}

type job struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Mode       string         `json:"mode"`
	Definition map[string]any `json:"definition"`
	Hooks      map[string]any `json:"hooks"`
	Schedule   *schedule      `json:"schedule,omitempty"`
}

type jobRunWarning struct {
	HookID     string    `json:"hook_id,omitempty"`
	HookName   string    `json:"hook_name,omitempty"`
	Trigger    string    `json:"trigger,omitempty"`
	StatusCode int       `json:"status_code,omitempty"`
	Message    string    `json:"message"`
	At         time.Time `json:"at"`
}

type jobStepRun struct {
	StepID   string `json:"step_id"`
	Action   string `json:"action"`
	Status   string `json:"status"`
	ErrorMsg string `json:"error_msg,omitempty"`
}

type jobRun struct {
	ID       string          `json:"id"`
	Trigger  string          `json:"trigger"`
	Status   string          `json:"status"`
	ErrorMsg string          `json:"error_msg,omitempty"`
	Warnings []jobRunWarning `json:"warnings"`
	Steps    []jobStepRun    `json:"steps"`
	Finished *time.Time      `json:"finished_at,omitempty"`
}

type jobRunTrigger struct {
	JobRunID string `json:"job_run_id"`
}

type hook struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Config    map[string]any `json:"config"`
	HasSecret bool           `json:"has_secret"`
	Enabled   bool           `json:"enabled"`
}

// TestDreySmoke is the M3.5.4 black-box smoke suite. Subtests run sequentially
// and share one real server process plus one real restic repository.
func TestDreySmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	var (
		repo         repository
		backupRecord backup
		sourceDir    string
		firstRun     run
		secondRun    run
	)

	t.Run("startup creates data directories", func(t *testing.T) {
		for _, name := range []string{"restic-repos", "gitops"} {
			path := filepath.Join(server.dataDir, name)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("startup did not create %s: %v", path, err)
			}
			if !info.IsDir() {
				t.Fatalf("%s is not a directory", path)
			}
			perm := info.Mode().Perm()
			if perm&^os.FileMode(0o750) != 0 || perm&0o700 != 0o700 {
				t.Fatalf("%s mode = %04o, want 0750 within umask", path, perm)
			}
		}
	})

	t.Run("health docs and owner auth", func(t *testing.T) {
		health := server.request(t, http.MethodGet, "/healthz", nil, false)
		requireStatus(t, health, http.StatusOK)
		var healthBody struct {
			Status string `json:"status"`
		}
		health.decode(t, &healthBody)
		if healthBody.Status != "ok" {
			t.Fatalf("/healthz status = %q, want ok", healthBody.Status)
		}

		docs := server.request(t, http.MethodGet, "/docs", nil, false)
		requireStatus(t, docs, http.StatusOK)
		if got := docs.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(got), "text/html") {
			t.Fatalf("/docs Content-Type = %q, want text/html", got)
		}
		lowerDocs := strings.ToLower(string(docs.Body))
		if !strings.Contains(lowerDocs, "<html") && !strings.Contains(lowerDocs, "<!doctype html") {
			t.Fatalf("/docs body does not look like HTML: %s", truncateBody(docs.Body))
		}

		// /docs is public, so the schema-only OpenAPI documents its UI fetches
		// must also be readable without authentication. The advertised spec URL
		// and the explicit JSON/YAML document routes are all checked.
		specPath := ""
		for _, candidate := range []string{
			"/api/v1/openapi.yaml",
			"/api/v1/openapi.json",
			"/api/v1/openapi-3.0.yaml",
			"/api/v1/openapi-3.0.json",
		} {
			if bytes.Contains(docs.Body, []byte(candidate)) {
				specPath = candidate
				break
			}
		}
		if specPath == "" {
			t.Fatalf("/docs does not reference an OpenAPI document: %s", truncateBody(docs.Body))
		}
		for _, path := range []string{specPath, "/api/v1/openapi.json", "/api/v1/openapi.yaml"} {
			spec := server.request(t, http.MethodGet, path, nil, false)
			requireStatus(t, spec, http.StatusOK)
			if len(spec.Body) == 0 {
				t.Fatalf("GET %s returned an empty OpenAPI document", path)
			}
		}

		unauthenticated := server.request(t, http.MethodGet, "/api/v1/state", nil, false)
		requireStatus(t, unauthenticated, http.StatusUnauthorized)
		if got := unauthenticated.Header.Get("WWW-Authenticate"); got != `Bearer realm="drey"` {
			t.Fatalf("unauthenticated /api/v1/state WWW-Authenticate = %q", got)
		}

		authenticated := server.request(t, http.MethodGet, "/api/v1/state", nil, true)
		requireStatus(t, authenticated, http.StatusOK)
		var state stateResponse
		authenticated.decode(t, &state)
		if state.Version.Component != "drey-server" {
			t.Fatalf("state version component = %q, want drey-server", state.Version.Component)
		}
		if want := filepath.Join(server.dataDir, "restic-repos"); state.DefaultRepoDir != want {
			t.Fatalf("default_repo_dir = %q, want %q", state.DefaultRepoDir, want)
		}
		if state.DefaultSourceDir != "/" {
			t.Fatalf("default_source_dir = %q, want /", state.DefaultSourceDir)
		}
		if state.DefaultTimezone == "" {
			t.Fatal("state default_timezone is empty")
		}
		if !state.SnapshotsAvailable {
			t.Fatal("state snapshots_available = false, want true")
		}
		if state.Counts.Snapshots != 0 {
			t.Fatalf("initial state counts.snapshots = %d, want 0", state.Counts.Snapshots)
		}
	})

	t.Run("repository init safety checks", func(t *testing.T) {
		occupied := filepath.Join(t.TempDir(), "occupied")
		writeFile(t, filepath.Join(occupied, "keep.txt"), "existing content must not be clobbered\n")

		unsafeInit := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
			"name":     "smoke-unsafe-init",
			"type":     "local",
			"location": occupied,
			"origin":   "init",
			"password": smokeRepoPassword,
		})
		requireStatus(t, unsafeInit, http.StatusConflict)
		requireBodyContains(t, unsafeInit, "already contains other files")

		// A rejected init must not leave a half-configured repository row behind.
		list := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, list, http.StatusOK)
		var repos repositoryList
		list.decode(t, &repos)
		for _, existing := range repos.Repositories {
			if existing.Name == "smoke-unsafe-init" {
				t.Fatalf("rejected init persisted a repository row: %+v", existing)
			}
		}

		location := filepath.Join(server.dataDir, "restic-repos", "smoke-repo")
		created := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
			"name":     "smoke-repo",
			"type":     "local",
			"location": location,
			"origin":   "init",
			"password": smokeRepoPassword,
		})
		requireStatus(t, created, http.StatusCreated)
		created.decode(t, &repo)
		if repo.ID == "" {
			t.Fatal("created repository has no id")
		}
		if repo.Name != "smoke-repo" || repo.Location != location || repo.Origin != "init" {
			t.Fatalf("created repository = %+v", repo)
		}
		if repo.Password != "***" {
			t.Fatalf("repository password mask mismatch: is_starred=%v len=%d", repo.Password == "***", len(repo.Password))
		}
		if strings.Contains(string(created.Body), smokeRepoPassword) {
			t.Fatal("repository response leaked the plaintext password")
		}
		if _, err := os.Stat(filepath.Join(location, "config")); err != nil {
			t.Fatalf("restic init did not create a repository config: %v", err)
		}

		// Initialising the existing repository again (under another name) must
		// be rejected by the init safety rule instead of re-initialising it.
		reinit := server.api(t, http.MethodPost, "/api/v1/repos", map[string]any{
			"name":     "smoke-repo-reinit",
			"type":     "local",
			"location": location,
			"origin":   "init",
			"password": smokeRepoPassword,
		})
		requireStatus(t, reinit, http.StatusConflict)
		requireBodyContains(t, reinit, "already a restic repository")
	})

	t.Run("backup with embedded cron schedule", func(t *testing.T) {
		requireID(t, "repository", repo.ID)
		sourceDir = filepath.Join(t.TempDir(), "source")

		created := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":    "smoke-backup",
			"repo_id": repo.ID,
			"sources": []string{sourceDir},
			"tags":    []string{"smoke"},
			"schedule": map[string]any{
				"enabled":        true,
				"cron_expr":      "0 0 1 1 *",
				"timezone":       "UTC",
				"overlap_policy": "skip",
			},
		})
		requireStatus(t, created, http.StatusCreated)
		created.decode(t, &backupRecord)
		requireID(t, "backup", backupRecord.ID)
		if backupRecord.RepoID != repo.ID || len(backupRecord.Sources) != 1 || backupRecord.Sources[0] != sourceDir {
			t.Fatalf("created backup = %+v", backupRecord)
		}
		if backupRecord.Schedule == nil {
			t.Fatal("created backup has no embedded schedule")
		}
		if !backupRecord.Schedule.Enabled || backupRecord.Schedule.CronExpr != "0 0 1 1 *" ||
			backupRecord.Schedule.Timezone != "UTC" || backupRecord.Schedule.OverlapPolicy != "skip" {
			t.Fatalf("created backup schedule = %+v", backupRecord.Schedule)
		}

		fetched := server.api(t, http.MethodGet, "/api/v1/backups/"+backupRecord.ID, nil)
		requireStatus(t, fetched, http.StatusOK)
		var persisted backup
		fetched.decode(t, &persisted)
		if persisted.Schedule == nil || !persisted.Schedule.Enabled || persisted.Schedule.CronExpr != "0 0 1 1 *" {
			t.Fatalf("persisted backup schedule = %+v", persisted.Schedule)
		}
	})

	t.Run("first backup streams to completion", func(t *testing.T) {
		requireID(t, "backup", backupRecord.ID)
		writeFile(t, filepath.Join(sourceDir, "alpha.txt"), "alpha v1\n")
		writeFile(t, filepath.Join(sourceDir, "nested", "beta.txt"), "beta v1\n")

		firstRun = startBackup(t, server, backupRecord.ID)
		requireTerminalEvent(t, server.streamRunEvents(t, firstRun.ID), firstRun.ID, "run.completed")

		// The SSE terminal event can arrive before finishRun persists the
		// terminal row, so poll until the run leaves the running state.
		firstRun = waitForRunTerminal(t, server, firstRun.ID)
		requireCompletedRun(t, firstRun)
		if firstRun.SnapshotID == "" {
			t.Fatal("first backup run has no snapshot id")
		}
		if firstRun.BackupID == nil || *firstRun.BackupID != backupRecord.ID {
			t.Fatalf("first run backup_id = %v, want %q", firstRun.BackupID, backupRecord.ID)
		}

		snapshots := listSnapshots(t, server, repo.ID)
		if snapshots.Count != 1 || len(snapshots.Snapshots) != 1 {
			t.Fatalf("API snapshots after first backup = %+v, want exactly one", snapshots)
		}
		if snapshots.Snapshots[0].ID != firstRun.SnapshotID {
			t.Fatalf("snapshot id = %q, want run snapshot %q", snapshots.Snapshots[0].ID, firstRun.SnapshotID)
		}
		if !snapshots.Snapshots[0].IsLatest {
			t.Fatal("the only snapshot is not marked is_latest")
		}
		state := getState(t, server)
		if !state.SnapshotsAvailable {
			t.Fatal("state snapshots_available = false after first backup")
		}
		if state.Counts.Snapshots != 1 {
			t.Fatalf("state counts.snapshots = %d after first backup, want 1", state.Counts.Snapshots)
		}
		if got := state.SnapshotCounts[repo.ID]; got != 1 {
			t.Fatalf("state snapshot_counts[%s] = %d, want 1", repo.ID, got)
		}
	})

	t.Run("second backup cross-verified with restic CLI", func(t *testing.T) {
		requireID(t, "first snapshot", firstRun.SnapshotID)
		writeFile(t, filepath.Join(sourceDir, "alpha.txt"), "alpha v2\n")
		writeFile(t, filepath.Join(sourceDir, "nested", "new.txt"), "new payload\n")

		secondRun = startBackup(t, server, backupRecord.ID)
		requireTerminalEvent(t, server.streamRunEvents(t, secondRun.ID), secondRun.ID, "run.completed")

		// Same SSE-before-persist race as the first backup: wait for the row.
		secondRun = waitForRunTerminal(t, server, secondRun.ID)
		requireCompletedRun(t, secondRun)
		if secondRun.SnapshotID == "" {
			t.Fatal("second backup run has no snapshot id")
		}
		if secondRun.SnapshotID == firstRun.SnapshotID {
			t.Fatalf("second backup reused snapshot %q; restic should have created a new one", secondRun.SnapshotID)
		}

		snapshots := listSnapshots(t, server, repo.ID)
		if snapshots.Count != 2 || len(snapshots.Snapshots) != 2 {
			t.Fatalf("API snapshots after second backup = %+v, want two", snapshots)
		}
		apiIDs := map[string]bool{}
		for _, snapshot := range snapshots.Snapshots {
			apiIDs[snapshot.ID] = true
		}
		if !apiIDs[firstRun.SnapshotID] || !apiIDs[secondRun.SnapshotID] {
			t.Fatalf("API snapshots %v do not contain both run snapshots", apiIDs)
		}

		cliEnv := resticCLIEnv(t)
		cliSnapshots := runRestic(t, server.resticBin, repo.Location, cliEnv, "snapshots", "--json")
		var parsed []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(cliSnapshots), &parsed); err != nil {
			t.Fatalf("parse restic snapshots JSON: %v\n%s", err, cliSnapshots)
		}
		if len(parsed) != 2 {
			t.Fatalf("restic CLI sees %d snapshots, want 2", len(parsed))
		}
		cliIDs := map[string]bool{}
		for _, snapshot := range parsed {
			cliIDs[snapshot.ID] = true
		}
		if !cliIDs[firstRun.SnapshotID] || !cliIDs[secondRun.SnapshotID] {
			t.Fatalf("restic CLI snapshots %v do not contain both run snapshots", cliIDs)
		}

		diff := runRestic(t, server.resticBin, repo.Location, cliEnv,
			"diff", firstRun.SnapshotID, secondRun.SnapshotID)
		for _, want := range []struct{ marker, path string }{
			{"M", "alpha.txt"},
			{"+", "new.txt"},
		} {
			if !diffHasMarker(diff, want.marker, want.path) {
				t.Fatalf("restic diff has no %q line for %s:\n%s", want.marker, want.path, diff)
			}
		}
		if !strings.Contains(diff, "1 new") || !strings.Contains(diff, "1 changed") {
			t.Fatalf("restic diff does not report exactly one new and one changed file:\n%s", diff)
		}

		check := runRestic(t, server.resticBin, repo.Location, cliEnv, "check")
		if !strings.Contains(check, "no errors were found") {
			t.Fatalf("restic check did not report a healthy repository:\n%s", check)
		}
	})

	t.Run("directory zip streaming download", func(t *testing.T) {
		requireID(t, "second snapshot", secondRun.SnapshotID)
		query := url.Values{}
		// A trailing slash marks the target as a directory, so the handler
		// switches from a single-file dump to a streaming zip archive.
		query.Set("path", sourceDir+"/")
		path := "/api/v1/repos/" + url.PathEscape(repo.ID) + "/snapshots/" +
			url.PathEscape(secondRun.SnapshotID) + "/file?" + query.Encode()

		res := server.api(t, http.MethodGet, path, nil)
		requireStatus(t, res, http.StatusOK)
		if got := res.Header.Get("Content-Type"); got != "application/zip" {
			t.Fatalf("zip download Content-Type = %q, want application/zip", got)
		}
		if disposition := strings.ToLower(res.Header.Get("Content-Disposition")); !strings.Contains(disposition, ".zip") {
			t.Fatalf("zip download Content-Disposition = %q, want a .zip attachment", disposition)
		}

		reader, err := zip.NewReader(bytes.NewReader(res.Body), int64(len(res.Body)))
		if err != nil {
			t.Fatalf("streamed body is not a readable zip archive: %v", err)
		}
		requireZipEntry(t, reader, "source/alpha.txt", "alpha v2\n")
		requireZipEntry(t, reader, "source/nested/beta.txt", "beta v1\n")
		requireZipEntry(t, reader, "source/nested/new.txt", "new payload\n")
	})

	t.Run("stateless hook test endpoint", func(t *testing.T) {
		const (
			secret     = "smoke-transient-hook-secret-0123456789"
			customHead = "smoke-custom-value"
		)
		var (
			mu        sync.Mutex
			method    string
			path      string
			secretHdr string
			customHdr string
			body      string
		)
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			mu.Lock()
			method = r.Method
			path = r.URL.Path
			secretHdr = r.Header.Get("X-Api-Key")
			customHdr = r.Header.Get("X-Custom")
			body = string(payload)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(target.Close)

		res := server.api(t, http.MethodPost, "/api/v1/hooks/test", map[string]any{
			"url":           target.URL + "/stateless",
			"method":        http.MethodPost,
			"headers":       map[string]string{"Content-Type": "application/json", "X-Custom": customHead},
			"body_template": `{"status":"{{status}}"}`,
			"secret":        secret,
			"secret_header": "X-Api-Key",
			"secret_prefix": "Token ",
		})
		requireStatus(t, res, http.StatusOK)
		if bytes.Contains(res.Body, []byte(secret)) {
			t.Fatalf("stateless hook test response leaked the secret: %s", truncateBody(res.Body))
		}
		var result struct {
			StatusCode int   `json:"status_code"`
			DurationMS int64 `json:"duration_ms"`
		}
		res.decode(t, &result)
		if result.StatusCode != http.StatusNoContent {
			t.Fatalf("stateless hook test status_code = %d, want 204", result.StatusCode)
		}

		mu.Lock()
		gotMethod, gotPath, gotSecret, gotCustom, gotBody := method, path, secretHdr, customHdr, body
		mu.Unlock()
		if gotMethod != http.MethodPost || gotPath != "/stateless" {
			t.Fatalf("stateless hook request = %s %s, want POST /stateless", gotMethod, gotPath)
		}
		if gotSecret != "Token "+secret {
			t.Fatalf("stateless hook secret header = %q, want %q", gotSecret, "Token "+secret)
		}
		if gotCustom != customHead {
			t.Fatalf("stateless hook custom header = %q, want %q", gotCustom, customHead)
		}
		if gotBody != `{"status":"test"}` {
			t.Fatalf("stateless hook request body = %q", gotBody)
		}
		if bytes.Contains([]byte(server.logs.String()), []byte(secret)) {
			t.Fatal("stateless hook test leaked the secret into server logs")
		}

		list := server.api(t, http.MethodGet, "/api/v1/hooks", nil)
		requireStatus(t, list, http.StatusOK)
		var hooksList struct {
			Hooks []hook `json:"hooks"`
		}
		list.decode(t, &hooksList)
		if len(hooksList.Hooks) != 0 {
			t.Fatalf("stateless hook test persisted hooks: %+v", hooksList.Hooks)
		}
	})

	t.Run("job webhooks and non-fatal hook warnings", func(t *testing.T) {
		requireID(t, "backup", backupRecord.ID)

		recorder := &webhookRecorder{}
		hookServer := httptest.NewServer(recorder)
		t.Cleanup(hookServer.Close)

		startHook := createWebhook(t, server, "smoke-on-start", hookServer.URL+"/hooks/on-start", "on_start")
		successHook := createWebhook(t, server, "smoke-on-success", hookServer.URL+"/hooks/on-success", "on_success")
		failureHook := createWebhook(t, server, "smoke-on-failure", hookServer.URL+"/hooks/on-failure", "on_failure")
		failingHook := createWebhook(t, server, "smoke-on-success-failing", hookServer.URL+"/hooks/on-success-failing", "on_success")

		// A job that succeeds while one of its on_success webhooks fails:
		// the delivery failure must become a warning, never a failed run.
		successJob := createJob(t, server, map[string]any{
			"name": "smoke-job-success",
			"mode": "graph",
			"definition": map[string]any{"steps": []any{
				map[string]any{
					"id": "plan", "action": "plan",
					"params": map[string]any{"backup_id": backupRecord.ID},
				},
			}},
			"hooks": map[string]any{
				"on_start":   []string{startHook.ID},
				"on_success": []string{successHook.ID, failingHook.ID},
			},
		})
		successRunID := runJob(t, server, successJob.ID)

		requireHookPayload(t, recorder.waitFor(t, "/hooks/on-start", successRunID),
			"on_start", "running", successJob.Name)
		requireHookPayload(t, recorder.waitFor(t, "/hooks/on-success", successRunID),
			"on_success", "completed", successJob.Name)
		requireHookPayload(t, recorder.waitFor(t, "/hooks/on-success-failing", successRunID),
			"on_success", "completed", successJob.Name)

		successDetail := waitForJobRun(t, server, successRunID, func(run jobRun) bool {
			return jobRunTerminal(run.Status) && len(run.Warnings) > 0
		})
		if successDetail.Status != "completed" {
			t.Fatalf("job terminal status = %q, want completed even though a hook failed; warnings=%+v",
				successDetail.Status, successDetail.Warnings)
		}
		var failingWarning *jobRunWarning
		for i := range successDetail.Warnings {
			warning := &successDetail.Warnings[i]
			if warning.HookID == successHook.ID {
				t.Fatalf("successful hook delivery produced a warning: %+v", *warning)
			}
			if warning.HookID == failingHook.ID {
				failingWarning = warning
			}
		}
		if failingWarning == nil {
			t.Fatalf("job_runs.warnings does not record the failing hook %q: %+v",
				failingHook.ID, successDetail.Warnings)
		}
		if failingWarning.HookName != failingHook.Name || failingWarning.Trigger != "on_success" ||
			failingWarning.StatusCode != http.StatusInternalServerError ||
			!strings.Contains(failingWarning.Message, "HTTP 500") {
			t.Fatalf("hook failure warning = %+v", *failingWarning)
		}
		if len(successDetail.Steps) != 1 || successDetail.Steps[0].Action != "plan" ||
			successDetail.Steps[0].Status != "completed" {
			t.Fatalf("success job steps = %+v", successDetail.Steps)
		}

		// A job whose step fails must still fire on_start and on_failure.
		failureJob := createJob(t, server, map[string]any{
			"name": "smoke-job-failure",
			"mode": "graph",
			"definition": map[string]any{"steps": []any{
				map[string]any{
					"id": "backup", "action": "backup",
					"params": map[string]any{"repo_id": "missing-repository-id"},
				},
			}},
			"hooks": map[string]any{
				"on_start":   []string{startHook.ID},
				"on_failure": []string{failureHook.ID},
			},
		})
		failureRunID := runJob(t, server, failureJob.ID)

		requireHookPayload(t, recorder.waitFor(t, "/hooks/on-start", failureRunID),
			"on_start", "running", failureJob.Name)
		requireHookPayload(t, recorder.waitFor(t, "/hooks/on-failure", failureRunID),
			"on_failure", "failed", failureJob.Name)

		failureDetail := waitForJobRun(t, server, failureRunID, func(run jobRun) bool {
			return jobRunTerminal(run.Status)
		})
		if failureDetail.Status != "failed" {
			t.Fatalf("failing job terminal status = %q, want failed", failureDetail.Status)
		}
		if len(failureDetail.Warnings) != 0 {
			t.Fatalf("successful lifecycle hook deliveries must not add warnings: %+v", failureDetail.Warnings)
		}
		if len(failureDetail.Steps) != 1 || failureDetail.Steps[0].Status != "failed" {
			t.Fatalf("failure job steps = %+v", failureDetail.Steps)
		}

		state := getState(t, server)
		var warningIssue *stateIssue
		for i := range state.RecentIssues {
			issue := &state.RecentIssues[i]
			if issue.ID == successRunID {
				warningIssue = issue
				break
			}
		}
		if warningIssue == nil {
			t.Fatalf("warning-bearing job run %s missing from recent_issues: %+v",
				successRunID, state.RecentIssues)
		}
		if warningIssue.Kind != "job" || warningIssue.Name != successJob.Name {
			t.Fatalf("recent issue = %+v, want job/%s", *warningIssue, successJob.Name)
		}
		if warningIssue.Status == "" || warningIssue.Message == "" || len(warningIssue.Warnings) == 0 {
			t.Fatalf("recent issue missing warning details: %+v", *warningIssue)
		}
	})

	t.Run("sources CRUD and referenced delete protection", func(t *testing.T) {
		requireID(t, "repository", repo.ID)
		sourcePathA := filepath.Join(t.TempDir(), "docs")
		sourcePathB := filepath.Join(t.TempDir(), "archive")

		created := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":     " smoke-sources-crud ",
			"paths":    []string{sourcePathA + "//", sourcePathB},
			"excludes": []string{"*.tmp"},
		})
		requireStatus(t, created, http.StatusCreated)
		var createdSource source
		created.decode(t, &createdSource)
		requireID(t, "source", createdSource.ID)
		if createdSource.Name != "smoke-sources-crud" || createdSource.ManagedBy != "ui" {
			t.Fatalf("created source = %+v", createdSource)
		}
		if len(createdSource.Paths) != 2 || createdSource.Paths[0] != sourcePathA || createdSource.Paths[1] != sourcePathB {
			t.Fatalf("created source paths = %v, want cleaned absolute paths", createdSource.Paths)
		}
		if len(createdSource.Excludes) != 1 || createdSource.Excludes[0] != "*.tmp" {
			t.Fatalf("created source excludes = %v", createdSource.Excludes)
		}

		fetched := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, fetched, http.StatusOK)
		var fetchedSource source
		fetched.decode(t, &fetchedSource)
		if fetchedSource.ID != createdSource.ID || fetchedSource.Name != createdSource.Name {
			t.Fatalf("fetched source = %+v", fetchedSource)
		}

		listed := server.api(t, http.MethodGet, "/api/v1/sources", nil)
		requireStatus(t, listed, http.StatusOK)
		var sources sourceList
		listed.decode(t, &sources)
		sawCreated := false
		for _, item := range sources.Sources {
			if item.ID == createdSource.ID {
				sawCreated = true
				break
			}
		}
		if !sawCreated {
			t.Fatalf("source list does not contain %q: %+v", createdSource.ID, sources.Sources)
		}

		updatedPath := filepath.Join(t.TempDir(), "updated-docs")
		updated := server.api(t, http.MethodPut, "/api/v1/sources/"+url.PathEscape(createdSource.ID), map[string]any{
			"name":       "smoke-sources-crud-updated",
			"paths":      []string{updatedPath + "/"},
			"excludes":   []string{"*.iso"},
			"managed_by": "gitops",
		})
		requireStatus(t, updated, http.StatusOK)
		var updatedSource source
		updated.decode(t, &updatedSource)
		if updatedSource.Name != "smoke-sources-crud-updated" ||
			len(updatedSource.Paths) != 1 || updatedSource.Paths[0] != updatedPath ||
			len(updatedSource.Excludes) != 1 || updatedSource.Excludes[0] != "*.iso" ||
			updatedSource.ManagedBy != "gitops" {
			t.Fatalf("updated source = %+v", updatedSource)
		}

		bound := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":      "smoke-source-bound-backup",
			"repo_id":   repo.ID,
			"source_id": createdSource.ID,
		})
		requireStatus(t, bound, http.StatusCreated)
		var boundBackup backup
		bound.decode(t, &boundBackup)
		requireID(t, "bound backup", boundBackup.ID)
		// v0.1.4: exclusion rules belong exclusively to Backup, not inherited from Source.
		if boundBackup.SourceID != createdSource.ID ||
			len(boundBackup.Sources) != 1 || boundBackup.Sources[0] != updatedPath ||
			len(boundBackup.Excludes) != 0 {
			t.Fatalf("bound backup = %+v, want empty excludes and updated source path", boundBackup)
		}

		// Two backups sharing the same Source can configure independent excludes without mutating the Source.
		boundCustom := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":      "smoke-source-bound-backup-custom",
			"repo_id":   repo.ID,
			"source_id": createdSource.ID,
			"excludes":  []string{"*.log"},
		})
		requireStatus(t, boundCustom, http.StatusCreated)
		var boundCustomBackup backup
		boundCustom.decode(t, &boundCustomBackup)
		requireID(t, "bound custom backup", boundCustomBackup.ID)
		if boundCustomBackup.SourceID != createdSource.ID ||
			len(boundCustomBackup.Sources) != 1 || boundCustomBackup.Sources[0] != updatedPath ||
			len(boundCustomBackup.Excludes) != 1 || boundCustomBackup.Excludes[0] != "*.log" {
			t.Fatalf("bound custom backup = %+v, want excludes [*.log]", boundCustomBackup)
		}

		recheckedSourceRes := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, recheckedSourceRes, http.StatusOK)
		var recheckedSource source
		recheckedSourceRes.decode(t, &recheckedSource)
		if len(recheckedSource.Excludes) != 1 || recheckedSource.Excludes[0] != "*.iso" {
			t.Fatalf("source excludes mutated = %+v, want [*.iso]", recheckedSource.Excludes)
		}

		conflict := server.api(t, http.MethodDelete, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, conflict, http.StatusConflict)
		requireBodyContains(t, conflict, "conflict")
		requireBodyContains(t, conflict, "referenced")

		stillThere := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, stillThere, http.StatusOK)

		deletedBackup := server.api(t, http.MethodDelete, "/api/v1/backups/"+url.PathEscape(boundBackup.ID), nil)
		requireStatus(t, deletedBackup, http.StatusNoContent)

		deletedCustomBackup := server.api(t, http.MethodDelete, "/api/v1/backups/"+url.PathEscape(boundCustomBackup.ID), nil)
		requireStatus(t, deletedCustomBackup, http.StatusNoContent)

		deletedSource := server.api(t, http.MethodDelete, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, deletedSource, http.StatusNoContent)

		missing := server.api(t, http.MethodGet, "/api/v1/sources/"+url.PathEscape(createdSource.ID), nil)
		requireStatus(t, missing, http.StatusNotFound)
	})

	t.Run("filesystem tree browsing and root confinement", func(t *testing.T) {
		root := server.browseRoot
		if root == "" {
			t.Fatal("smoke harness did not configure a browse root")
		}
		if err := os.MkdirAll(filepath.Join(root, "alpha", "nested"), 0o750); err != nil {
			t.Fatalf("create alpha dir: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(root, "beta"), 0o750); err != nil {
			t.Fatalf("create beta dir: %v", err)
		}
		writeFile(t, filepath.Join(root, "note.txt"), "visible in include_files mode\n")

		outside := t.TempDir()
		writeFile(t, filepath.Join(outside, "secret.txt"), "outside browse root\n")
		escapeLink := filepath.Join(root, "escape")
		symlinkCreated := os.Symlink(outside, escapeLink) == nil

		// Default browsing resolves to the first configured root and hides files.
		defaultTree := server.api(t, http.MethodGet, "/api/v1/fs/tree", nil)
		requireStatus(t, defaultTree, http.StatusOK)
		var defaultBody fsTreeResponse
		defaultTree.decode(t, &defaultBody)
		if defaultBody.Path != root {
			t.Fatalf("default fs/tree path = %q, want %q", defaultBody.Path, root)
		}
		if defaultBody.Truncated {
			t.Fatal("default fs/tree truncated = true, want false")
		}
		alpha := findFSEntry(defaultBody.Entries, "alpha")
		beta := findFSEntry(defaultBody.Entries, "beta")
		if alpha == nil || !alpha.IsDir || !alpha.HasChildren || alpha.Path != filepath.Join(root, "alpha") {
			t.Fatalf("alpha entry = %+v, want an expandable directory", alpha)
		}
		if beta == nil || !beta.IsDir || beta.HasChildren {
			t.Fatalf("beta entry = %+v, want an empty directory", beta)
		}
		if findFSEntry(defaultBody.Entries, "note.txt") != nil {
			t.Fatal("default fs/tree exposed a file without include_files")
		}
		if findFSEntry(defaultBody.Entries, "escape") != nil {
			t.Fatal("fs/tree exposed a symlink escaping the browse root")
		}

		query := url.Values{}
		query.Set("path", root)
		query.Set("include_files", "true")
		withFiles := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+query.Encode(), nil)
		requireStatus(t, withFiles, http.StatusOK)
		var filesBody fsTreeResponse
		withFiles.decode(t, &filesBody)
		note := findFSEntry(filesBody.Entries, "note.txt")
		if note == nil || note.IsDir || note.Path != filepath.Join(root, "note.txt") {
			t.Fatalf("note.txt entry = %+v, want a file entry", note)
		}

		nestedQuery := url.Values{}
		nestedQuery.Set("path", filepath.Join(root, "alpha"))
		nestedQuery.Set("include_files", "true")
		nested := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+nestedQuery.Encode(), nil)
		requireStatus(t, nested, http.StatusOK)
		var nestedBody fsTreeResponse
		nested.decode(t, &nestedBody)
		child := findFSEntry(nestedBody.Entries, "nested")
		if child == nil || !child.IsDir || child.Path != filepath.Join(root, "alpha", "nested") {
			t.Fatalf("nested entry = %+v, want %s", child, filepath.Join(root, "alpha", "nested"))
		}

		// Parent-directory traversal is rejected before the allow-list check.
		traversal := url.Values{}
		traversal.Set("path", root+"/../")
		traversalRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+traversal.Encode(), nil)
		requireStatus(t, traversalRes, http.StatusBadRequest)
		requireBodyContains(t, traversalRes, "..")

		// Sibling temp directories are outside the configured browse root.
		outsideQuery := url.Values{}
		outsideQuery.Set("path", outside)
		outsideQuery.Set("include_files", "true")
		outsideRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+outsideQuery.Encode(), nil)
		requireStatus(t, outsideRes, http.StatusForbidden)
		requireBodyContains(t, outsideRes, "outside")

		if symlinkCreated {
			escapeRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?path="+url.QueryEscape(escapeLink), nil)
			requireStatus(t, escapeRes, http.StatusForbidden)
		}

		relativeQuery := url.Values{}
		relativeQuery.Set("path", "relative")
		relativeRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+relativeQuery.Encode(), nil)
		requireStatus(t, relativeRes, http.StatusBadRequest)

		missingQuery := url.Values{}
		missingQuery.Set("path", filepath.Join(root, "missing"))
		missingRes := server.api(t, http.MethodGet, "/api/v1/fs/tree?"+missingQuery.Encode(), nil)
		requireStatus(t, missingRes, http.StatusNotFound)
	})

	t.Run("pre-backup missing path validation with restic", func(t *testing.T) {
		requireID(t, "repository", repo.ID)
		cliEnv := resticCLIEnv(t)

		existingDir := filepath.Join(t.TempDir(), "existing-data")
		writeFile(t, filepath.Join(existingDir, "keep.txt"), "kept during partial backup\n")
		missingPartial := filepath.Join(t.TempDir(), "missing-data")

		partialSourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  "smoke-partial-source",
			"paths": []string{existingDir, missingPartial},
		})
		requireStatus(t, partialSourceRes, http.StatusCreated)
		var partialSource source
		partialSourceRes.decode(t, &partialSource)
		requireID(t, "partial source", partialSource.ID)

		partialBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":      "smoke-partial-backup",
			"repo_id":   repo.ID,
			"source_id": partialSource.ID,
		})
		requireStatus(t, partialBackupRes, http.StatusCreated)
		var partialBackup backup
		partialBackupRes.decode(t, &partialBackup)
		requireID(t, "partial backup", partialBackup.ID)

		beforePartial := resticSnapshots(t, server, repo.Location, cliEnv)
		partialRun := startBackup(t, server, partialBackup.ID)
		partialRun = waitForRunTerminal(t, server, partialRun.ID)
		if partialRun.Status != "completed_with_warnings" {
			t.Fatalf("partial run status = %q, want completed_with_warnings (error: %s)",
				partialRun.Status, partialRun.Error)
		}
		if partialRun.ExitCode == nil || *partialRun.ExitCode != 0 {
			t.Fatalf("partial run exit code = %v, want 0", partialRun.ExitCode)
		}
		if partialRun.Error != "" {
			t.Fatalf("partial run error = %q, want empty", partialRun.Error)
		}
		if partialRun.SnapshotID == "" {
			t.Fatal("partial run did not create a restic snapshot")
		}
		var partialSummary runSummary
		if err := json.Unmarshal(partialRun.Summary, &partialSummary); err != nil {
			t.Fatalf("decode partial run summary: %v\nsummary: %s", err, partialRun.Summary)
		}
		var missingWarning *runWarning
		for i := range partialSummary.Warnings {
			warning := &partialSummary.Warnings[i]
			if strings.Contains(warning.Message, missingPartial) {
				missingWarning = warning
				break
			}
		}
		if missingWarning == nil {
			t.Fatalf("partial run summary warnings = %+v, want missing path %q", partialSummary.Warnings, missingPartial)
		}
		if missingWarning.Source != "path_missing" || missingWarning.Item != missingPartial ||
			!strings.Contains(missingWarning.Message, "source path does not exist") {
			t.Fatalf("missing path warning = %+v", *missingWarning)
		}

		afterPartial := resticSnapshots(t, server, repo.Location, cliEnv)
		if len(afterPartial) != len(beforePartial)+1 {
			t.Fatalf("restic snapshots after partial backup = %d, want %d",
				len(afterPartial), len(beforePartial)+1)
		}
		partialSnapshot := findResticSnapshot(afterPartial, partialRun.SnapshotID)
		if partialSnapshot == nil {
			t.Fatalf("restic CLI snapshots %+v do not contain run snapshot %q", afterPartial, partialRun.SnapshotID)
		}
		if len(partialSnapshot.Paths) != 1 || partialSnapshot.Paths[0] != existingDir {
			t.Fatalf("partial snapshot paths = %v, want only existing path %q",
				partialSnapshot.Paths, existingDir)
		}
		lsOutput := runRestic(t, server.resticBin, repo.Location, cliEnv, "ls", partialRun.SnapshotID, "--json")
		if !strings.Contains(lsOutput, "keep.txt") {
			t.Fatalf("partial snapshot does not contain keep.txt:\n%s", lsOutput)
		}
		if strings.Contains(lsOutput, missingPartial) {
			t.Fatalf("partial snapshot unexpectedly references missing path %q:\n%s", missingPartial, lsOutput)
		}

		// Zero existing paths must fail before restic is invoked and must not
		// create an empty snapshot in the real repository.
		missingA := filepath.Join(t.TempDir(), "missing-a")
		missingB := filepath.Join(t.TempDir(), "missing-b")
		zeroSourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  "smoke-zero-source",
			"paths": []string{missingA, missingB},
		})
		requireStatus(t, zeroSourceRes, http.StatusCreated)
		var zeroSource source
		zeroSourceRes.decode(t, &zeroSource)
		requireID(t, "zero source", zeroSource.ID)

		zeroBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":      "smoke-zero-backup",
			"repo_id":   repo.ID,
			"source_id": zeroSource.ID,
		})
		requireStatus(t, zeroBackupRes, http.StatusCreated)
		var zeroBackup backup
		zeroBackupRes.decode(t, &zeroBackup)
		requireID(t, "zero backup", zeroBackup.ID)

		beforeZero := resticSnapshots(t, server, repo.Location, cliEnv)
		zeroRun := startBackup(t, server, zeroBackup.ID)
		zeroRun = waitForRunTerminal(t, server, zeroRun.ID)
		if zeroRun.Status != "failed" {
			t.Fatalf("zero-valid-path run status = %q, want failed", zeroRun.Status)
		}
		if !strings.Contains(zeroRun.Error, "no existing source paths") ||
			!strings.Contains(zeroRun.Error, missingA) || !strings.Contains(zeroRun.Error, missingB) {
			t.Fatalf("zero-valid-path run error = %q, want both missing paths named", zeroRun.Error)
		}
		if zeroRun.SnapshotID != "" {
			t.Fatalf("zero-valid-path run created snapshot %q", zeroRun.SnapshotID)
		}
		var zeroSummary runSummary
		if err := json.Unmarshal(zeroRun.Summary, &zeroSummary); err != nil {
			t.Fatalf("decode zero run summary: %v\nsummary: %s", err, zeroRun.Summary)
		}
		if len(zeroSummary.Warnings) != 2 {
			t.Fatalf("zero-valid-path summary warnings = %+v, want two missing-path warnings", zeroSummary.Warnings)
		}
		afterZero := resticSnapshots(t, server, repo.Location, cliEnv)
		if len(afterZero) != len(beforeZero) {
			t.Fatalf("restic snapshot count changed from %d to %d when all paths were missing",
				len(beforeZero), len(afterZero))
		}
	})

	t.Run("job YAML import and live reverse-resolved render", func(t *testing.T) {
		requireID(t, "repository", repo.ID)
		yamlSourceDir := filepath.Join(t.TempDir(), "yaml-source")
		writeFile(t, filepath.Join(yamlSourceDir, "data.txt"), "yaml source payload\n")

		oldBackupName := "smoke-yaml-backup-old"
		newBackupName := "smoke-yaml-backup-new"
		yamlBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":    oldBackupName,
			"repo_id": repo.ID,
			"sources": []string{yamlSourceDir},
		})
		requireStatus(t, yamlBackupRes, http.StatusCreated)
		var yamlBackup backup
		yamlBackupRes.decode(t, &yamlBackup)
		requireID(t, "yaml backup", yamlBackup.ID)

		document := fmt.Sprintf(`version: 1
name: smoke-yaml-job
on:
  cron: "0 3 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: run_yaml
    uses: backup
    with:
      backup_name: %s
    timeout: 1h
`, oldBackupName)

		importedJob := applyJobYAML(t, server, "smoke-yaml-job", document)
		requireID(t, "imported job", importedJob.ID)
		if importedJob.Name != "smoke-yaml-job" || importedJob.Mode != "graph" {
			t.Fatalf("imported job = %+v", importedJob)
		}
		steps, _ := importedJob.Definition["steps"].([]any)
		if len(steps) != 1 {
			t.Fatalf("imported job definition steps = %+v, want one step", importedJob.Definition)
		}
		stepMap, _ := steps[0].(map[string]any)
		params, _ := stepMap["params"].(map[string]any)
		if params["backup_id"] != yamlBackup.ID {
			t.Fatalf("imported step params = %+v, want backup_id %q", params, yamlBackup.ID)
		}

		preview := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(importedJob.ID)+"/yaml", nil)
		requireStatus(t, preview, http.StatusOK)
		var previewBody jobYAMLResponse
		preview.decode(t, &previewBody)
		for _, want := range []string{
			"version: 1",
			"name: smoke-yaml-job",
			`cron: "0 3 * * *"`,
			"backup_name: " + oldBackupName,
		} {
			if !strings.Contains(previewBody.YAML, want) {
				t.Fatalf("GET job yaml missing %q:\n%s", want, previewBody.YAML)
			}
		}
		if strings.Contains(previewBody.YAML, yamlBackup.ID) {
			t.Fatalf("GET job yaml rendered a raw backup id instead of the name:\n%s", previewBody.YAML)
		}
		if previewBody.YAML != document {
			t.Fatalf("GET job yaml round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				previewBody.YAML, document)
		}

		renamed := server.api(t, http.MethodPatch, "/api/v1/backups/"+url.PathEscape(yamlBackup.ID), map[string]any{
			"name": newBackupName,
		})
		requireStatus(t, renamed, http.StatusOK)
		var renamedBackup backup
		renamed.decode(t, &renamedBackup)
		if renamedBackup.Name != newBackupName {
			t.Fatalf("renamed backup = %+v", renamedBackup)
		}

		previewAfter := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(importedJob.ID)+"/yaml", nil)
		requireStatus(t, previewAfter, http.StatusOK)
		var previewAfterBody jobYAMLResponse
		previewAfter.decode(t, &previewAfterBody)
		if !strings.Contains(previewAfterBody.YAML, "backup_name: "+newBackupName) {
			t.Fatalf("GET job yaml did not resolve renamed backup %q:\n%s", newBackupName, previewAfterBody.YAML)
		}
		if strings.Contains(previewAfterBody.YAML, oldBackupName) {
			t.Fatalf("GET job yaml still contains stale backup name %q:\n%s", oldBackupName, previewAfterBody.YAML)
		}
		wantRenamed := strings.Replace(document, oldBackupName, newBackupName, 1)
		if previewAfterBody.YAML != wantRenamed {
			t.Fatalf("GET job yaml after rename mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				previewAfterBody.YAML, wantRenamed)
		}
	})

	t.Run("job YAML all actions round-trip update and repository rename", func(t *testing.T) {
		requireID(t, "repository", repo.ID)
		allActionsSourceDir := filepath.Join(t.TempDir(), "all-actions-source")
		writeFile(t, filepath.Join(allActionsSourceDir, "payload.txt"), "all actions payload\n")

		const allActionsBackupName = "smoke-all-actions-backup"
		allActionsBackupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":    allActionsBackupName,
			"repo_id": repo.ID,
			"sources": []string{allActionsSourceDir},
		})
		requireStatus(t, allActionsBackupRes, http.StatusCreated)
		var allActionsBackup backup
		allActionsBackupRes.decode(t, &allActionsBackup)
		requireID(t, "all-actions backup", allActionsBackup.ID)

		document := fmt.Sprintf(`version: 1
name: smoke-all-actions-job
on:
  cron: "15 4 * * *"
  timezone: Europe/Berlin
  overlap: skip
steps:
  - id: run_backup
    uses: backup
    with:
      backup_name: %s
    timeout: 1h
  - id: approve_cleanup
    uses: approval
    with:
      timeout: 24h
      message: Approve retention cleanup
  - id: verify_repo
    uses: check
    with:
      repo_name: %s
      read_data_subset: 1/10
  - id: prune_repo
    uses: forget
    with:
      repo_name: %s
      keep_daily: 7
      keep_last: 5
      keep_monthly: 6
      keep_weekly: 4
      prune: true
`, allActionsBackupName, repo.Name, repo.Name)

		importedJob := applyJobYAML(t, server, "smoke-all-actions-job", document)
		requireID(t, "all-actions imported job", importedJob.ID)
		if importedJob.Name != "smoke-all-actions-job" || importedJob.Mode != "graph" {
			t.Fatalf("all-actions imported job = %+v", importedJob)
		}
		if importedJob.Schedule == nil || !importedJob.Schedule.Enabled ||
			importedJob.Schedule.CronExpr != "15 4 * * *" ||
			importedJob.Schedule.Timezone != "Europe/Berlin" ||
			importedJob.Schedule.OverlapPolicy != "skip" {
			t.Fatalf("all-actions imported schedule = %+v", importedJob.Schedule)
		}
		steps, _ := importedJob.Definition["steps"].([]any)
		if len(steps) != 4 {
			t.Fatalf("all-actions imported steps = %+v, want 4", importedJob.Definition)
		}
		wantActions := []string{"backup", "approval", "check", "forget"}
		for index, wantAction := range wantActions {
			stepMap, _ := steps[index].(map[string]any)
			if got, _ := stepMap["action"].(string); got != wantAction {
				t.Fatalf("all-actions step[%d] action = %q, want %q (step: %+v)",
					index, got, wantAction, stepMap)
			}
		}
		backupStep, _ := steps[0].(map[string]any)
		backupParams, _ := backupStep["params"].(map[string]any)
		if backupParams["backup_id"] != allActionsBackup.ID {
			t.Fatalf("backup step params = %+v, want backup_id %q", backupParams, allActionsBackup.ID)
		}
		checkStep, _ := steps[2].(map[string]any)
		checkParams, _ := checkStep["params"].(map[string]any)
		if checkParams["repo_id"] != repo.ID || checkParams["read_data_subset"] != "1/10" {
			t.Fatalf("check step params = %+v, want repo_id %q and read_data_subset 1/10",
				checkParams, repo.ID)
		}
		forgetStep, _ := steps[3].(map[string]any)
		forgetParams, _ := forgetStep["params"].(map[string]any)
		if forgetParams["repo_id"] != repo.ID ||
			forgetParams["keep_daily"] != float64(7) ||
			forgetParams["keep_last"] != float64(5) ||
			forgetParams["keep_monthly"] != float64(6) ||
			forgetParams["keep_weekly"] != float64(4) ||
			forgetParams["prune"] != true {
			t.Fatalf("forget step params = %+v, want repo_id %q and retention policy", forgetParams, repo.ID)
		}

		preview := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(importedJob.ID)+"/yaml", nil)
		requireStatus(t, preview, http.StatusOK)
		var previewBody jobYAMLResponse
		preview.decode(t, &previewBody)
		if previewBody.YAML != document {
			t.Fatalf("all-actions GET job yaml round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				previewBody.YAML, document)
		}
		if strings.Contains(previewBody.YAML, repo.ID) || strings.Contains(previewBody.YAML, allActionsBackup.ID) {
			t.Fatalf("GET job yaml leaked a raw id instead of resolved names:\n%s", previewBody.YAML)
		}

		// The offline formatter canonicalizes key ordering and quoted fields
		// without touching the database.
		unformatted := strings.Replace(document,
			`on:
  cron: "15 4 * * *"
  timezone: Europe/Berlin
  overlap: skip`,
			`on:
  overlap: skip
  timezone: Europe/Berlin
  cron: '15 4 * * *'`, 1)
		formatted := server.api(t, http.MethodPost, "/api/v1/yaml/format", map[string]any{
			"yaml": unformatted,
		})
		requireStatus(t, formatted, http.StatusOK)
		var formattedBody jobYAMLResponse
		formatted.decode(t, &formattedBody)
		if formattedBody.YAML != document {
			t.Fatalf("POST yaml/format mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				formattedBody.YAML, document)
		}
		invalidFormat := server.api(t, http.MethodPost, "/api/v1/yaml/format", map[string]any{
			"yaml": "version: 1\nname: bad\nsteps:\n  - id: bad\n    uses: shell\n",
		})
		requireStatus(t, invalidFormat, http.StatusBadRequest)
		requireBodyContains(t, invalidFormat, "shell")

		updatedDocument := fmt.Sprintf(`version: 1
name: smoke-all-actions-job
on:
  cron: "45 5 * * 1"
  timezone: UTC
  overlap: queue
steps:
  - id: run_backup
    uses: backup
    with:
      backup_name: %s
    timeout: 2h
  - id: approve_cleanup
    uses: approval
    with:
      timeout: 45m
      message: Approve updated retention cleanup
  - id: verify_repo
    uses: check
    with:
      repo_name: %s
      read_data_subset: 1/5
  - id: prune_repo
    uses: forget
    with:
      repo_name: %s
      keep_daily: 14
      keep_last: 10
      keep_monthly: 6
      keep_weekly: 8
      prune: false
`, allActionsBackupName, repo.Name, repo.Name)

		updatedJob := applyJobYAML(t, server, "smoke-all-actions-job", updatedDocument)
		if updatedJob.ID != importedJob.ID || updatedJob.Name != "smoke-all-actions-job" ||
			updatedJob.Mode != "graph" {
			t.Fatalf("updated job = %+v", updatedJob)
		}
		if updatedJob.Schedule == nil || !updatedJob.Schedule.Enabled ||
			updatedJob.Schedule.CronExpr != "45 5 * * 1" ||
			updatedJob.Schedule.Timezone != "UTC" ||
			updatedJob.Schedule.OverlapPolicy != "queue" {
			t.Fatalf("updated job schedule = %+v", updatedJob.Schedule)
		}
		updatedSteps, _ := updatedJob.Definition["steps"].([]any)
		if len(updatedSteps) != 4 {
			t.Fatalf("updated job steps = %+v, want 4", updatedJob.Definition)
		}

		previewUpdated := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(importedJob.ID)+"/yaml", nil)
		requireStatus(t, previewUpdated, http.StatusOK)
		var previewUpdatedBody jobYAMLResponse
		previewUpdated.decode(t, &previewUpdatedBody)
		if previewUpdatedBody.YAML != updatedDocument {
			t.Fatalf("GET job yaml after PUT mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				previewUpdatedBody.YAML, updatedDocument)
		}

		const renamedRepoName = "smoke-repo-renamed"
		renamedRepo := server.api(t, http.MethodPatch, "/api/v1/repos/"+url.PathEscape(repo.ID), map[string]any{
			"name": renamedRepoName,
		})
		requireStatus(t, renamedRepo, http.StatusOK)
		var renamedRepoBody repository
		renamedRepo.decode(t, &renamedRepoBody)
		if renamedRepoBody.ID != repo.ID || renamedRepoBody.Name != renamedRepoName {
			t.Fatalf("renamed repository = %+v", renamedRepoBody)
		}

		previewAfterRepoRename := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(importedJob.ID)+"/yaml", nil)
		requireStatus(t, previewAfterRepoRename, http.StatusOK)
		var previewAfterRepoRenameBody jobYAMLResponse
		previewAfterRepoRename.decode(t, &previewAfterRepoRenameBody)
		wantAfterRepoRename := strings.ReplaceAll(updatedDocument, "repo_name: "+repo.Name, "repo_name: "+renamedRepoName)
		if previewAfterRepoRenameBody.YAML != wantAfterRepoRename {
			t.Fatalf("GET job yaml after repository rename mismatch:\n--- got ---\n%s\n--- want ---\n%s",
				previewAfterRepoRenameBody.YAML, wantAfterRepoRename)
		}
		if strings.Contains(previewAfterRepoRenameBody.YAML, "repo_name: "+repo.Name+"\n") {
			t.Fatalf("GET job yaml still contains stale repo_name %q:\n%s",
				repo.Name, previewAfterRepoRenameBody.YAML)
		}
		if strings.Count(previewAfterRepoRenameBody.YAML, "repo_name: "+renamedRepoName) != 2 {
			t.Fatalf("GET job yaml should render the renamed repo_name for check and forget:\n%s",
				previewAfterRepoRenameBody.YAML)
		}
	})
}

func findFSEntry(entries []fsTreeEntry, name string) *fsTreeEntry {
	for i := range entries {
		if entries[i].Name == name {
			return &entries[i]
		}
	}
	return nil
}

func waitForRunTerminal(t *testing.T, server *serverProcess, runID string) run {
	t.Helper()
	deadline := time.Now().Add(asyncTimeout)
	var last run
	for time.Now().Before(deadline) {
		last = getRun(t, server, runID)
		if jobRunTerminal(last.Status) {
			return last
		}
		time.Sleep(pollInterval)
	}
	t.Fatalf("run %s did not reach a terminal status within %s; last: %+v",
		runID, asyncTimeout, last)
	return last
}

type resticSnapshot struct {
	ID    string   `json:"id"`
	Paths []string `json:"paths"`
}

func resticSnapshots(t *testing.T, server *serverProcess, repoLocation string, env []string) []resticSnapshot {
	t.Helper()
	output := runRestic(t, server.resticBin, repoLocation, env, "snapshots", "--json")
	var snapshots []resticSnapshot
	if err := json.Unmarshal([]byte(output), &snapshots); err != nil {
		t.Fatalf("parse restic snapshots JSON: %v\n%s", err, output)
	}
	return snapshots
}

func findResticSnapshot(snapshots []resticSnapshot, id string) *resticSnapshot {
	for i := range snapshots {
		if snapshots[i].ID == id {
			return &snapshots[i]
		}
	}
	return nil
}

func requireID(t *testing.T, kind, id string) {
	t.Helper()
	if strings.TrimSpace(id) == "" {
		t.Fatalf("%s is empty; an earlier smoke step failed", kind)
	}
}

func getState(t *testing.T, server *serverProcess) stateResponse {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/state", nil)
	requireStatus(t, res, http.StatusOK)
	var state stateResponse
	res.decode(t, &state)
	return state
}

func startBackup(t *testing.T, server *serverProcess, backupID string) run {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/backups/"+url.PathEscape(backupID)+"/backup", nil)
	requireStatus(t, res, http.StatusAccepted)
	var accepted run
	res.decode(t, &accepted)
	requireID(t, "run", accepted.ID)
	if accepted.Status != "running" {
		t.Fatalf("accepted backup status = %q, want running", accepted.Status)
	}
	return accepted
}

func getRun(t *testing.T, server *serverProcess, runID string) run {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/runs/"+url.PathEscape(runID), nil)
	requireStatus(t, res, http.StatusOK)
	var result run
	res.decode(t, &result)
	return result
}

func requireCompletedRun(t *testing.T, result run) {
	t.Helper()
	if result.Status != "completed" {
		t.Fatalf("run %s status = %q, want completed (error: %s)", result.ID, result.Status, result.Error)
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		t.Fatalf("run %s exit code = %v, want 0", result.ID, result.ExitCode)
	}
	if result.Error != "" {
		t.Fatalf("completed run %s has error %q", result.ID, result.Error)
	}
}

func requireTerminalEvent(t *testing.T, frames []sseFrame, runID, wantEvent string) {
	t.Helper()
	if len(frames) == 0 {
		t.Fatal("SSE stream produced no frames")
	}
	last := frames[len(frames)-1]
	if last.Event != wantEvent {
		t.Fatalf("last SSE event = %q, want %q (all frames: %+v)", last.Event, wantEvent, frames)
	}
	if got, _ := last.Data["run_id"].(string); got != runID {
		t.Fatalf("terminal SSE run_id = %v, want %q", last.Data["run_id"], runID)
	}
}

func listSnapshots(t *testing.T, server *serverProcess, repoID string) snapshotList {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(repoID)+"/snapshots", nil)
	requireStatus(t, res, http.StatusOK)
	var snapshots snapshotList
	res.decode(t, &snapshots)
	return snapshots
}

func diffHasMarker(output, marker, path string) bool {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, marker) && strings.Contains(trimmed, path) {
			return true
		}
	}
	return false
}

func requireZipEntry(t *testing.T, reader *zip.Reader, suffix, want string) {
	t.Helper()
	for _, entry := range reader.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		file, err := entry.Open()
		if err != nil {
			t.Fatalf("open zip entry %q: %v", entry.Name, err)
		}
		content, err := io.ReadAll(file)
		closeErr := file.Close()
		if err != nil {
			t.Fatalf("read zip entry %q: %v", entry.Name, err)
		}
		if closeErr != nil {
			t.Fatalf("close zip entry %q: %v", entry.Name, closeErr)
		}
		if string(content) != want {
			t.Fatalf("zip entry %q content = %q, want %q", entry.Name, string(content), want)
		}
		return
	}
	names := make([]string, 0, len(reader.File))
	for _, entry := range reader.File {
		names = append(names, entry.Name)
	}
	t.Fatalf("zip archive has no entry ending in %q; entries: %v", suffix, names)
}

// --- webhook fixture --------------------------------------------------------

type webhookCall struct {
	Path string
	Body map[string]any
}

type webhookRecorder struct {
	mu    sync.Mutex
	calls []webhookCall
}

func (r *webhookRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	var payload map[string]any
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			payload = map[string]any{"_raw": string(body), "_decode_error": err.Error()}
		}
	}
	r.mu.Lock()
	r.calls = append(r.calls, webhookCall{Path: req.URL.Path, Body: payload})
	r.mu.Unlock()

	if req.URL.Path == "/hooks/on-success-failing" {
		http.Error(w, "webhook deliberately failing", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *webhookRecorder) waitFor(t *testing.T, path, runID string) webhookCall {
	t.Helper()
	deadline := time.Now().Add(asyncTimeout)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		var (
			matched webhookCall
			found   bool
		)
		for _, call := range r.calls {
			if call.Path != path {
				continue
			}
			if got, _ := call.Body["run_id"].(string); got != runID {
				continue
			}
			matched = call
			found = true
			break
		}
		r.mu.Unlock()
		if found {
			return matched
		}
		time.Sleep(pollInterval)
	}
	r.mu.Lock()
	calls := append([]webhookCall(nil), r.calls...)
	r.mu.Unlock()
	t.Fatalf("webhook %s for run %s was not delivered within %s; calls: %+v",
		path, runID, asyncTimeout, calls)
	return webhookCall{}
}

func createWebhook(t *testing.T, server *serverProcess, name, hookURL, trigger string) hook {
	t.Helper()
	bodyTemplate := fmt.Sprintf(
		`{"trigger":%q,"run_id":"{{run_id}}","status":"{{status}}","job_name":"{{job_name}}"}`,
		trigger)
	res := server.api(t, http.MethodPost, "/api/v1/hooks", map[string]any{
		"name": name,
		"type": "http",
		"config": map[string]any{
			"method":        "POST",
			"url":           hookURL,
			"headers":       map[string]string{"Content-Type": "application/json"},
			"body_template": bodyTemplate,
		},
	})
	requireStatus(t, res, http.StatusCreated)
	var created hook
	res.decode(t, &created)
	requireID(t, "hook", created.ID)
	if !created.Enabled {
		t.Fatalf("hook %q is not enabled", created.Name)
	}
	if got, _ := created.Config["url"].(string); got != hookURL {
		t.Fatalf("hook %q config url = %q, want %q", created.Name, got, hookURL)
	}
	return created
}

func requireHookPayload(t *testing.T, call webhookCall, trigger, status, jobName string) {
	t.Helper()
	if got, _ := call.Body["trigger"].(string); got != trigger {
		t.Fatalf("webhook %s trigger = %q, want %q (body: %+v)", call.Path, got, trigger, call.Body)
	}
	if got, _ := call.Body["status"].(string); got != status {
		t.Fatalf("webhook %s status = %q, want %q (body: %+v)", call.Path, got, status, call.Body)
	}
	if got, _ := call.Body["job_name"].(string); got != jobName {
		t.Fatalf("webhook %s job_name = %q, want %q (body: %+v)", call.Path, got, jobName, call.Body)
	}
	if got, _ := call.Body["run_id"].(string); got == "" {
		t.Fatalf("webhook %s has no run_id (body: %+v)", call.Path, call.Body)
	}
}

func applyJobYAML(t *testing.T, server *serverProcess, jobName, document string) job {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{
		"yaml": document,
	})
	requireStatus(t, res, http.StatusOK)
	listRes := server.api(t, http.MethodGet, "/api/v1/jobs", nil)
	requireStatus(t, listRes, http.StatusOK)
	var list struct {
		Jobs []job `json:"jobs"`
	}
	listRes.decode(t, &list)
	for _, candidate := range list.Jobs {
		if candidate.Name == jobName {
			return candidate
		}
	}
	t.Fatalf("applied job %q not found in GET /api/v1/jobs", jobName)
	return job{}
}

func createJob(t *testing.T, server *serverProcess, payload map[string]any) job {
	t.Helper()
	// Job CRUD API routes are retired in v0.1.2; seed raw fixture rows
	// directly in SQLite so hook/runtime smoke tests keep covering failure
	// paths like missing-repository-id without weakening assertions.
	name, _ := payload["name"].(string)
	mode, _ := payload["mode"].(string)
	if mode == "" {
		mode = "graph"
	}
	definition := payload["definition"]
	if definition == nil {
		definition = map[string]any{}
	}
	hooks := payload["hooks"]
	if hooks == nil {
		hooks = map[string]any{}
	}
	defJSON, err := json.Marshal(definition)
	if err != nil {
		t.Fatalf("marshal job definition: %v", err)
	}
	hooksJSON, err := json.Marshal(hooks)
	if err != nil {
		t.Fatalf("marshal job hooks: %v", err)
	}
	id := fmt.Sprintf("smoke-job-%d", time.Now().UnixNano())
	now := time.Now().UTC().UnixMilli()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(server.dataDir, "data", "drey.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open smoke database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO jobs (id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'ui', ?, ?)`,
		id, name, mode, string(defJSON), string(hooksJSON), `{"enabled":false}`, now, now,
	); err != nil {
		t.Fatalf("seed smoke job %q: %v", name, err)
	}
	res := server.api(t, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(id), nil)
	requireStatus(t, res, http.StatusOK)
	var created job
	res.decode(t, &created)
	requireID(t, "job", created.ID)
	return created
}

func runJob(t *testing.T, server *serverProcess, jobID string) string {
	t.Helper()
	res := server.api(t, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/run", nil)
	requireStatus(t, res, http.StatusAccepted)
	var trigger jobRunTrigger
	res.decode(t, &trigger)
	requireID(t, "job run", trigger.JobRunID)
	return trigger.JobRunID
}

func getJobRun(t *testing.T, server *serverProcess, runID string) jobRun {
	t.Helper()
	res := server.api(t, http.MethodGet, "/api/v1/job-runs/"+url.PathEscape(runID), nil)
	requireStatus(t, res, http.StatusOK)
	var result jobRun
	res.decode(t, &result)
	return result
}

func waitForJobRun(t *testing.T, server *serverProcess, runID string, ready func(jobRun) bool) jobRun {
	t.Helper()
	deadline := time.Now().Add(asyncTimeout)
	var last jobRun
	for time.Now().Before(deadline) {
		last = getJobRun(t, server, runID)
		if ready(last) {
			return last
		}
		time.Sleep(pollInterval)
	}
	t.Fatalf("job run %s did not reach the expected state within %s; last: %+v",
		runID, asyncTimeout, last)
	return last
}

func jobRunTerminal(status string) bool {
	switch status {
	case "completed", "completed_with_warnings", "failed", "canceled", "interrupted":
		return true
	default:
		return false
	}
}
