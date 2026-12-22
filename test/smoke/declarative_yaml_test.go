//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type declarativeYAMLResponse struct {
	YAML string `json:"yaml"`
}

type declarativeEntityRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type declarativePlanWarning struct {
	Kind                 string `json:"kind"`
	Entity               string `json:"entity"`
	Name                 string `json:"name"`
	Message              string `json:"message"`
	RequiresConfirmation bool   `json:"requires_confirmation"`
}

type declarativePlanResponse struct {
	Creates                   []declarativeEntityRef   `json:"creates"`
	Updates                   []declarativeEntityRef   `json:"updates"`
	Warnings                  []declarativePlanWarning `json:"warnings"`
	RequiresConfirmation      bool                     `json:"requires_confirmation"`
	RequiresConfirmationRepos []string                 `json:"requires_confirmation_repos"`
}

type declarativeApplyResponse struct {
	Created  []declarativeEntityRef   `json:"created"`
	Updated  []declarativeEntityRef   `json:"updated"`
	Warnings []declarativePlanWarning `json:"warnings"`
}

type declarativeStateFlags struct {
	AllowInitNonemptyDir bool `json:"allow_init_nonempty_dir"`
}

type declarativeHookList struct {
	Hooks []hook `json:"hooks"`
}

type declarativeBackupList struct {
	Backups []backup `json:"backups"`
}

type declarativeJobList struct {
	Jobs []job `json:"jobs"`
}

type declarativeHookTestResult struct {
	StatusCode int `json:"status_code"`
}

func requireStatusIn(t *testing.T, res *httpResult, want ...int) {
	t.Helper()
	for _, status := range want {
		if res.Status == status {
			return
		}
	}
	t.Fatalf("%s %s status = %d, want one of %v\nbody: %s",
		res.Method, res.Path, res.Status, want, truncateBody(res.Body))
}

func runSmokeCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	bin := filepath.Join(repositoryRoot(t), "bin", "drey-server")
	info, err := os.Stat(bin)
	if err != nil || info.IsDir() {
		t.Fatalf("compiled server %q is missing; run `make build-server` or `make smoke-test` first", bin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = filteredEnv("DREY_", "RESTIC_", "HOME")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func resticPasswordEnv(t *testing.T, password string) []string {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{home, cache} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	return []string{
		"HOME=" + home,
		"RESTIC_CACHE_DIR=" + cache,
		"RESTIC_PASSWORD=" + password,
	}
}

func TestDreyDeclarativeYAMLSmoke(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServer(t, resticBin)

	t.Run("multi-file directory lint and bundle plan apply", func(t *testing.T) {
		root := t.TempDir()
		repoDir := filepath.Join(root, "restic", "bundle-repo")
		sourceDir := filepath.Join(root, "source")
		writeFile(t, filepath.Join(sourceDir, "payload.txt"), "bundle source payload\n")

		reposYAML := fmt.Sprintf(`version: 1
repositories:
  - name: smoke-bundle-repo
    type: local
    location: %q
    password: "smoke-bundle-repo-password"
sources:
  - name: smoke-bundle-source
    paths:
      - %q
    excludes:
      - "*.tmp"
`, repoDir, sourceDir)

		pipelineYAML := fmt.Sprintf(`version: 1
hooks:
  - name: smoke-bundle-hook
    http:
      url: https://hooks.example.test/bundle
      secret: "smoke-bundle-hook-secret"
backups:
  - name: smoke-bundle-backup
    repo_name: smoke-bundle-repo
    source_name: smoke-bundle-source
    tags: [daily, media]
    retention:
      keep_last: 7
      keep_daily: 14
    on:
      cron: "0 2 * * *"
      timezone: UTC
      overlap: skip
jobs:
  - name: smoke-bundle-job
    hooks:
      on_success: [smoke-bundle-hook]
    steps:
      - id: run_backup
        uses: backup
        with:
          backup_name: smoke-bundle-backup
      - id: verify_repo
        uses: check
        with:
          repo_name: smoke-bundle-repo
`)

		bundleDir := filepath.Join(root, "bundle")
		writeFile(t, filepath.Join(bundleDir, "shared", "repos.yaml"), reposYAML)
		writeFile(t, filepath.Join(bundleDir, "photos", "pipeline.yaml"), pipelineYAML)

		if out, err := runSmokeCLI(t, "lint", bundleDir); err != nil {
			t.Fatalf("drey-server lint %s failed: %v\n%s", bundleDir, err, out)
		}

		filesPayload := []map[string]any{
			{"path": "shared/repos.yaml", "content": reposYAML},
			{"path": "photos/pipeline.yaml", "content": pipelineYAML},
		}
		planRes := server.api(t, http.MethodPost, "/api/v1/yaml/plan", map[string]any{"files": filesPayload})
		requireStatus(t, planRes, http.StatusOK)
		var plan declarativePlanResponse
		planRes.decode(t, &plan)
		if len(plan.Creates) != 5 || len(plan.Updates) != 0 {
			t.Fatalf("plan creates/updates = %+v/%+v, want 5/0", plan.Creates, plan.Updates)
		}
		wantOrder := []declarativeEntityRef{
			{Kind: "repositories", Name: "smoke-bundle-repo"},
			{Kind: "sources", Name: "smoke-bundle-source"},
			{Kind: "hooks", Name: "smoke-bundle-hook"},
			{Kind: "backups", Name: "smoke-bundle-backup"},
			{Kind: "jobs", Name: "smoke-bundle-job"},
		}
		for i, want := range wantOrder {
			if plan.Creates[i] != want {
				t.Fatalf("plan creates[%d] = %+v, want %+v (all: %+v)", i, plan.Creates[i], want, plan.Creates)
			}
		}
		if plan.RequiresConfirmation || len(plan.RequiresConfirmationRepos) != 0 || len(plan.Warnings) != 0 {
			t.Fatalf("plan unexpectedly requires confirmation or warns: %+v", plan)
		}
		if _, err := os.Stat(filepath.Join(repoDir, "config")); !os.IsNotExist(err) {
			t.Fatalf("plan mutated the repository location: %v", err)
		}
		reposBefore := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, reposBefore, http.StatusOK)
		var beforeList repositoryList
		reposBefore.decode(t, &beforeList)
		if len(beforeList.Repositories) != 0 {
			t.Fatalf("plan persisted repositories: %+v", beforeList.Repositories)
		}

		applyRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"files": filesPayload})
		requireStatus(t, applyRes, http.StatusOK)
		var applied declarativeApplyResponse
		applyRes.decode(t, &applied)
		if len(applied.Created) != 5 || len(applied.Updated) != 0 {
			t.Fatalf("apply created/updated = %+v/%+v, want 5/0", applied.Created, applied.Updated)
		}
		for i, want := range wantOrder {
			if applied.Created[i] != want {
				t.Fatalf("apply created[%d] = %+v, want %+v (all: %+v)", i, applied.Created[i], want, applied.Created)
			}
		}
		if _, err := os.Stat(filepath.Join(repoDir, "config")); err != nil {
			t.Fatalf("apply did not initialize the restic repository: %v", err)
		}

		reposAfter := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, reposAfter, http.StatusOK)
		var repoList repositoryList
		reposAfter.decode(t, &repoList)
		if len(repoList.Repositories) != 1 || repoList.Repositories[0].Name != "smoke-bundle-repo" ||
			repoList.Repositories[0].Origin != "init" {
			t.Fatalf("repositories after apply = %+v", repoList.Repositories)
		}
		sourcesAfter := server.api(t, http.MethodGet, "/api/v1/sources", nil)
		requireStatus(t, sourcesAfter, http.StatusOK)
		var sourceListing sourceList
		sourcesAfter.decode(t, &sourceListing)
		if len(sourceListing.Sources) != 1 || sourceListing.Sources[0].Name != "smoke-bundle-source" ||
			len(sourceListing.Sources[0].Paths) != 1 || sourceListing.Sources[0].Paths[0] != sourceDir ||
			len(sourceListing.Sources[0].Excludes) != 1 || sourceListing.Sources[0].Excludes[0] != "*.tmp" {
			t.Fatalf("sources after apply = %+v", sourceListing.Sources)
		}
		hooksAfter := server.api(t, http.MethodGet, "/api/v1/hooks", nil)
		requireStatus(t, hooksAfter, http.StatusOK)
		var hookList declarativeHookList
		hooksAfter.decode(t, &hookList)
		if len(hookList.Hooks) != 1 || hookList.Hooks[0].Name != "smoke-bundle-hook" || !hookList.Hooks[0].HasSecret {
			t.Fatalf("hooks after apply = %+v", hookList.Hooks)
		}
		backupsAfter := server.api(t, http.MethodGet, "/api/v1/backups", nil)
		requireStatus(t, backupsAfter, http.StatusOK)
		var backupList declarativeBackupList
		backupsAfter.decode(t, &backupList)
		if len(backupList.Backups) != 1 || backupList.Backups[0].Name != "smoke-bundle-backup" ||
			backupList.Backups[0].RepoID != repoList.Repositories[0].ID ||
			backupList.Backups[0].SourceID != sourceListing.Sources[0].ID {
			t.Fatalf("backups after apply = %+v", backupList.Backups)
		}
		jobsAfter := server.api(t, http.MethodGet, "/api/v1/jobs", nil)
		requireStatus(t, jobsAfter, http.StatusOK)
		var jobs declarativeJobList
		jobsAfter.decode(t, &jobs)
		if len(jobs.Jobs) != 1 || jobs.Jobs[0].Name != "smoke-bundle-job" || jobs.Jobs[0].Mode != "graph" {
			t.Fatalf("jobs after apply = %+v", jobs.Jobs)
		}
	})

	t.Run("existing restic repository attaches idempotently and rejects wrong password", func(t *testing.T) {
		externalDir := filepath.Join(t.TempDir(), "external-restic")
		if err := os.MkdirAll(externalDir, 0o750); err != nil {
			t.Fatalf("create external repo dir: %v", err)
		}
		runRestic(t, resticBin, externalDir, resticCLIEnv(t), "init")

		wrongDir := filepath.Join(t.TempDir(), "external-restic-wrong")
		if err := os.MkdirAll(wrongDir, 0o750); err != nil {
			t.Fatalf("create wrong-password repo dir: %v", err)
		}
		runRestic(t, resticBin, wrongDir, resticCLIEnv(t), "init")
		const wrongSecret = "definitely-wrong-restic-password-2026"
		wrongDoc := fmt.Sprintf(`version: 1
name: smoke-attach-wrong
type: local
location: %q
password: %q
`, wrongDir, wrongSecret)
		wrongRes := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": wrongDoc})
		requireStatus(t, wrongRes, http.StatusUnprocessableEntity)
		if strings.Contains(string(wrongRes.Body), wrongSecret) {
			t.Fatalf("wrong-password error leaked the plaintext password: %s", truncateBody(wrongRes.Body))
		}
		if res := server.api(t, http.MethodGet, "/api/v1/repos", nil); res.Status == http.StatusOK {
			var list repositoryList
			res.decode(t, &list)
			for _, existing := range list.Repositories {
				if existing.Name == "smoke-attach-wrong" {
					t.Fatalf("wrong-password repository was persisted: %+v", existing)
				}
			}
		}

		attachDoc := fmt.Sprintf(`version: 1
name: smoke-attach-existing
type: local
location: %q
password: %q
`, externalDir, smokeRepoPassword)
		attachRes := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": attachDoc})
		requireStatus(t, attachRes, http.StatusCreated)
		if strings.Contains(string(attachRes.Body), smokeRepoPassword) {
			t.Fatalf("attach response leaked the plaintext password: %s", truncateBody(attachRes.Body))
		}
		var attached repository
		attachRes.decode(t, &attached)
		requireID(t, "attached repository", attached.ID)
		if attached.Name != "smoke-attach-existing" || attached.Origin != "attach" ||
			attached.Location != externalDir || attached.Password != "***" {
			t.Fatalf("attached repository = %+v", attached)
		}

		// Re-applying the same declarative document must stay idempotent and
		// keep the single persisted row.
		reapplyRes := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": attachDoc})
		requireStatusIn(t, reapplyRes, http.StatusOK, http.StatusCreated)
		var reapplied repository
		reapplyRes.decode(t, &reapplied)
		if reapplied.ID != attached.ID || reapplied.Origin != "attach" {
			t.Fatalf("re-applied repository = %+v, want same attach id %q", reapplied, attached.ID)
		}
		listRes := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, listRes, http.StatusOK)
		var list repositoryList
		listRes.decode(t, &list)
		count := 0
		for _, existing := range list.Repositories {
			if existing.Name == "smoke-attach-existing" {
				count++
				if existing.ID != attached.ID {
					t.Fatalf("reapply duplicated repository: %+v", existing)
				}
			}
		}
		if count != 1 {
			t.Fatalf("attached repository count = %d, want 1 (all: %+v)", count, list.Repositories)
		}
		snapshots := runRestic(t, resticBin, externalDir, resticCLIEnv(t), "snapshots", "--json")
		if strings.TrimSpace(snapshots) != "" && !strings.HasPrefix(strings.TrimSpace(snapshots), "[") {
			t.Fatalf("restic snapshots after idempotent attach = %q", snapshots)
		}
	})

	t.Run("non-empty non-repository directory blocked by default", func(t *testing.T) {
		stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
		requireStatus(t, stateRes, http.StatusOK)
		var flags declarativeStateFlags
		stateRes.decode(t, &flags)
		if flags.AllowInitNonemptyDir {
			t.Fatal("allow_init_nonempty_dir = true on default server, want false")
		}

		nonEmptyDir := filepath.Join(t.TempDir(), "non-empty-blocked")
		writeFile(t, filepath.Join(nonEmptyDir, "keep.txt"), "existing files must stay untouched\n")
		const repoName = "smoke-nonempty-blocked"
		bundleYAML := fmt.Sprintf(`version: 1
repositories:
  - name: %s
    type: local
    location: %q
    password: "smoke-nonempty-blocked-password"
`, repoName, nonEmptyDir)

		planRes := server.api(t, http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": bundleYAML})
		requireStatus(t, planRes, http.StatusConflict)
		requireBodyContains(t, planRes, "non-empty directory is not a restic repository")
		requireBodyContains(t, planRes, "DREY_ALLOW_INIT_NONEMPTY_DIR")

		applyRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundleYAML})
		requireStatus(t, applyRes, http.StatusConflict)
		requireBodyContains(t, applyRes, "non-empty directory is not a restic repository")
		requireBodyContains(t, applyRes, "DREY_ALLOW_INIT_NONEMPTY_DIR")

		if _, err := os.Stat(filepath.Join(nonEmptyDir, "config")); !os.IsNotExist(err) {
			t.Fatalf("blocked directory was initialized: %v", err)
		}
		reposRes := server.api(t, http.MethodGet, "/api/v1/repos", nil)
		requireStatus(t, reposRes, http.StatusOK)
		var list repositoryList
		reposRes.decode(t, &list)
		for _, existing := range list.Repositories {
			if existing.Name == repoName {
				t.Fatalf("blocked repository was persisted: %+v", existing)
			}
		}
	})

	t.Run("secret redaction and preservation across export update and bundle reapply", func(t *testing.T) {
		const (
			repoName   = "smoke-redaction-repo"
			repoSecret = "smoke-redaction-repo-secret-2026"
			hookName   = "smoke-redaction-hook"
			hookSecret = "smoke-redaction-hook-secret-2026"
			sourceName = "smoke-redaction-source"
			backupName = "smoke-redaction-backup"
		)
		repoDir := filepath.Join(t.TempDir(), "redaction-repo")

		var hookRequestsMu sync.Mutex
		type hookRequest struct {
			Path   string
			Header string
		}
		var hookRequests []hookRequest
		hookTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hookRequestsMu.Lock()
			hookRequests = append(hookRequests, hookRequest{
				Path:   r.URL.Path,
				Header: r.Header.Get("Authorization"),
			})
			hookRequestsMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(hookTarget.Close)

		repoYAML := fmt.Sprintf(`version: 1
name: %s
type: local
location: %q
password: %q
`, repoName, repoDir, repoSecret)
		repoRes := server.api(t, http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": repoYAML})
		requireStatus(t, repoRes, http.StatusCreated)
		if strings.Contains(string(repoRes.Body), repoSecret) {
			t.Fatalf("repository create response leaked the password: %s", truncateBody(repoRes.Body))
		}
		var createdRepo repository
		repoRes.decode(t, &createdRepo)
		requireID(t, "redaction repository", createdRepo.ID)

		hookYAML := fmt.Sprintf(`version: 1
name: %s
enabled: true
http:
  url: %s/notify
  method: POST
  headers:
    Content-Type: application/json
  body_template: '{"status":"{{status}}"}'
  secret_header: Authorization
  secret_prefix: "Bearer "
  secret: %q
`, hookName, hookTarget.URL, hookSecret)
		hookRes := server.api(t, http.MethodPost, "/api/v1/hooks/yaml", map[string]any{"yaml": hookYAML})
		requireStatus(t, hookRes, http.StatusCreated)
		if strings.Contains(string(hookRes.Body), hookSecret) {
			t.Fatalf("hook create response leaked the secret: %s", truncateBody(hookRes.Body))
		}
		var createdHook hook
		hookRes.decode(t, &createdHook)
		requireID(t, "redaction hook", createdHook.ID)
		if !createdHook.HasSecret {
			t.Fatalf("created hook has_secret = false: %+v", createdHook)
		}

		exportedRepoRes := server.api(t, http.MethodGet, "/api/v1/repos/"+url.PathEscape(createdRepo.ID)+"/yaml", nil)
		requireStatus(t, exportedRepoRes, http.StatusOK)
		var exportedRepo declarativeYAMLResponse
		exportedRepoRes.decode(t, &exportedRepo)
		if strings.Contains(exportedRepo.YAML, repoSecret) || strings.Contains(exportedRepo.YAML, "password:") {
			t.Fatalf("exported repository YAML leaked the password:\n%s", exportedRepo.YAML)
		}
		for _, want := range []string{"version: 1", "name: " + repoName, "type: local", "location: " + repoDir} {
			if !strings.Contains(exportedRepo.YAML, want) {
				t.Fatalf("exported repository YAML missing %q:\n%s", want, exportedRepo.YAML)
			}
		}

		exportedHookRes := server.api(t, http.MethodGet, "/api/v1/hooks/"+url.PathEscape(createdHook.ID)+"/yaml", nil)
		requireStatus(t, exportedHookRes, http.StatusOK)
		var exportedHook declarativeYAMLResponse
		exportedHookRes.decode(t, &exportedHook)
		if strings.Contains(exportedHook.YAML, hookSecret) || strings.Contains(exportedHook.YAML, "secret:") {
			t.Fatalf("exported hook YAML leaked the secret:\n%s", exportedHook.YAML)
		}
		if !strings.Contains(exportedHook.YAML, "url: "+hookTarget.URL+"/notify") {
			t.Fatalf("exported hook YAML missing url:\n%s", exportedHook.YAML)
		}

		// Reapply exported repository YAML with the omitted password.
		repoUpdateRes := server.api(t, http.MethodPut, "/api/v1/repos/"+url.PathEscape(createdRepo.ID)+"/yaml",
			map[string]any{"yaml": exportedRepo.YAML})
		requireStatus(t, repoUpdateRes, http.StatusOK)
		if strings.Contains(string(repoUpdateRes.Body), repoSecret) {
			t.Fatalf("repository YAML update response leaked the password: %s", truncateBody(repoUpdateRes.Body))
		}

		// Reapply exported hook YAML with a modified non-secret field and the
		// omitted secret.
		updatedHookYAML := strings.Replace(exportedHook.YAML, "/notify", "/notify-updated", 1)
		if updatedHookYAML == exportedHook.YAML {
			t.Fatalf("exported hook YAML did not contain /notify:\n%s", exportedHook.YAML)
		}
		hookUpdateRes := server.api(t, http.MethodPut, "/api/v1/hooks/"+url.PathEscape(createdHook.ID)+"/yaml",
			map[string]any{"yaml": updatedHookYAML})
		requireStatus(t, hookUpdateRes, http.StatusOK)
		if strings.Contains(string(hookUpdateRes.Body), hookSecret) {
			t.Fatalf("hook YAML update response leaked the secret: %s", truncateBody(hookUpdateRes.Body))
		}

		// Re-apply a Bundle for the same entities with both secrets omitted.
		reapplyBundle := fmt.Sprintf(`version: 1
repositories:
  - name: %s
    type: local
    location: %q
hooks:
  - name: %s
    enabled: true
    http:
      url: %s/notify-updated
      method: POST
      headers:
        Content-Type: application/json
      body_template: '{"status":"{{status}}"}'
      secret_header: Authorization
      secret_prefix: "Bearer "
`, repoName, repoDir, hookName, hookTarget.URL)
		bundleRes := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": reapplyBundle})
		requireStatus(t, bundleRes, http.StatusOK)
		var bundleApplied declarativeApplyResponse
		bundleRes.decode(t, &bundleApplied)
		if len(bundleApplied.Created) != 0 || len(bundleApplied.Updated) != 2 {
			t.Fatalf("reapply bundle created/updated = %+v/%+v, want 0/2",
				bundleApplied.Created, bundleApplied.Updated)
		}

		// Prove the repository password is still usable by running a real backup
		// through the server and checking the repository with the restic CLI.
		sourceDir := filepath.Join(t.TempDir(), "redaction-source")
		writeFile(t, filepath.Join(sourceDir, "payload.txt"), "redaction preservation payload\n")
		sourceRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  sourceName,
			"paths": []string{sourceDir},
		})
		requireStatus(t, sourceRes, http.StatusCreated)
		var createdSource source
		sourceRes.decode(t, &createdSource)
		requireID(t, "redaction source", createdSource.ID)

		backupRes := server.api(t, http.MethodPost, "/api/v1/backups", map[string]any{
			"name":      backupName,
			"repo_id":   createdRepo.ID,
			"source_id": createdSource.ID,
		})
		requireStatus(t, backupRes, http.StatusCreated)
		var createdBackup backup
		backupRes.decode(t, &createdBackup)
		requireID(t, "redaction backup", createdBackup.ID)

		firstRun := startBackup(t, server, createdBackup.ID)
		requireTerminalEvent(t, server.streamRunEvents(t, firstRun.ID), firstRun.ID, "run.completed")
		// EventBus publishes the SSE terminal event slightly before finishRun
		// persists the terminal row; poll instead of reading it immediately.
		finished := waitForRunTerminal(t, server, firstRun.ID)
		requireCompletedRun(t, finished)

		resticEnv := resticPasswordEnv(t, repoSecret)
		checkOutput := runRestic(t, resticBin, repoDir, resticEnv, "check")
		if !strings.Contains(checkOutput, "no errors were found") {
			t.Fatalf("restic check after secret-preserving reapply failed:\n%s", checkOutput)
		}
		snapshotOutput := runRestic(t, resticBin, repoDir, resticEnv, "snapshots", "--json")
		var cliSnapshots []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(snapshotOutput), &cliSnapshots); err != nil {
			t.Fatalf("parse restic snapshots JSON: %v\n%s", err, snapshotOutput)
		}
		foundSnapshot := false
		for _, snapshot := range cliSnapshots {
			if snapshot.ID == finished.SnapshotID {
				foundSnapshot = true
				break
			}
		}
		if !foundSnapshot {
			t.Fatalf("restic snapshots %+v do not contain run snapshot %q", cliSnapshots, finished.SnapshotID)
		}

		// Prove the hook secret is still sealed and usable by testing the stored
		// hook and checking the cleartext header on the receiving side.
		hookTestRes := server.api(t, http.MethodPost, "/api/v1/hooks/"+url.PathEscape(createdHook.ID)+"/test", nil)
		requireStatus(t, hookTestRes, http.StatusOK)
		if strings.Contains(string(hookTestRes.Body), hookSecret) {
			t.Fatalf("hook test response leaked the secret: %s", truncateBody(hookTestRes.Body))
		}
		var hookTest declarativeHookTestResult
		hookTestRes.decode(t, &hookTest)
		if hookTest.StatusCode != http.StatusNoContent {
			t.Fatalf("hook test status_code = %d, want 204", hookTest.StatusCode)
		}
		hookRequestsMu.Lock()
		requests := append([]hookRequest(nil), hookRequests...)
		hookRequestsMu.Unlock()
		if len(requests) != 1 || requests[0].Path != "/notify-updated" ||
			requests[0].Header != "Bearer "+hookSecret {
			t.Fatalf("stored hook test request = %+v, want /notify-updated with preserved secret header", requests)
		}

		if strings.Contains(server.logs.String(), repoSecret) || strings.Contains(server.logs.String(), hookSecret) {
			t.Fatal("server logs leaked a declarative repository/hook secret")
		}
	})
}

func TestDreyDeclarativeYAMLNonEmptyDirectoryConfirmation(t *testing.T) {
	resticBin := requireRestic(t)
	server := startDreyServerWithEnv(t, resticBin, "DREY_ALLOW_INIT_NONEMPTY_DIR=true")

	stateRes := server.api(t, http.MethodGet, "/api/v1/state", nil)
	requireStatus(t, stateRes, http.StatusOK)
	var flags declarativeStateFlags
	stateRes.decode(t, &flags)
	if !flags.AllowInitNonemptyDir {
		t.Fatal("allow_init_nonempty_dir = false on server started with DREY_ALLOW_INIT_NONEMPTY_DIR=true")
	}

	nonEmptyDir := filepath.Join(t.TempDir(), "non-empty-confirmed")
	writeFile(t, filepath.Join(nonEmptyDir, "keep.txt"), "existing content kept for confirmation test\n")
	const (
		repoName     = "smoke-nonempty-confirmed"
		repoPassword = "smoke-nonempty-confirmed-password"
	)
	bundleYAML := fmt.Sprintf(`version: 1
repositories:
  - name: %s
    type: local
    location: %q
    password: %q
`, repoName, nonEmptyDir, repoPassword)

	planRes := server.api(t, http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": bundleYAML})
	requireStatus(t, planRes, http.StatusOK)
	var plan declarativePlanResponse
	planRes.decode(t, &plan)
	if !plan.RequiresConfirmation || len(plan.RequiresConfirmationRepos) != 1 ||
		plan.RequiresConfirmationRepos[0] != repoName {
		t.Fatalf("plan confirmation state = %+v, want requires_confirmation for %q", plan, repoName)
	}
	if len(plan.Warnings) != 1 {
		t.Fatalf("plan warnings = %+v, want exactly one warning", plan.Warnings)
	}
	warning := plan.Warnings[0]
	if warning.Kind != "non_empty_directory" || warning.Entity != "repositories" ||
		warning.Name != repoName || !warning.RequiresConfirmation ||
		!strings.Contains(warning.Message, "non-empty directory is not a restic repository") {
		t.Fatalf("plan warning = %+v", warning)
	}
	if _, err := os.Stat(filepath.Join(nonEmptyDir, "config")); !os.IsNotExist(err) {
		t.Fatalf("plan initialized the non-empty directory: %v", err)
	}

	unconfirmed := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundleYAML})
	requireStatus(t, unconfirmed, http.StatusConflict)
	requireBodyContains(t, unconfirmed, "confirm_repo_name")
	requireBodyContains(t, unconfirmed, repoName)

	wrongConfirmed := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{
		"yaml":               bundleYAML,
		"confirm_repo_names": []string{"not-" + repoName},
	})
	requireStatus(t, wrongConfirmed, http.StatusConflict)
	requireBodyContains(t, wrongConfirmed, "confirm_repo_name")

	if _, err := os.Stat(filepath.Join(nonEmptyDir, "config")); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed apply initialized the non-empty directory: %v", err)
	}
	reposBefore := server.api(t, http.MethodGet, "/api/v1/repos", nil)
	requireStatus(t, reposBefore, http.StatusOK)
	var beforeList repositoryList
	reposBefore.decode(t, &beforeList)
	if len(beforeList.Repositories) != 0 {
		t.Fatalf("unconfirmed apply persisted repositories: %+v", beforeList.Repositories)
	}

	confirmed := server.api(t, http.MethodPost, "/api/v1/yaml/apply", map[string]any{
		"yaml":               bundleYAML,
		"confirm_repo_names": []string{repoName},
	})
	requireStatus(t, confirmed, http.StatusOK)
	var applied declarativeApplyResponse
	confirmed.decode(t, &applied)
	if len(applied.Created) != 1 || applied.Created[0] != (declarativeEntityRef{
		Kind: "repositories", Name: repoName,
	}) {
		t.Fatalf("confirmed apply created = %+v", applied.Created)
	}
	if _, err := os.Stat(filepath.Join(nonEmptyDir, "config")); err != nil {
		t.Fatalf("confirmed apply did not initialize restic repository: %v", err)
	}
	if keep, err := os.ReadFile(filepath.Join(nonEmptyDir, "keep.txt")); err != nil ||
		string(keep) != "existing content kept for confirmation test\n" {
		t.Fatalf("confirmed apply clobbered existing file: %q, %v", string(keep), err)
	}
	reposAfter := server.api(t, http.MethodGet, "/api/v1/repos", nil)
	requireStatus(t, reposAfter, http.StatusOK)
	var afterList repositoryList
	reposAfter.decode(t, &afterList)
	if len(afterList.Repositories) != 1 || afterList.Repositories[0].Name != repoName ||
		afterList.Repositories[0].Origin != "init" {
		t.Fatalf("repositories after confirmed apply = %+v", afterList.Repositories)
	}
}
