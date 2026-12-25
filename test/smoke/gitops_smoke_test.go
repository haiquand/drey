//go:build smoke

package smoke

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	gitopsSmokeSyncName      = "smoke-gitops"
	gitopsSmokeRepoName      = "smoke-gitops-repo"
	gitopsSmokeSourceName    = "smoke-gitops-source"
	gitopsSmokeHookName      = "smoke-gitops-hook"
	gitopsSmokeBackupName    = "smoke-gitops-backup"
	gitopsSmokeJobName       = "smoke-gitops-job"
	gitopsSmokeConflictName  = "smoke-gitops-conflict-source"
	gitopsSmokeRepoPassword  = "smoke-gitops-repo-password-2026"
	gitopsSmokeHookSecret    = "smoke-gitops-hook-secret-2026"
	gitopsSmokeHookSecretV2  = "smoke-gitops-hook-secret-v2-2026"
	gitopsSmokeWebhookWaitTO = 2 * time.Minute
)

type gitopsSmokeSync struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	RepoURL          string          `json:"repo_url"`
	Branch           string          `json:"branch"`
	ScanPaths        []string        `json:"scan_paths"`
	HasAuthSecret    bool            `json:"has_auth_secret"`
	HasWebhookSecret bool            `json:"has_webhook_secret"`
	AutoApply        bool            `json:"auto_apply"`
	AutoApplyDeletes bool            `json:"auto_apply_deletes"`
	Enabled          bool            `json:"enabled"`
	LastCommitSHA    string          `json:"last_commit_sha"`
	LastStatus       string          `json:"last_status"`
	LastError        string          `json:"last_error"`
	LastPlan         json.RawMessage `json:"last_plan,omitempty"`
	LastSyncedAt     *time.Time      `json:"last_synced_at,omitempty"`
	WebhookURL       string          `json:"webhook_url"`
	WebhookSecret    string          `json:"webhook_secret,omitempty"`
}

type gitopsSmokePlanCounts struct {
	Create    int `json:"create"`
	Update    int `json:"update"`
	Delete    int `json:"delete"`
	Conflict  int `json:"conflict"`
	Warning   int `json:"warning"`
	Unchanged int `json:"unchanged"`
}

type gitopsSmokeFieldDiff struct {
	Field  string `json:"field"`
	Old    any    `json:"old"`
	New    any    `json:"new"`
	Secret bool   `json:"secret,omitempty"`
}

type gitopsSmokePlanItem struct {
	EntityType string                 `json:"entity_type"`
	Name       string                 `json:"name"`
	ResourceID string                 `json:"resource_id"`
	Action     string                 `json:"action"`
	Reason     string                 `json:"reason"`
	Fields     []gitopsSmokeFieldDiff `json:"fields"`
	File       string                 `json:"file,omitempty"`
	Line       int                    `json:"line,omitempty"`
	Location   string                 `json:"location,omitempty"`
}

type gitopsSmokePlan struct {
	SyncID          string                `json:"sync_id"`
	SyncName        string                `json:"sync_name"`
	ManagedBy       string                `json:"managed_by"`
	CommitSHA       string                `json:"commit_sha"`
	Items           []gitopsSmokePlanItem `json:"items"`
	Counts          gitopsSmokePlanCounts `json:"counts"`
	HasConflicts    bool                  `json:"has_conflicts"`
	HasDeletes      bool                  `json:"has_deletes"`
	HasRepoWarnings bool                  `json:"has_repo_warnings"`
}

type gitopsSmokeApplyResult struct {
	Plan       *gitopsSmokePlan `json:"plan"`
	Status     string           `json:"status"`
	Applied    int              `json:"applied"`
	Skipped    int              `json:"skipped"`
	Errors     int              `json:"errors"`
	Created    int              `json:"created"`
	Updated    int              `json:"updated"`
	Deleted    int              `json:"deleted"`
	CommitSHA  string           `json:"commit_sha"`
	HasChanges bool             `json:"has_changes"`
}

type gitopsSmokeWebhookResponse struct {
	Status       string                  `json:"status"`
	SyncID       string                  `json:"sync_id"`
	SyncName     string                  `json:"sync_name,omitempty"`
	Triggered    bool                    `json:"triggered"`
	Deduplicated bool                    `json:"deduplicated,omitempty"`
	Skipped      bool                    `json:"skipped,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
	Apply        *gitopsSmokeApplyResult `json:"apply,omitempty"`
	Plan         *gitopsSmokePlan        `json:"plan,omitempty"`
}

type gitopsSmokeAudit struct {
	ID           string         `json:"id"`
	Actor        string         `json:"actor"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   string         `json:"resource_id"`
	ResourceName string         `json:"resource_name"`
	Trigger      string         `json:"trigger"`
	Status       string         `json:"status"`
	Detail       map[string]any `json:"detail"`
	ErrorMsg     string         `json:"error_msg"`
}

type gitopsSmokeAuditList struct {
	Audits []gitopsSmokeAudit `json:"audits"`
}

type gitopsSmokeRepository struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Location  string `json:"location"`
	ManagedBy string `json:"managed_by"`
	Origin    string `json:"origin"`
	Password  string `json:"password"`
}

type gitopsSmokeRepoList struct {
	Repositories []gitopsSmokeRepository `json:"repositories"`
}

type gitopsSmokeSource struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Paths     []string `json:"paths"`
	Excludes  []string `json:"excludes"`
	ManagedBy string   `json:"managed_by"`
}

type gitopsSmokeSourceList struct {
	Sources []gitopsSmokeSource `json:"sources"`
}

type gitopsSmokeHook struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Config    map[string]any `json:"config"`
	HasSecret bool           `json:"has_secret"`
	Enabled   bool           `json:"enabled"`
	ManagedBy string         `json:"managed_by"`
}

type gitopsSmokeHookList struct {
	Hooks []gitopsSmokeHook `json:"hooks"`
}

type gitopsSmokeBackup struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	RepoID    string   `json:"repo_id"`
	SourceID  string   `json:"source_id"`
	ManagedBy string   `json:"managed_by"`
	Tags      []string `json:"tags"`
}

type gitopsSmokeBackupList struct {
	Backups []gitopsSmokeBackup `json:"backups"`
}

type gitopsSmokeJob struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Mode      string         `json:"mode"`
	ManagedBy string         `json:"managed_by"`
	Hooks     map[string]any `json:"hooks"`
}

type gitopsSmokeJobList struct {
	Jobs []gitopsSmokeJob `json:"jobs"`
}

type gitopsSmokeGitRepo struct {
	t    *testing.T
	root string
	bare string
	work string
	env  []string
}

func newGitopsSmokeGitRepo(t *testing.T) *gitopsSmokeGitRepo {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "git-home")
	if err := os.MkdirAll(home, 0o750); err != nil {
		t.Fatalf("create git home: %v", err)
	}
	env := append(filteredEnv("HOME", "GIT_", "SOPS_"),
		"HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	bare := filepath.Join(root, "repo.git")
	work := filepath.Join(root, "work")
	r := &gitopsSmokeGitRepo{t: t, root: root, bare: bare, work: work, env: env}
	r.run(root, "init", "--bare", "-b", "main", bare)
	r.run(root, "init", "-b", "main", work)
	r.run(work, "config", "user.email", "smoke@example.test")
	r.run(work, "config", "user.name", "Drey Smoke")
	r.run(work, "config", "commit.gpgsign", "false")
	r.run(work, "remote", "add", "origin", bare)
	return r
}

func (r *gitopsSmokeGitRepo) run(dir string, args ...string) string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), gitopsSmokeWebhookWaitTO)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = r.env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		r.t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func (r *gitopsSmokeGitRepo) commit(files map[string]string, remove ...string) string {
	r.t.Helper()
	for rel, content := range files {
		full := filepath.Join(r.work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			r.t.Fatalf("create %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(content), 0o640); err != nil {
			r.t.Fatalf("write %s: %v", rel, err)
		}
	}
	for _, rel := range remove {
		if err := os.Remove(filepath.Join(r.work, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			r.t.Fatalf("remove %s: %v", rel, err)
		}
	}
	r.run(r.work, "add", "-A")
	r.run(r.work, "commit", "--allow-empty", "-m", "smoke gitops update")
	r.run(r.work, "push", "origin", "main")
	return r.run(r.work, "rev-parse", "HEAD")
}

type gitopsSmokeSopsTools struct {
	available  bool
	sopsBin    string
	privateKey string
	publicKey  string
}

func findGitopsSmokeSopsTools(t *testing.T) gitopsSmokeSopsTools {
	t.Helper()
	sopsBin, sopsErr := exec.LookPath("sops")
	_, ageErr := exec.LookPath("age")
	ageKeygen, keygenErr := exec.LookPath("age-keygen")
	if sopsErr != nil || ageErr != nil || keygenErr != nil {
		return gitopsSmokeSopsTools{}
	}
	keyFile := filepath.Join(t.TempDir(), "age-key.txt")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ageKeygen, "-o", keyFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("age-keygen failed: %v\n%s", err, out)
	}
	rawKey, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read age key: %v", err)
	}
	privateKey := ""
	for _, line := range strings.Split(string(rawKey), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "AGE-SECRET-KEY-") {
			privateKey = trimmed
			break
		}
	}
	if privateKey == "" {
		t.Fatal("age-keygen output did not contain a private key")
	}
	pubOut, err := exec.CommandContext(ctx, ageKeygen, "-y", keyFile).Output()
	if err != nil {
		t.Fatalf("age-keygen -y failed: %v", err)
	}
	publicKey := strings.TrimSpace(string(pubOut))
	if publicKey == "" {
		t.Fatal("age-keygen -y returned an empty public key")
	}
	return gitopsSmokeSopsTools{
		available:  true,
		sopsBin:    sopsBin,
		privateKey: privateKey,
		publicKey:  publicKey,
	}
}

func (s gitopsSmokeSopsTools) encryptYAML(t *testing.T, plaintext string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.sopsBin,
		"--encrypt",
		"--age", s.publicKey,
		"--input-type", "yaml",
		"--output-type", "yaml",
		"/dev/stdin",
	)
	cmd.Stdin = strings.NewReader(plaintext)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("sops encrypt failed: %v", err)
	}
	if stdout.Len() == 0 {
		t.Fatal("sops encrypt returned empty output")
	}
	if strings.Contains(stdout.String(), plaintext) {
		t.Fatal("sops encrypt output still contained the plaintext document")
	}
	return stdout.Bytes()
}

func gitopsSmokeRequireStatus(t *testing.T, res *httpResult, want int) {
	t.Helper()
	if res.Status != want {
		t.Fatalf("%s %s status = %d, want %d", res.Method, res.Path, res.Status, want)
	}
}

func gitopsSmokeDecode(t *testing.T, res *httpResult, dst any) {
	t.Helper()
	if err := json.Unmarshal(res.Body, dst); err != nil {
		t.Fatalf("decode %s %s body: %v", res.Method, res.Path, err)
	}
}

func gitopsSmokeAssertNoSecrets(t *testing.T, label string, body []byte, secrets ...string) {
	t.Helper()
	text := string(body)
	for i, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(text, secret) {
			t.Fatalf("%s leaked plaintext secret[%d]", label, i)
		}
	}
}

func gitopsSmokeRawRequest(t *testing.T, server *serverProcess, method, path string, body []byte, headers map[string]string) *httpResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, server.baseURL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build raw %s %s: %v", method, path, err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := server.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	buffered, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return &httpResult{
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   buffered,
	}
}

func gitopsSmokeSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func gitopsSmokeGetList(t *testing.T, server *serverProcess, path string, dst any) []byte {
	t.Helper()
	res := server.api(t, http.MethodGet, path, nil)
	gitopsSmokeRequireStatus(t, res, http.StatusOK)
	gitopsSmokeDecode(t, res, dst)
	return res.Body
}

func gitopsSmokeAudits(t *testing.T, server *serverProcess, query string) []gitopsSmokeAudit {
	t.Helper()
	var list gitopsSmokeAuditList
	gitopsSmokeGetList(t, server, "/api/v1/audits"+query, &list)
	return list.Audits
}

func gitopsSmokeFindPlanItem(t *testing.T, plan *gitopsSmokePlan, entityType, name string) gitopsSmokePlanItem {
	t.Helper()
	for _, item := range plan.Items {
		if item.EntityType == entityType && item.Name == name {
			return item
		}
	}
	t.Fatalf("plan has no item for %s/%s", entityType, name)
	return gitopsSmokePlanItem{}
}

func gitopsSmokeSnapshotDir(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot repository dir %s: %v", root, err)
	}
	return out
}

func TestDreyGitOpsSyncSmokeWithLocalGitSOPSAndWebhook(t *testing.T) {
	resticBin := requireRestic(t)

	repo := newGitopsSmokeGitRepo(t)
	workRoot := t.TempDir()
	repoDir := filepath.Join(workRoot, "restic-repo")
	sourceDir := filepath.Join(workRoot, "source")
	if err := os.MkdirAll(sourceDir, 0o750); err != nil {
		t.Fatalf("create source dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "payload.txt"), []byte("gitops smoke payload\n"), 0o640); err != nil {
		t.Fatalf("write source payload: %v", err)
	}

	tools := findGitopsSmokeSopsTools(t)
	usedRealSOPS := tools.available
	if !usedRealSOPS {
		t.Log("sops/age tools not available; using plaintext SOPS fallback fields")
	}

	baseBundle := func(sourcePath string, withSOPS bool) string {
		password := fmt.Sprintf("%q", gitopsSmokeRepoPassword)
		if withSOPS {
			password = `"sops://secrets/credentials.sops.yaml#repository.password"`
		}
		var b strings.Builder
		fmt.Fprintf(&b, `version: 1
repositories:
  - name: %s
    type: local
    location: %q
    password: %s
sources:
  - name: %s
    paths:
      - %q
    excludes:
      - %q
backups:
  - name: %s
    repo_name: %s
    source_name: %s
    tags:
      - daily
jobs:
  - name: %s
    hooks:
      on_success:
        - %s
    steps:
      - id: run
        uses: backup
        with:
          backup_name: %s
      - id: verify
        uses: check
        with:
          repo_name: %s
`, gitopsSmokeRepoName, repoDir, password,
			gitopsSmokeSourceName, sourcePath, "*.tmp",
			gitopsSmokeBackupName, gitopsSmokeRepoName, gitopsSmokeSourceName,
			gitopsSmokeJobName, gitopsSmokeHookName, gitopsSmokeBackupName, gitopsSmokeRepoName)
		return b.String()
	}

	hookPlain := fmt.Sprintf(`version: 1
hooks:
  - name: %s
    enabled: true
    http:
      url: "https://hooks.example.test/%s"
      method: POST
      secret: %q
`, gitopsSmokeHookName, gitopsSmokeHookName, gitopsSmokeHookSecret)

	initialFiles := map[string]string{}
	if usedRealSOPS {
		initialFiles["secrets/credentials.sops.yaml"] = string(tools.encryptYAML(t, fmt.Sprintf("repository:\n  password: %q\n", gitopsSmokeRepoPassword)))
		initialFiles["bundle/hooks.sops.yaml"] = string(tools.encryptYAML(t, hookPlain))
	} else {
		initialFiles["bundle/hooks.yaml"] = hookPlain
	}
	initialFiles["bundle/base.yaml"] = baseBundle(sourceDir, usedRealSOPS)
	commit1 := repo.commit(initialFiles)

	extraEnv := []string{}
	if usedRealSOPS {
		extraEnv = append(extraEnv, "SOPS_AGE_KEY="+tools.privateKey)
	}
	server := startDreyServerWithEnv(t, resticBin, extraEnv...)

	secrets := []string{gitopsSmokeRepoPassword, gitopsSmokeHookSecret}
	var webhookSecret string

	t.Run("create plan apply and protect git managed entities", func(t *testing.T) {
		createRes := server.api(t, http.MethodPost, "/api/v1/syncs", map[string]any{
			"name":       gitopsSmokeSyncName,
			"repo_url":   repo.bare,
			"branch":     "main",
			"scan_paths": []string{"bundle"},
			"auth_type":  "none",
			"enabled":    true,
		})
		gitopsSmokeRequireStatus(t, createRes, http.StatusCreated)
		var created gitopsSmokeSync
		gitopsSmokeDecode(t, createRes, &created)
		if created.ID == "" || created.Name != gitopsSmokeSyncName {
			t.Fatal("created sync is missing id/name")
		}
		if !created.HasWebhookSecret || created.WebhookSecret == "" ||
			!strings.Contains(created.WebhookURL, "/hooks/generic/sync/"+url.PathEscape(created.Name)) {
			t.Fatal("created sync is missing one-time webhook URL/secret")
		}
		webhookSecret = created.WebhookSecret

		getRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
		gitopsSmokeRequireStatus(t, getRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync GET", getRes.Body, append(secrets, webhookSecret)...)

		planRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+created.ID+"/plan", nil)
		gitopsSmokeRequireStatus(t, planRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync plan response", planRes.Body, secrets...)
		var plan gitopsSmokePlan
		gitopsSmokeDecode(t, planRes, &plan)
		if plan.CommitSHA != commit1 || plan.ManagedBy != "git:"+gitopsSmokeSyncName || plan.SyncName != gitopsSmokeSyncName {
			t.Fatalf("initial plan identity mismatch: commit=%t managed=%t name=%t", plan.CommitSHA == commit1, plan.ManagedBy == "git:"+gitopsSmokeSyncName, plan.SyncName == gitopsSmokeSyncName)
		}
		if plan.Counts.Create != 5 || plan.Counts.Update != 0 || plan.Counts.Delete != 0 || plan.Counts.Conflict != 0 || plan.Counts.Warning != 0 {
			t.Fatalf("initial plan counts = %+v, want 5 creates", plan.Counts)
		}
		for _, expected := range []struct {
			entity string
			name   string
		}{
			{"repositories", gitopsSmokeRepoName},
			{"sources", gitopsSmokeSourceName},
			{"hooks", gitopsSmokeHookName},
			{"backups", gitopsSmokeBackupName},
			{"jobs", gitopsSmokeJobName},
		} {
			item := gitopsSmokeFindPlanItem(t, &plan, expected.entity, expected.name)
			if item.Action != "create" {
				t.Fatalf("plan item %s/%s action = %q, want create", expected.entity, expected.name, item.Action)
			}
		}

		applyRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+created.ID+"/apply", map[string]any{
			"expected_commit_sha": plan.CommitSHA,
		})
		gitopsSmokeRequireStatus(t, applyRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync apply response", applyRes.Body, secrets...)
		var applied gitopsSmokeApplyResult
		gitopsSmokeDecode(t, applyRes, &applied)
		if applied.Status != "succeeded" || applied.Created != 5 || applied.Applied != 5 || applied.CommitSHA != commit1 {
			t.Fatalf("apply result = status:%q created:%d applied:%d commitMatch:%t", applied.Status, applied.Created, applied.Applied, applied.CommitSHA == commit1)
		}

		own := "git:" + gitopsSmokeSyncName
		var repos gitopsSmokeRepoList
		reposRaw := gitopsSmokeGetList(t, server, "/api/v1/repos", &repos)
		gitopsSmokeAssertNoSecrets(t, "repos list", reposRaw, secrets...)
		if len(repos.Repositories) != 1 || repos.Repositories[0].Name != gitopsSmokeRepoName ||
			repos.Repositories[0].ManagedBy != own || repos.Repositories[0].Location != repoDir ||
			repos.Repositories[0].Origin != "init" || repos.Repositories[0].Password != "***" {
			t.Fatal("managed repository was not created as expected")
		}
		repoID := repos.Repositories[0].ID

		var sources gitopsSmokeSourceList
		sourcesRaw := gitopsSmokeGetList(t, server, "/api/v1/sources", &sources)
		gitopsSmokeAssertNoSecrets(t, "sources list", sourcesRaw, secrets...)
		if len(sources.Sources) != 1 || sources.Sources[0].Name != gitopsSmokeSourceName ||
			sources.Sources[0].ManagedBy != own || len(sources.Sources[0].Paths) != 1 ||
			sources.Sources[0].Paths[0] != sourceDir || len(sources.Sources[0].Excludes) != 1 ||
			sources.Sources[0].Excludes[0] != "*.tmp" {
			t.Fatal("managed source was not created as expected")
		}
		sourceID := sources.Sources[0].ID

		var hooks gitopsSmokeHookList
		hooksRaw := gitopsSmokeGetList(t, server, "/api/v1/hooks", &hooks)
		gitopsSmokeAssertNoSecrets(t, "hooks list", hooksRaw, secrets...)
		if len(hooks.Hooks) != 1 || hooks.Hooks[0].Name != gitopsSmokeHookName ||
			hooks.Hooks[0].ManagedBy != own || !hooks.Hooks[0].HasSecret || !hooks.Hooks[0].Enabled {
			t.Fatal("managed hook was not created as expected")
		}
		hookID := hooks.Hooks[0].ID

		var backups gitopsSmokeBackupList
		backupsRaw := gitopsSmokeGetList(t, server, "/api/v1/backups", &backups)
		gitopsSmokeAssertNoSecrets(t, "backups list", backupsRaw, secrets...)
		if len(backups.Backups) != 1 || backups.Backups[0].Name != gitopsSmokeBackupName ||
			backups.Backups[0].ManagedBy != own || backups.Backups[0].RepoID != repoID ||
			backups.Backups[0].SourceID != sourceID {
			t.Fatal("managed backup was not created as expected")
		}
		backupID := backups.Backups[0].ID

		var jobs gitopsSmokeJobList
		jobsRaw := gitopsSmokeGetList(t, server, "/api/v1/jobs", &jobs)
		gitopsSmokeAssertNoSecrets(t, "jobs list", jobsRaw, secrets...)
		if len(jobs.Jobs) != 1 || jobs.Jobs[0].Name != gitopsSmokeJobName ||
			jobs.Jobs[0].ManagedBy != own || jobs.Jobs[0].Mode != "graph" {
			t.Fatal("managed job was not created as expected")
		}
		jobID := jobs.Jobs[0].ID

		syncGetRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
		gitopsSmokeRequireStatus(t, syncGetRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync GET after apply", syncGetRes.Body, secrets...)
		var storedSync gitopsSmokeSync
		gitopsSmokeDecode(t, syncGetRes, &storedSync)
		if storedSync.LastCommitSHA != commit1 || storedSync.LastStatus != "succeeded" || storedSync.LastError != "" {
			t.Fatalf("stored sync state mismatch after apply: status=%q errorEmpty=%t commitMatch=%t", storedSync.LastStatus, storedSync.LastError == "", storedSync.LastCommitSHA == commit1)
		}

		// UI protection: every direct write/delete against git:<sync> entities is 409.
		protected := []struct {
			entity     string
			id         string
			updateVerb string
			basePath   string
		}{
			{"repository", repoID, http.MethodPatch, "/api/v1/repos/"},
			{"source", sourceID, http.MethodPut, "/api/v1/sources/"},
			{"hook", hookID, http.MethodPut, "/api/v1/hooks/"},
			{"backup", backupID, http.MethodPatch, "/api/v1/backups/"},
		}
		for _, tc := range protected {
			upd := server.api(t, tc.updateVerb, tc.basePath+tc.id, map[string]any{})
			gitopsSmokeRequireStatus(t, upd, http.StatusConflict)
			del := server.api(t, http.MethodDelete, tc.basePath+tc.id, nil)
			gitopsSmokeRequireStatus(t, del, http.StatusConflict)
			if tc.entity == "repository" {
				// Keep the id for later repository removal verification.
				_ = repoID
			}
		}
		// Job write routes are retired entirely (405 Method Not Allowed).
		gitopsSmokeRequireStatus(t, server.api(t, http.MethodPut, "/api/v1/jobs/"+jobID, map[string]any{}), http.StatusMethodNotAllowed)
		gitopsSmokeRequireStatus(t, server.api(t, http.MethodDelete, "/api/v1/jobs/"+jobID, nil), http.StatusMethodNotAllowed)

		// A UI-managed entity with the same name as a new Git entity must be
		// protected by a conflict item and never overwritten.
		uiPath := filepath.Join(workRoot, "ui-conflict-source")
		uiRes := server.api(t, http.MethodPost, "/api/v1/sources", map[string]any{
			"name":  gitopsSmokeConflictName,
			"paths": []string{uiPath},
		})
		gitopsSmokeRequireStatus(t, uiRes, http.StatusCreated)
		var uiSource gitopsSmokeSource
		gitopsSmokeDecode(t, uiRes, &uiSource)
		if uiSource.ManagedBy != "ui" || len(uiSource.Paths) != 1 || uiSource.Paths[0] != uiPath {
			t.Fatal("UI conflict source was not created as ui-managed")
		}
		conflictYAML := fmt.Sprintf(`version: 1
sources:
  - name: %s
    paths:
      - %q
`, gitopsSmokeConflictName, filepath.Join(workRoot, "git-conflict-source"))
		commitConflict := repo.commit(map[string]string{"bundle/conflict.yaml": conflictYAML})
		conflictPlanRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+created.ID+"/plan", nil)
		gitopsSmokeRequireStatus(t, conflictPlanRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "conflict plan response", conflictPlanRes.Body, secrets...)
		var conflictPlan gitopsSmokePlan
		gitopsSmokeDecode(t, conflictPlanRes, &conflictPlan)
		if conflictPlan.CommitSHA != commitConflict || !conflictPlan.HasConflicts || conflictPlan.Counts.Conflict != 1 {
			t.Fatal("conflict plan did not report exactly one managed_by conflict")
		}
		conflictItem := gitopsSmokeFindPlanItem(t, &conflictPlan, "sources", gitopsSmokeConflictName)
		if conflictItem.Action != "conflict" || !strings.Contains(conflictItem.Reason, "managed_by") {
			t.Fatal("conflict plan item did not protect the UI-managed entity")
		}
		if conflictItem.File != "bundle/conflict.yaml" || conflictItem.Line <= 0 ||
			!strings.HasPrefix(conflictItem.Location, "bundle/conflict.yaml:") {
			t.Fatalf("conflict provenance = file:%q line:%d location:%q, want bundle/conflict.yaml file:line",
				conflictItem.File, conflictItem.Line, conflictItem.Location)
		}
		conflictHasManagedBy, conflictHasPaths := false, false
		for _, field := range conflictItem.Fields {
			switch field.Field {
			case "managed_by":
				conflictHasManagedBy = true
			case "paths":
				conflictHasPaths = true
			}
		}
		if !conflictHasManagedBy || !conflictHasPaths {
			t.Fatalf("conflict field diff = %+v, want managed_by and paths", conflictItem.Fields)
		}
		var sourcesAfterConflict gitopsSmokeSourceList
		gitopsSmokeGetList(t, server, "/api/v1/sources", &sourcesAfterConflict)
		foundUI := false
		for _, item := range sourcesAfterConflict.Sources {
			if item.Name == gitopsSmokeConflictName {
				foundUI = true
				if item.ManagedBy != "ui" || len(item.Paths) != 1 || item.Paths[0] != uiPath {
					t.Fatal("conflict plan mutated the UI-managed source")
				}
			}
		}
		if !foundUI {
			t.Fatal("UI-managed source disappeared after conflict plan")
		}

		// Prepare commit 2: update the source, remove the repository and its
		// dependent backup/job, and remove the conflict declaration.
		updatedSourceDir := filepath.Join(workRoot, "source-updated")
		if err := os.MkdirAll(updatedSourceDir, 0o750); err != nil {
			t.Fatalf("create updated source dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "gitops-smoke-sentinel.txt"), []byte("repository disk data must survive\n"), 0o640); err != nil {
			t.Fatalf("write repository sentinel: %v", err)
		}
		beforeDisk := gitopsSmokeSnapshotDir(t, repoDir)
		if len(beforeDisk) == 0 {
			t.Fatal("repository disk snapshot is empty")
		}
		baseV2 := fmt.Sprintf(`version: 1
sources:
  - name: %s
    paths:
      - %q
    excludes:
      - "*.tmp"
      - "*.bak"
`, gitopsSmokeSourceName, updatedSourceDir)
		hookPlainV2 := fmt.Sprintf(`version: 1
hooks:
  - name: %s
    enabled: true
    http:
      url: "https://hooks.example.test/%s-v2"
      method: POST
      secret: %q
`, gitopsSmokeHookName, gitopsSmokeHookName, gitopsSmokeHookSecretV2)
		commit2Files := map[string]string{"bundle/base.yaml": baseV2}
		if usedRealSOPS {
			commit2Files["bundle/hooks.sops.yaml"] = string(tools.encryptYAML(t, hookPlainV2))
		} else {
			commit2Files["bundle/hooks.yaml"] = hookPlainV2
		}
		commit2 := repo.commit(commit2Files, "bundle/conflict.yaml")
		secrets = append(secrets, gitopsSmokeHookSecretV2)

		// SOPS Diff keeps non-secret fields readable while masking only the
		// secret fields and scrubbing plaintext secret values.
		sopsPlanRes := server.api(t, http.MethodPost, "/api/v1/syncs/"+created.ID+"/plan", nil)
		gitopsSmokeRequireStatus(t, sopsPlanRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "SOPS diff plan response", sopsPlanRes.Body, secrets...)
		var sopsPlan gitopsSmokePlan
		gitopsSmokeDecode(t, sopsPlanRes, &sopsPlan)
		hookPlanItem := gitopsSmokeFindPlanItem(t, &sopsPlan, "hooks", gitopsSmokeHookName)
		if hookPlanItem.Action != "update" {
			t.Fatalf("SOPS hook plan action = %q, want update", hookPlanItem.Action)
		}
		var hookURLField, hookSecretField *gitopsSmokeFieldDiff
		for i := range hookPlanItem.Fields {
			switch hookPlanItem.Fields[i].Field {
			case "http.url":
				hookURLField = &hookPlanItem.Fields[i]
			case "http.secret":
				hookSecretField = &hookPlanItem.Fields[i]
			}
		}
		wantHookURL := fmt.Sprintf("https://hooks.example.test/%s-v2", gitopsSmokeHookName)
		if hookURLField == nil || hookURLField.Secret || hookURLField.New != "https://hooks.example.test" {
			t.Fatalf("SOPS hook http.url field not readable at host level: %+v (all fields: %+v)", hookURLField, hookPlanItem.Fields)
		}
		if hookSecretField == nil || !hookSecretField.Secret || hookSecretField.Old != "***" || hookSecretField.New != "***" {
			t.Fatalf("SOPS hook http.secret field not masked: %+v (all fields: %+v)", hookSecretField, hookPlanItem.Fields)
		}

		patchRes := server.api(t, http.MethodPatch, "/api/v1/syncs/"+created.ID, map[string]any{
			"auto_apply":         true,
			"auto_apply_deletes": true,
		})
		gitopsSmokeRequireStatus(t, patchRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync patch response", patchRes.Body, append(secrets, webhookSecret)...)

		// Wrong signature must be 401 with zero side effects.
		stateBeforeRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
		gitopsSmokeRequireStatus(t, stateBeforeRes, http.StatusOK)
		var stateBefore gitopsSmokeSync
		gitopsSmokeDecode(t, stateBeforeRes, &stateBefore)
		auditsBefore := gitopsSmokeAudits(t, server, fmt.Sprintf("?resource_type=git_sync&resource_id=%s&limit=500", created.ID))

		webhookBody, err := json.Marshal(map[string]any{
			"ref":   "refs/heads/main",
			"after": commit2,
		})
		if err != nil {
			t.Fatalf("marshal webhook payload: %v", err)
		}
		deliveryID := "smoke-gitops-delivery-1"
		hugeBody := bytes.Repeat([]byte("x"), (1<<20)+1)
		hugeRes := gitopsSmokeRawRequest(t, server, http.MethodPost, "/hooks/github/sync/"+created.ID, hugeBody, map[string]string{
			"Content-Type":        "application/json",
			"X-Hub-Signature-256": gitopsSmokeSignature(webhookSecret, hugeBody),
			"X-GitHub-Delivery":   deliveryID,
		})
		if hugeRes.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized webhook status = %d, want 413", hugeRes.Status)
		}
		wrongRes := gitopsSmokeRawRequest(t, server, http.MethodPost, "/hooks/github/sync/"+created.ID, webhookBody, map[string]string{
			"Content-Type":        "application/json",
			"X-Hub-Signature-256": gitopsSmokeSignature("wrong-secret", webhookBody),
			"X-GitHub-Delivery":   deliveryID,
		})
		if wrongRes.Status != http.StatusUnauthorized {
			t.Fatalf("wrong-signature webhook status = %d, want 401", wrongRes.Status)
		}
		stateAfterWrongRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+created.ID, nil)
		gitopsSmokeRequireStatus(t, stateAfterWrongRes, http.StatusOK)
		var stateAfterWrong gitopsSmokeSync
		gitopsSmokeDecode(t, stateAfterWrongRes, &stateAfterWrong)
		if stateAfterWrong.LastCommitSHA != stateBefore.LastCommitSHA ||
			stateAfterWrong.LastStatus != stateBefore.LastStatus ||
			stateAfterWrong.LastSyncedAt == nil || stateBefore.LastSyncedAt == nil ||
			!stateAfterWrong.LastSyncedAt.Equal(*stateBefore.LastSyncedAt) {
			t.Fatal("wrong-signature webhook mutated sync state")
		}
		auditsAfterWrong := gitopsSmokeAudits(t, server, fmt.Sprintf("?resource_type=git_sync&resource_id=%s&limit=500", created.ID))
		if len(auditsAfterWrong) != len(auditsBefore) {
			t.Fatal("wrong-signature webhook created an audit record")
		}

		// Valid signature triggers plan + auto-apply convergence. Reusing the
		// same delivery id proves rejected oversized/bad-signature deliveries did
		// not poison the dedup cache.
		validRes := gitopsSmokeRawRequest(t, server, http.MethodPost, "/hooks/github/sync/"+created.ID, webhookBody, map[string]string{
			"Content-Type":        "application/json",
			"X-Hub-Signature-256": gitopsSmokeSignature(webhookSecret, webhookBody),
			"X-GitHub-Delivery":   deliveryID,
		})
		gitopsSmokeRequireStatus(t, validRes, http.StatusAccepted)
		gitopsSmokeAssertNoSecrets(t, "valid webhook response", validRes.Body, append(secrets, webhookSecret)...)
		var webhookResp gitopsSmokeWebhookResponse
		gitopsSmokeDecode(t, validRes, &webhookResp)
		if webhookResp.Status != "applied" || !webhookResp.Triggered || webhookResp.Apply == nil ||
			webhookResp.Apply.Status != "succeeded" || webhookResp.Apply.CommitSHA != commit2 ||
			webhookResp.Apply.Updated < 1 || webhookResp.Apply.Deleted != 3 {
			t.Fatal("valid webhook did not converge the updated commit")
		}

		// Verify convergence and that the removed repository is only detached
		// from SQLite: disk files must remain byte-for-byte intact.
		var reposAfter gitopsSmokeRepoList
		reposAfterRaw := gitopsSmokeGetList(t, server, "/api/v1/repos", &reposAfter)
		gitopsSmokeAssertNoSecrets(t, "repos after delete", reposAfterRaw, secrets...)
		if len(reposAfter.Repositories) != 0 {
			t.Fatal("removed repository is still listed by the API")
		}
		var backupsAfter gitopsSmokeBackupList
		gitopsSmokeGetList(t, server, "/api/v1/backups", &backupsAfter)
		if len(backupsAfter.Backups) != 0 {
			t.Fatal("removed dependent backup is still listed")
		}
		var jobsAfter gitopsSmokeJobList
		gitopsSmokeGetList(t, server, "/api/v1/jobs", &jobsAfter)
		if len(jobsAfter.Jobs) != 0 {
			t.Fatal("job was not removed from Git convergence")
		}
		var sourcesAfter gitopsSmokeSourceList
		sourcesAfterRaw := gitopsSmokeGetList(t, server, "/api/v1/sources", &sourcesAfter)
		gitopsSmokeAssertNoSecrets(t, "sources after update", sourcesAfterRaw, secrets...)
		updatedSourceFound := false
		uiConflictRetained := false
		for _, item := range sourcesAfter.Sources {
			switch item.Name {
			case gitopsSmokeSourceName:
				updatedSourceFound = true
				if item.ManagedBy != own || len(item.Paths) != 1 || item.Paths[0] != updatedSourceDir ||
					len(item.Excludes) != 2 || item.Excludes[0] != "*.tmp" || item.Excludes[1] != "*.bak" {
					t.Fatal("source update did not converge")
				}
			case gitopsSmokeConflictName:
				uiConflictRetained = true
				if item.ManagedBy != "ui" || len(item.Paths) != 1 || item.Paths[0] != uiPath {
					t.Fatal("UI-managed conflict source was overwritten or removed")
				}
			}
		}
		if !updatedSourceFound || !uiConflictRetained {
			t.Fatal("source convergence did not preserve or update expected entries")
		}
		var hooksAfter gitopsSmokeHookList
		hooksAfterRaw := gitopsSmokeGetList(t, server, "/api/v1/hooks", &hooksAfter)
		gitopsSmokeAssertNoSecrets(t, "hooks after update", hooksAfterRaw, secrets...)
		if len(hooksAfter.Hooks) != 1 || hooksAfter.Hooks[0].Name != gitopsSmokeHookName || hooksAfter.Hooks[0].ManagedBy != own {
			t.Fatal("hook was lost during convergence")
		}
		if got, _ := hooksAfter.Hooks[0].Config["url"].(string); got != wantHookURL {
			t.Fatalf("hook url after SOPS convergence = %q, want %q", got, wantHookURL)
		}

		afterDisk := gitopsSmokeSnapshotDir(t, repoDir)
		if !reflect.DeepEqual(beforeDisk, afterDisk) {
			t.Fatal("removed repository disk directory or restic files changed")
		}
		if _, err := os.Stat(filepath.Join(repoDir, "config")); err != nil {
			t.Fatal("removed repository restic config disappeared from disk")
		}

		// Re-sending the same delivery id must deduplicate without another apply.
		auditsAfterValid := gitopsSmokeAudits(t, server, fmt.Sprintf("?resource_type=git_sync&resource_id=%s&limit=500", created.ID))
		dupRes := gitopsSmokeRawRequest(t, server, http.MethodPost, "/hooks/github/sync/"+created.ID, webhookBody, map[string]string{
			"Content-Type":        "application/json",
			"X-Hub-Signature-256": gitopsSmokeSignature(webhookSecret, webhookBody),
			"X-GitHub-Delivery":   deliveryID,
		})
		gitopsSmokeRequireStatus(t, dupRes, http.StatusOK)
		var dupResp gitopsSmokeWebhookResponse
		gitopsSmokeDecode(t, dupRes, &dupResp)
		if dupResp.Status != "deduplicated" || !dupResp.Deduplicated || dupResp.Apply != nil {
			t.Fatal("duplicate delivery was not deduplicated")
		}
		auditsAfterDup := gitopsSmokeAudits(t, server, fmt.Sprintf("?resource_type=git_sync&resource_id=%s&limit=500", created.ID))
		if len(auditsAfterDup) != len(auditsAfterValid) {
			t.Fatal("duplicate delivery triggered a new audit/apply")
		}

		// Audit endpoints record plan/apply/webhook actions with zero secrets.
		allAuditsRes := server.api(t, http.MethodGet, "/api/v1/audits?limit=500", nil)
		gitopsSmokeRequireStatus(t, allAuditsRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "global audits", allAuditsRes.Body, append(secrets, webhookSecret)...)
		var allAudits gitopsSmokeAuditList
		gitopsSmokeDecode(t, allAuditsRes, &allAudits)
		syncAuditsRes := server.api(t, http.MethodGet, "/api/v1/syncs/"+created.ID+"/audits?limit=500", nil)
		gitopsSmokeRequireStatus(t, syncAuditsRes, http.StatusOK)
		gitopsSmokeAssertNoSecrets(t, "sync audits", syncAuditsRes.Body, append(secrets, webhookSecret)...)
		var syncAudits gitopsSmokeAuditList
		gitopsSmokeDecode(t, syncAuditsRes, &syncAudits)
		actions := map[string]bool{}
		webhookAuditSeen := false
		for _, entry := range syncAudits.Audits {
			actions[entry.Action] = true
			if entry.Trigger == "webhook" && entry.Actor == "webhook:github" {
				webhookAuditSeen = true
			}
			for i, secret := range append(secrets, webhookSecret) {
				if secret == "" {
					continue
				}
				rawDetail, _ := json.Marshal(entry.Detail)
				if strings.Contains(string(rawDetail), secret) || strings.Contains(entry.ErrorMsg, secret) {
					t.Fatalf("sync audit %s leaked plaintext secret[%d]", entry.Action, i)
				}
			}
		}
		if !actions["sync.plan"] || !actions["sync.apply"] || !webhookAuditSeen {
			t.Fatal("sync audits are missing sync.plan/sync.apply/webhook attribution")
		}
		if len(allAudits.Audits) < len(syncAudits.Audits) {
			t.Fatal("global audit listing is missing sync audit records")
		}
		for i, secret := range append(secrets, webhookSecret) {
			if secret != "" && strings.Contains(server.logs.String(), secret) {
				t.Fatalf("server logs leaked plaintext secret[%d]", i)
			}
		}

		// Detach endpoints are retired (404/405).
		detachRes := server.api(t, http.MethodPost, "/api/v1/sources/"+sourceID+"/detach", nil)
		if detachRes.Status != http.StatusNotFound && detachRes.Status != http.StatusMethodNotAllowed {
			t.Fatalf("retired detach route status = %d, want 404/405", detachRes.Status)
		}

		// Deleting the sync cascades its owned DB rows without touching the
		// restic repository on disk or the UI-managed conflict source.
		deleteRes := server.api(t, http.MethodDelete, "/api/v1/syncs/"+created.ID, nil)
		gitopsSmokeRequireStatus(t, deleteRes, http.StatusNoContent)
		var reposFinal gitopsSmokeRepoList
		gitopsSmokeGetList(t, server, "/api/v1/repos", &reposFinal)
		if len(reposFinal.Repositories) != 0 {
			t.Fatal("sync delete cascade left owned repository behind")
		}
		var sourcesFinal gitopsSmokeSourceList
		gitopsSmokeGetList(t, server, "/api/v1/sources", &sourcesFinal)
		foundUISource := false
		for _, item := range sourcesFinal.Sources {
			if item.Name == gitopsSmokeConflictName && item.ManagedBy == "ui" {
				foundUISource = true
			}
			if item.Name == gitopsSmokeSourceName {
				t.Fatal("sync delete cascade left owned source behind")
			}
		}
		if !foundUISource {
			t.Fatal("sync delete cascade removed external UI source")
		}
		var backupsFinal gitopsSmokeBackupList
		gitopsSmokeGetList(t, server, "/api/v1/backups", &backupsFinal)
		if len(backupsFinal.Backups) != 0 {
			t.Fatal("sync delete cascade left owned backup behind")
		}
		var jobsFinal gitopsSmokeJobList
		gitopsSmokeGetList(t, server, "/api/v1/jobs", &jobsFinal)
		if len(jobsFinal.Jobs) != 0 {
			t.Fatal("sync delete cascade left owned job behind")
		}
		var hooksFinal gitopsSmokeHookList
		gitopsSmokeGetList(t, server, "/api/v1/hooks", &hooksFinal)
		if len(hooksFinal.Hooks) != 0 {
			t.Fatal("sync delete cascade left owned hook behind")
		}
		finalDisk := gitopsSmokeSnapshotDir(t, repoDir)
		if !reflect.DeepEqual(beforeDisk, finalDisk) {
			t.Fatal("sync delete cascade removed or changed restic data on disk")
		}

		if usedRealSOPS {
			t.Log("real sops + age decryption exercised inside drey-server")
		}
	})
}
