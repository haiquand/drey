package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

func issue96PostYAML(t *testing.T, env *testEnv, path, raw string) map[string]any {
	t.Helper()
	rec := env.request(http.MethodPost, path, map[string]any{"yaml": raw})
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("POST %s status = %d: %s", path, rec.Code, rec.Body.String())
	}
	var body map[string]any
	decodeBody(t, rec, &body)
	return body
}

func issue96GetEntityYAML(t *testing.T, env *testEnv, path string) string {
	t.Helper()
	rec := env.request(http.MethodGet, path, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d: %s", path, rec.Code, rec.Body.String())
	}
	var body yamlDocumentResponse
	decodeBody(t, rec, &body)
	return body.YAML
}

func issue96AssertFmtIdempotent(t *testing.T, raw string) {
	t.Helper()
	formatted, err := declarative.FormatYAML(raw)
	if err != nil {
		t.Fatalf("FormatYAML() error = %v\n%s", err, raw)
	}
	if string(formatted) != raw {
		t.Fatalf("YAML is not fmt-idempotent:\n--- got ---\n%s\n--- want ---\n%s", formatted, raw)
	}
}

func TestIssue96DeclarativeEntityYAMLRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo-one")

	// Repository: input includes a plaintext password; export must omit it.
	repoSpec := declarative.RepositorySpec{Name: "repo-one", Type: "local", Location: dir, Password: "repo-roundtrip-secret"}
	repoInput, err := declarative.FormatRepositoryYAML(&repoSpec)
	if err != nil {
		t.Fatalf("FormatRepositoryYAML() error = %v", err)
	}
	createdRepo := issue96PostYAML(t, env, "/api/v1/repos/yaml", string(repoInput))
	if createdRepo["password"] != maskedPassword {
		t.Fatalf("created repository response = %v", createdRepo)
	}
	repoID, _ := createdRepo["id"].(string)
	repoOut := issue96GetEntityYAML(t, env, "/api/v1/repos/"+repoID+"/yaml")
	if strings.Contains(repoOut, "repo-roundtrip-secret") || strings.Contains(repoOut, "password:") {
		t.Fatalf("repository YAML leaked the password:\n%s", repoOut)
	}
	repoSpec.Password = ""
	repoWant, _ := declarative.FormatRepositoryYAML(&repoSpec)
	if repoOut != string(repoWant) {
		t.Fatalf("repository YAML round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", repoOut, repoWant)
	}
	issue96AssertFmtIdempotent(t, repoOut)

	// Source: every field survives byte-for-byte.
	sourceSpec := declarative.SourceSpec{
		Name: "photos", Paths: []string{"/data/photos", "/data/videos"}, Excludes: []string{"*.tmp", "**/.DS_Store"},
	}
	sourceInput, err := declarative.FormatSourceYAML(&sourceSpec)
	if err != nil {
		t.Fatalf("FormatSourceYAML() error = %v", err)
	}
	createdSource := issue96PostYAML(t, env, "/api/v1/sources/yaml", string(sourceInput))
	sourceID, _ := createdSource["id"].(string)
	sourceOut := issue96GetEntityYAML(t, env, "/api/v1/sources/"+sourceID+"/yaml")
	if sourceOut != string(sourceInput) {
		t.Fatalf("source YAML round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", sourceOut, sourceInput)
	}
	issue96AssertFmtIdempotent(t, sourceOut)

	// Backup: every field including retention and on survives byte-for-byte.
	backupSpec := declarative.BackupSpec{
		Name: "photos-daily", RepoName: "repo-one", SourceName: "photos",
		Tags:      []string{"daily", "media"},
		Retention: declarative.RetentionSpec{KeepLast: 7, KeepDaily: 14, KeepWeekly: 8, KeepMonthly: 2},
		On:        &job.JobOn{Cron: "0 2 * * *", Timezone: "Asia/Shanghai", Overlap: "skip"},
	}
	backupInput, err := declarative.FormatBackupYAML(&backupSpec)
	if err != nil {
		t.Fatalf("FormatBackupYAML() error = %v", err)
	}
	createdBackup := issue96PostYAML(t, env, "/api/v1/backups/yaml", string(backupInput))
	backupID, _ := createdBackup["id"].(string)
	backupOut := issue96GetEntityYAML(t, env, "/api/v1/backups/"+backupID+"/yaml")
	if backupOut != string(backupInput) {
		t.Fatalf("backup YAML round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", backupOut, backupInput)
	}
	issue96AssertFmtIdempotent(t, backupOut)

	// Hook: input with secret; export omits the secret but keeps every other field.
	hookSpec := declarative.HookSpec{
		Name: "uptime-kuma", Enabled: true,
		HTTP: declarative.HookHTTPSpec{
			URL: "https://kuma.example.com/api/push/xxx", Method: "POST",
			Headers:      map[string]string{"Content-Type": "application/json", "X-Custom": "value"},
			BodyTemplate: `{"job":"{{job_name}}","status":"{{status}}"}`,
			SecretHeader: "Authorization", SecretPrefix: "Bearer ", Secret: "hook-roundtrip-secret",
		},
	}
	hookInput, err := declarative.FormatHookYAML(&hookSpec)
	if err != nil {
		t.Fatalf("FormatHookYAML() error = %v", err)
	}
	createdHook := issue96PostYAML(t, env, "/api/v1/hooks/yaml", string(hookInput))
	hookID, _ := createdHook["id"].(string)
	hookOut := issue96GetEntityYAML(t, env, "/api/v1/hooks/"+hookID+"/yaml")
	if strings.Contains(hookOut, "hook-roundtrip-secret") || strings.Contains(hookOut, "secret:") {
		t.Fatalf("hook YAML leaked the secret:\n%s", hookOut)
	}
	hookSpec.HTTP.Secret = ""
	hookWant, _ := declarative.FormatHookYAML(&hookSpec)
	if hookOut != string(hookWant) {
		t.Fatalf("hook YAML round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", hookOut, hookWant)
	}
	issue96AssertFmtIdempotent(t, hookOut)

	// Offline format endpoint accepts single-entity documents too.
	rec := env.request(http.MethodPost, "/api/v1/yaml/format", map[string]any{"yaml": sourceOut})
	if rec.Code != http.StatusOK {
		t.Fatalf("format endpoint status = %d: %s", rec.Code, rec.Body.String())
	}
	var formatted yamlDocumentResponse
	decodeBody(t, rec, &formatted)
	if formatted.YAML != sourceOut {
		t.Fatalf("format endpoint mismatch:\n%s", formatted.YAML)
	}

	// Secrets must be sealed in SQLite, never stored in plaintext responses.
	repo, err := env.store.GetRepository(ctx, repoID)
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	password, err := env.store.DecryptRepositoryPassword(repo)
	if err != nil || string(password) != "repo-roundtrip-secret" {
		t.Fatalf("DecryptRepositoryPassword() = %q, %v", password, err)
	}
	hookSecret, err := env.store.DecryptHookSecret(ctx, hookID)
	if err != nil || string(hookSecret) != "hook-roundtrip-secret" {
		t.Fatalf("DecryptHookSecret() = %q, %v", hookSecret, err)
	}
}

func TestIssue96DeclarativeYAMLUpdatePreservesSealedSecrets(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()

	repoSpec := declarative.RepositorySpec{Name: "sealed-repo", Type: "local", Location: filepath.Join(t.TempDir(), "sealed"), Password: "keep-repo-secret"}
	repoInput, _ := declarative.FormatRepositoryYAML(&repoSpec)
	createdRepo := issue96PostYAML(t, env, "/api/v1/repos/yaml", string(repoInput))
	repoID, _ := createdRepo["id"].(string)
	beforeRepo, err := env.store.GetRepository(ctx, repoID)
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	beforeCiphertext := beforeRepo.Password

	exportedRepo := issue96GetEntityYAML(t, env, "/api/v1/repos/"+repoID+"/yaml")
	rec := env.request(http.MethodPut, "/api/v1/repos/"+repoID+"/yaml", map[string]any{"yaml": exportedRepo})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT repository YAML status = %d: %s", rec.Code, rec.Body.String())
	}
	afterRepo, err := env.store.GetRepository(ctx, repoID)
	if err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if !bytes.Equal(afterRepo.Password, beforeCiphertext) {
		t.Fatal("re-applying exported repository YAML changed the sealed ciphertext")
	}
	password, err := env.store.DecryptRepositoryPassword(afterRepo)
	if err != nil || string(password) != "keep-repo-secret" {
		t.Fatalf("password after YAML re-apply = %q, %v", password, err)
	}

	hookSpec := declarative.HookSpec{
		Name: "sealed-hook", Enabled: true,
		HTTP: declarative.HookHTTPSpec{URL: "https://hooks.example.com/a", Method: "POST", SecretHeader: "Authorization", SecretPrefix: "Bearer ", Secret: "keep-hook-secret"},
	}
	hookInput, _ := declarative.FormatHookYAML(&hookSpec)
	createdHook := issue96PostYAML(t, env, "/api/v1/hooks/yaml", string(hookInput))
	hookID, _ := createdHook["id"].(string)
	exportedHook := issue96GetEntityYAML(t, env, "/api/v1/hooks/"+hookID+"/yaml")
	// Toggle a non-secret field while leaving the secret omitted.
	hookSpec.Enabled = false
	hookSpec.HTTP.Secret = ""
	updatedHookInput, _ := declarative.FormatHookYAML(&hookSpec)
	rec = env.request(http.MethodPut, "/api/v1/hooks/"+hookID+"/yaml", map[string]any{"yaml": string(updatedHookInput)})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT hook YAML status = %d: %s", rec.Code, rec.Body.String())
	}
	secret, err := env.store.DecryptHookSecret(ctx, hookID)
	if err != nil || string(secret) != "keep-hook-secret" {
		t.Fatalf("hook secret after YAML re-apply = %q, %v", secret, err)
	}
	if strings.Contains(exportedHook, "keep-hook-secret") || strings.Contains(rec.Body.String(), "keep-hook-secret") {
		t.Fatal("hook secret leaked through YAML API")
	}

	// Bundle apply with omitted password/secret must preserve sealed ciphertext too.
	hookOnlyBundle := fmt.Sprintf(`version: 1
repositories:
  - name: sealed-repo
    type: local
    location: %s
hooks:
  - name: sealed-hook
    http:
      url: https://hooks.example.com/a
`, repoSpec.Location)
	rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": hookOnlyBundle})
	if rec.Code != http.StatusOK {
		t.Fatalf("bundle apply omitted secrets status = %d: %s", rec.Code, rec.Body.String())
	}
	afterBundleRepo, err := env.store.GetRepository(ctx, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBundleRepo.Password, beforeCiphertext) {
		t.Fatal("bundle apply with omitted repository password changed the sealed ciphertext")
	}
	bundleHookSecret, err := env.store.DecryptHookSecret(ctx, hookID)
	if err != nil || string(bundleHookSecret) != "keep-hook-secret" {
		t.Fatalf("bundle apply with omitted hook secret changed stored secret: %q, %v", bundleHookSecret, err)
	}

	// Reserved secret URIs fail cleanly and env:// only allows DREY_SECRET_*.
	for i, tc := range []struct {
		rawSecret string
		wantText  string
	}{
		{"sops://repo-key", "M5"},
		{"file:///run/secrets/repo", "M5"},
		{"env://DREY_REPO_PASSWORD", "DREY_SECRET_"},
		{"env://DREY_ENCRYPTION_KEY", "DREY_SECRET_"},
	} {
		rawSecret := tc.rawSecret
		name := fmt.Sprintf("reserved-%d", i)
		doc := fmt.Sprintf("version: 1\nname: %s\ntype: local\nlocation: %s\npassword: %q\n", name, filepath.Join(t.TempDir(), name), rawSecret)
		rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": doc})
		if rec.Code < 400 {
			t.Fatalf("reserved secret %q unexpectedly accepted: %d %s", rawSecret, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, tc.wantText) {
			t.Fatalf("secret %q error lacks %q: %s", rawSecret, tc.wantText, body)
		}
		if strings.Contains(body, "repo-key") || strings.Contains(body, "DREY_REPO_PASSWORD") || strings.Contains(body, "DREY_ENCRYPTION_KEY") || strings.Contains(body, "/run/secrets/repo") {
			t.Fatalf("secret error leaked raw value: %s", body)
		}
		if _, err := env.store.GetRepositoryByName(ctx, name); err == nil {
			t.Fatalf("reserved secret created repository %q", name)
		}
	}
}

func TestIssue96RepositoryDeclarativeSmartOnboardingBranches(t *testing.T) {
	t.Parallel()
	t.Run("missing path init", func(t *testing.T) {
		env := newTestEnv(t)
		location := filepath.Join(t.TempDir(), "missing", "repo")
		spec := declarative.RepositorySpec{Name: "missing-repo", Type: "local", Location: location, Password: "init-secret"}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		created := issue96PostYAML(t, env, "/api/v1/repos/yaml", string(doc))
		if created["origin"] != "init" {
			t.Fatalf("origin = %v, want init", created["origin"])
		}
		initCalls, verifyCalls, _, _ := env.restic.counts()
		if initCalls != 1 || verifyCalls != 0 {
			t.Fatalf("init/verify calls = %d/%d, want 1/0", initCalls, verifyCalls)
		}
	})

	t.Run("empty directory init", func(t *testing.T) {
		env := newTestEnv(t)
		location := filepath.Join(t.TempDir(), "empty-repo")
		if err := os.MkdirAll(location, 0o755); err != nil {
			t.Fatal(err)
		}
		spec := declarative.RepositorySpec{Name: "empty-repo", Type: "local", Location: location, Password: "init-secret"}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		created := issue96PostYAML(t, env, "/api/v1/repos/yaml", string(doc))
		if created["origin"] != "init" {
			t.Fatalf("origin = %v, want init", created["origin"])
		}
		initCalls, _, _, _ := env.restic.counts()
		if initCalls != 1 {
			t.Fatalf("init calls = %d, want 1", initCalls)
		}
	})

	t.Run("existing restic repository attach idempotently", func(t *testing.T) {
		env := newTestEnv(t)
		location := filepath.Join(t.TempDir(), "existing-repo")
		if err := os.MkdirAll(location, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(location, "config"), []byte(`{"version":2}`), 0o600); err != nil {
			t.Fatal(err)
		}
		spec := declarative.RepositorySpec{Name: "existing-repo", Type: "local", Location: location, Password: "existing-secret"}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		created := issue96PostYAML(t, env, "/api/v1/repos/yaml", string(doc))
		if created["origin"] != "attach" {
			t.Fatalf("origin = %v, want attach", created["origin"])
		}
		initCalls, verifyCalls, _, _ := env.restic.counts()
		if initCalls != 0 || verifyCalls != 1 {
			t.Fatalf("init/verify calls = %d/%d, want 0/1", initCalls, verifyCalls)
		}
		// Re-applying the same declarative document is idempotent and never re-inits.
		issue96PostYAML(t, env, "/api/v1/repos/yaml", string(doc))
		initCalls, verifyCalls, _, _ = env.restic.counts()
		if initCalls != 0 || verifyCalls != 2 {
			t.Fatalf("second apply init/verify calls = %d/%d, want 0/2", initCalls, verifyCalls)
		}
		repos, err := env.store.ListRepositories(context.Background())
		if err != nil || len(repos) != 1 {
			t.Fatalf("repositories = %+v, %v", repos, err)
		}
	})

	t.Run("existing restic repository wrong password rejected", func(t *testing.T) {
		env := newTestEnv(t)
		location := filepath.Join(t.TempDir(), "wrong-pw-repo")
		if err := os.MkdirAll(location, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(location, "config"), []byte(`{"version":2}`), 0o600); err != nil {
			t.Fatal(err)
		}
		const wrongPassword = "wrong-password-value"
		env.restic.verifyErr = fmt.Errorf("restic snapshots exited with status 12: Fatal: wrong password %s", wrongPassword)
		spec := declarative.RepositorySpec{Name: "wrong-pw-repo", Type: "local", Location: location, Password: wrongPassword}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(doc)})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), wrongPassword) || !strings.Contains(rec.Body.String(), maskedPassword) {
			t.Fatalf("error did not redact password: %s", rec.Body.String())
		}
		initCalls, verifyCalls, _, _ := env.restic.counts()
		if initCalls != 0 || verifyCalls != 1 {
			t.Fatalf("init/verify calls = %d/%d, want 0/1", initCalls, verifyCalls)
		}
		if _, err := env.store.GetRepositoryByName(context.Background(), "wrong-pw-repo"); err == nil {
			t.Fatal("wrong-password repository was persisted")
		}
	})

	t.Run("non-empty non-repo directory blocked by default", func(t *testing.T) {
		env := newTestEnv(t)
		location := filepath.Join(t.TempDir(), "non-empty")
		if err := os.MkdirAll(location, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(location, "notes.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		spec := declarative.RepositorySpec{Name: "non-empty", Type: "local", Location: location, Password: "p"}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(doc), "confirm_repo_name": "non-empty"})
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization") {
			t.Fatalf("error missing clear warning: %s", rec.Body.String())
		}
		initCalls, _, _, _ := env.restic.counts()
		if initCalls != 0 {
			t.Fatalf("init calls = %d, want 0", initCalls)
		}
		if _, err := env.store.GetRepositoryByName(context.Background(), "non-empty"); err == nil {
			t.Fatal("blocked repository was persisted")
		}
	})

	t.Run("non-empty directory with flag requires confirmation", func(t *testing.T) {
		env := newTestEnv(t, func(cfg *Config) { cfg.AllowInitNonemptyDir = true })
		location := filepath.Join(t.TempDir(), "confirmed")
		if err := os.MkdirAll(location, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(location, "notes.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		spec := declarative.RepositorySpec{Name: "confirmed", Type: "local", Location: location, Password: "p"}
		doc, _ := declarative.FormatRepositoryYAML(&spec)
		bundleBytes, err := declarative.FormatBundleYAML(&declarative.Bundle{Version: 1, Repositories: []declarative.RepositorySpec{spec}})
		if err != nil {
			t.Fatalf("FormatBundleYAML() error = %v", err)
		}
		bundle := string(bundleBytes)

		rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": bundle})
		if rec.Code != http.StatusOK {
			t.Fatalf("plan status = %d: %s", rec.Code, rec.Body.String())
		}
		var plan yamlPlanResponse
		decodeBody(t, rec, &plan)
		if !plan.RequiresConfirmation || len(plan.RequiresConfirmationRepos) != 1 || plan.RequiresConfirmationRepos[0] != "confirmed" {
			t.Fatalf("plan = %+v, want requires confirmation for confirmed", plan)
		}
		if len(plan.Warnings) != 1 || !plan.Warnings[0].RequiresConfirmation ||
			!strings.Contains(plan.Warnings[0].Message, "non-empty directory is not a restic repository") {
			t.Fatalf("plan warnings = %+v", plan.Warnings)
		}
		if initCalls, verifyCalls, _, _ := env.restic.counts(); initCalls != 0 || verifyCalls != 0 {
			t.Fatalf("plan mutated/ran restic: init/verify = %d/%d", initCalls, verifyCalls)
		}

		rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundle})
		if rec.Code != http.StatusConflict {
			t.Fatalf("unconfirmed apply status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "confirm_repo_name") {
			t.Fatalf("unconfirmed apply error lacks confirmation guidance: %s", rec.Body.String())
		}
		if initCalls, _, _, _ := env.restic.counts(); initCalls != 0 {
			t.Fatalf("unconfirmed apply ran init %d times", initCalls)
		}
		if _, err := env.store.GetRepositoryByName(context.Background(), "confirmed"); err == nil {
			t.Fatal("unconfirmed apply persisted repository")
		}

		// Entity POST supports confirm_repo_name singular.
		rec = env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(doc), "confirm_repo_name": "confirmed"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("confirmed entity import status = %d: %s", rec.Code, rec.Body.String())
		}
		initCalls, _, _, _ := env.restic.counts()
		if initCalls != 1 {
			t.Fatalf("confirmed init calls = %d, want 1", initCalls)
		}
		repo, err := env.store.GetRepositoryByName(context.Background(), "confirmed")
		if err != nil || repo.Origin != store.RepoOriginInit {
			t.Fatalf("confirmed repo = %+v, %v", repo, err)
		}
	})
}

func TestIssue96DeclarativeMultifileBundlePlanApplyAndRoundTrip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	newRepoDir := filepath.Join(root, "new-repo")
	if err := os.MkdirAll(newRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existingRepoDir := filepath.Join(root, "existing-repo")
	if err := os.MkdirAll(existingRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingRepoDir, "config"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}

	files := []map[string]any{
		{"path": "shared/repos.yaml", "content": `version: 1
repositories:
  - name: local-new
    type: local
    location: ` + newRepoDir + `
    password: "new-repo-secret"
  - name: local-existing
    type: local
    location: ` + existingRepoDir + `
    password: "existing-repo-secret"
`},
		{"path": "photos/sources.yaml", "content": `version: 1
sources:
  - name: photos
    paths:
      - /data/photos
    excludes:
      - "*.tmp"
`},
		{"path": "photos/hooks.yaml", "content": `version: 1
hooks:
  - name: notify
    http:
      url: https://hooks.example.com/notify
      secret: "bundle-hook-secret"
`},
		{"path": "photos/backups.yaml", "content": `version: 1
backups:
  - name: photos-daily
    repo_name: local-new
    source_name: photos
    tags: [daily, media]
    retention:
      keep_last: 7
      keep_daily: 14
    on:
      cron: "0 2 * * *"
      timezone: UTC
      overlap: skip
`},
		{"path": "photos/jobs.yaml", "content": `version: 1
jobs:
  - name: nightly-photos
    on:
      cron: "0 3 * * *"
      timezone: UTC
      overlap: skip
    hooks:
      on_success: [notify]
    steps:
      - id: run_backup
        uses: backup
        with:
          backup_name: photos-daily
      - id: verify_repo
        uses: check
        with:
          repo_name: local-new
`},
	}

	// Plan is read-only: diff only, no DB rows and no init.
	rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"files": files})
	if rec.Code != http.StatusOK {
		t.Fatalf("plan status = %d: %s", rec.Code, rec.Body.String())
	}
	var plan yamlPlanResponse
	decodeBody(t, rec, &plan)
	if len(plan.Creates) != 6 || len(plan.Updates) != 0 {
		t.Fatalf("plan creates/updates = %+v/%+v, want 6/0", plan.Creates, plan.Updates)
	}
	if initCalls, _, _, _ := env.restic.counts(); initCalls != 0 {
		t.Fatalf("plan ran init %d times", initCalls)
	}
	if repos, _ := env.store.ListRepositories(ctx); len(repos) != 0 {
		t.Fatalf("plan persisted repositories: %+v", repos)
	}

	// Apply in strict topological order creates all entities.
	rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"files": files})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status = %d: %s", rec.Code, rec.Body.String())
	}
	var applied yamlApplyResponse
	decodeBody(t, rec, &applied)
	if len(applied.Created) != 6 || len(applied.Updated) != 0 {
		t.Fatalf("apply created/updated = %+v/%+v", applied.Created, applied.Updated)
	}
	initCalls, verifyCalls, _, _ := env.restic.counts()
	if initCalls != 1 || verifyCalls < 1 {
		t.Fatalf("apply init/verify calls = %d/%d, want at least 1/1", initCalls, verifyCalls)
	}
	newRepo, err := env.store.GetRepositoryByName(ctx, "local-new")
	if err != nil || newRepo.Origin != store.RepoOriginInit {
		t.Fatalf("local-new = %+v, %v", newRepo, err)
	}
	existingRepo, err := env.store.GetRepositoryByName(ctx, "local-existing")
	if err != nil || existingRepo.Origin != store.RepoOriginAttach {
		t.Fatalf("local-existing = %+v, %v", existingRepo, err)
	}

	// Entity exports never expose secrets and are fmt-idempotent.
	repoYAML := issue96GetEntityYAML(t, env, "/api/v1/repos/"+newRepo.ID+"/yaml")
	if strings.Contains(repoYAML, "new-repo-secret") || strings.Contains(repoYAML, "password:") {
		t.Fatalf("repository export leaked secret:\n%s", repoYAML)
	}
	issue96AssertFmtIdempotent(t, repoYAML)
	source, err := env.store.GetSourceByName(ctx, "photos")
	if err != nil {
		t.Fatalf("GetSourceByName() error = %v", err)
	}
	sourceYAML := issue96GetEntityYAML(t, env, "/api/v1/sources/"+source.ID+"/yaml")
	sourceWant, _ := declarative.FormatSourceYAML(&declarative.SourceSpec{Name: "photos", Paths: []string{"/data/photos"}, Excludes: []string{"*.tmp"}})
	if sourceYAML != string(sourceWant) {
		t.Fatalf("source YAML mismatch:\n%s\nwant:\n%s", sourceYAML, sourceWant)
	}
	issue96AssertFmtIdempotent(t, sourceYAML)
	hook, err := env.store.GetHookByName(ctx, "notify")
	if err != nil {
		t.Fatalf("GetHookByName() error = %v", err)
	}
	hookYAML := issue96GetEntityYAML(t, env, "/api/v1/hooks/"+hook.ID+"/yaml")
	if strings.Contains(hookYAML, "bundle-hook-secret") || strings.Contains(hookYAML, "secret:") {
		t.Fatalf("hook export leaked secret:\n%s", hookYAML)
	}
	issue96AssertFmtIdempotent(t, hookYAML)
	hookSecret, err := env.store.DecryptHookSecret(ctx, hook.ID)
	if err != nil || string(hookSecret) != "bundle-hook-secret" {
		t.Fatalf("hook secret = %q, %v", hookSecret, err)
	}
	backup, err := env.store.GetBackupByName(ctx, "photos-daily")
	if err != nil {
		t.Fatalf("GetBackupByName() error = %v", err)
	}
	backupYAML := issue96GetEntityYAML(t, env, "/api/v1/backups/"+backup.ID+"/yaml")
	backupWant, _ := declarative.FormatBackupYAML(&declarative.BackupSpec{
		Name: "photos-daily", RepoName: "local-new", SourceName: "photos",
		Tags:      []string{"daily", "media"},
		Retention: declarative.RetentionSpec{KeepLast: 7, KeepDaily: 14},
		On:        &job.JobOn{Cron: "0 2 * * *", Timezone: "UTC", Overlap: "skip"},
	})
	if backupYAML != string(backupWant) {
		t.Fatalf("backup YAML mismatch:\n--- got ---\n%s\n--- want ---\n%s", backupYAML, backupWant)
	}
	issue96AssertFmtIdempotent(t, backupYAML)
	proc, err := env.store.GetJobByName(ctx, "nightly-photos")
	if err != nil {
		t.Fatalf("GetJobByName() error = %v", err)
	}
	rec = env.request(http.MethodGet, "/api/v1/jobs/"+proc.ID+"/yaml", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET job yaml status = %d: %s", rec.Code, rec.Body.String())
	}
	var jobYAML yamlDocumentResponse
	decodeBody(t, rec, &jobYAML)
	issue96AssertFmtIdempotent(t, jobYAML.YAML)
	if !strings.Contains(jobYAML.YAML, "backup_name: photos-daily") || !strings.Contains(jobYAML.YAML, "on_success: [notify]") {
		t.Fatalf("job YAML missing resolved references:\n%s", jobYAML.YAML)
	}

	// Simulate the initialized repository now having a restic config, then
	// re-apply: existing repositories attach idempotently with no new init.
	if err := os.WriteFile(filepath.Join(newRepoDir, "config"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"files": files})
	if rec.Code != http.StatusOK {
		t.Fatalf("second plan status = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &plan)
	if len(plan.Creates) != 0 || len(plan.Updates) != 6 {
		t.Fatalf("second plan creates/updates = %d/%d, want 0/6", len(plan.Creates), len(plan.Updates))
	}
	rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"files": files})
	if rec.Code != http.StatusOK {
		t.Fatalf("second apply status = %d: %s", rec.Code, rec.Body.String())
	}
	initCallsAfter, _, _, _ := env.restic.counts()
	if initCallsAfter != initCalls {
		t.Fatalf("second apply re-ran init: before=%d after=%d", initCalls, initCallsAfter)
	}
	// Preserved sealed repository password and hook secret.
	reloadedRepo, err := env.store.GetRepositoryByName(ctx, "local-new")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := env.store.DecryptRepositoryPassword(reloadedRepo)
	if err != nil || string(pw) != "new-repo-secret" {
		t.Fatalf("preserved repo password = %q, %v", pw, err)
	}
	reloadedHook, err := env.store.GetHookByName(ctx, "notify")
	if err != nil {
		t.Fatal(err)
	}
	hs, err := env.store.DecryptHookSecret(ctx, reloadedHook.ID)
	if err != nil || string(hs) != "bundle-hook-secret" {
		t.Fatalf("preserved hook secret = %q, %v", hs, err)
	}
}

func TestIssue96DeclarativeSecretsNotLeakedInErrorsOrLogs(t *testing.T) {
	t.Parallel()
	const secret = "never-leak-this-password"
	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	env := newTestEnv(t, func(cfg *Config) { cfg.Logger = logger })
	location := filepath.Join(t.TempDir(), "existing")
	if err := os.MkdirAll(location, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(location, "config"), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env.restic.verifyErr = errors.New("restic snapshots exited with status 12: Fatal: wrong password " + secret)
	spec := declarative.RepositorySpec{Name: "log-repo", Type: "local", Location: location, Password: secret}
	doc, _ := declarative.FormatRepositoryYAML(&spec)
	rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(doc)})
	if rec.Code < 400 {
		t.Fatalf("status = %d, want error", rec.Code)
	}
	for name, text := range map[string]string{"response": rec.Body.String(), "logs": logs.String()} {
		if strings.Contains(text, secret) {
			t.Fatalf("%s leaked repository password: %s", name, text)
		}
	}
	// Ensure JSON responses do not echo password values in validation errors.
	rec = env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{
		"yaml": "version: 1\nname: bad\nlocation: /tmp/bad\ntype: local\npassword: " + secret + "\nunknown: true\n",
	})
	if rec.Code < 400 {
		t.Fatalf("unknown field status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("validation response leaked password: %s", rec.Body.String())
	}
}

func TestIssue96StateExposesAllowInitNonemptyDir(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.AllowInitNonemptyDir {
		t.Fatal("allow_init_nonempty_dir default = true, want false")
	}
	env2 := newTestEnv(t, func(cfg *Config) { cfg.AllowInitNonemptyDir = true })
	rec = env2.request(http.MethodGet, "/api/v1/state", nil)
	decodeBody(t, rec, &body)
	if !body.AllowInitNonemptyDir {
		t.Fatal("allow_init_nonempty_dir = false, want true")
	}
}

func TestIssue96RepositoryTypeDriftRejected(t *testing.T) {
	t.Parallel()
	directions := []struct {
		name        string
		original    store.RepoType
		other       store.RepoType
		originalLoc string
		otherLoc    string
	}{
		{
			name:        "local to rest",
			original:    store.RepoTypeLocal,
			other:       store.RepoTypeREST,
			originalLoc: filepath.Join(t.TempDir(), "original-local"),
			otherLoc:    "rest:https://example.test/type-drift",
		},
		{
			name:        "rest to local",
			original:    store.RepoTypeREST,
			other:       store.RepoTypeLocal,
			originalLoc: "rest:https://example.test/original-rest",
			otherLoc:    filepath.Join(t.TempDir(), "other-local"),
		},
	}
	for _, tc := range directions {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			ctx := context.Background()
			existing, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
				Name:     "type-drift",
				Type:     tc.original,
				Location: tc.originalLoc,
				Origin:   store.RepoOriginAttach,
				Password: []byte("original-password"),
			})
			if err != nil {
				t.Fatalf("CreateRepository() error = %v", err)
			}
			beforeCiphertext := append([]byte(nil), existing.Password...)

			driftSpec := declarative.RepositorySpec{
				Name:     "type-drift",
				Type:     string(tc.other),
				Location: tc.otherLoc,
				Password: "new-password",
			}
			driftDoc, err := declarative.FormatRepositoryYAML(&driftSpec)
			if err != nil {
				t.Fatalf("FormatRepositoryYAML() error = %v", err)
			}

			assertNoSideEffects := func(t *testing.T, label string) {
				t.Helper()
				initCalls, verifyCalls, snapshotCalls, backupCalls := env.restic.counts()
				if initCalls != 0 || verifyCalls != 0 || snapshotCalls != 0 || backupCalls != 0 {
					t.Fatalf("%s restic calls = init %d verify %d snapshots %d backup %d, want all zero",
						label, initCalls, verifyCalls, snapshotCalls, backupCalls)
				}
				repos, err := env.store.ListRepositories(ctx)
				if err != nil {
					t.Fatalf("ListRepositories() error = %v", err)
				}
				if len(repos) != 1 {
					t.Fatalf("%s repository count = %d, want 1", label, len(repos))
				}
				got := repos[0]
				if got.ID != existing.ID || got.Type != tc.original || got.Location != tc.originalLoc ||
					!bytes.Equal(got.Password, beforeCiphertext) {
					t.Fatalf("%s mutated existing repository: %+v", label, got)
				}
				if _, err := env.store.GetSourceByName(ctx, "should-not-exist"); err == nil {
					t.Fatalf("%s created source in bundle", label)
				}
			}

			rec := env.request(http.MethodPost, "/api/v1/repos/yaml", map[string]any{"yaml": string(driftDoc)})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("entity POST type drift status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "repository type cannot be changed") {
				t.Fatalf("entity POST type drift error = %s", rec.Body.String())
			}
			assertNoSideEffects(t, "entity POST")

			bundle, err := declarative.FormatBundleYAML(&declarative.Bundle{
				Version:      1,
				Repositories: []declarative.RepositorySpec{driftSpec},
				Sources:      []declarative.SourceSpec{{Name: "should-not-exist", Paths: []string{"/data/should-not-exist"}}},
			})
			if err != nil {
				t.Fatalf("FormatBundleYAML() error = %v", err)
			}

			rec = env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": string(bundle)})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("plan type drift status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "repository type cannot be changed") {
				t.Fatalf("plan type drift error = %s", rec.Body.String())
			}
			assertNoSideEffects(t, "plan")

			rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": string(bundle)})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("apply type drift status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "repository type cannot be changed") {
				t.Fatalf("apply type drift error = %s", rec.Body.String())
			}
			assertNoSideEffects(t, "apply")
		})
	}
}

func TestIssue96BundlePreflightRejectsDanglingExplicitIDs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		jobYAML   string
		wantError string
	}{
		{
			name: "dangling backup_id",
			jobYAML: `  - name: dangling-backup-job
    steps:
      - id: run
        uses: backup
        with:
          backup_id: missing-backup-id
`,
			wantError: "unknown backup_id",
		},
		{
			name: "dangling repo_id",
			jobYAML: `  - name: dangling-repo-job
    steps:
      - id: verify
        uses: check
        with:
          repo_id: missing-repo-id
`,
			wantError: "unknown repo_id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			ctx := context.Background()
			location := filepath.Join(t.TempDir(), "should-not-create")
			bundle := fmt.Sprintf(`version: 1
repositories:
  - name: should-not-create
    type: local
    location: %s
    password: "should-not-create-password"
sources:
  - name: should-not-create-source
    paths:
      - /data/should-not-create
jobs:
%s`, location, tc.jobYAML)

			assertNoMutation := func(t *testing.T, label string) {
				t.Helper()
				initCalls, verifyCalls, snapshotCalls, backupCalls := env.restic.counts()
				if initCalls != 0 || verifyCalls != 0 || snapshotCalls != 0 || backupCalls != 0 {
					t.Fatalf("%s restic calls = init %d verify %d snapshots %d backup %d, want all zero",
						label, initCalls, verifyCalls, snapshotCalls, backupCalls)
				}
				if repos, err := env.store.ListRepositories(ctx); err != nil || len(repos) != 0 {
					t.Fatalf("%s repositories = %+v, %v, want none", label, repos, err)
				}
				if _, err := env.store.GetSourceByName(ctx, "should-not-create-source"); err == nil {
					t.Fatalf("%s created source", label)
				}
				if jobs, err := env.store.ListJobs(ctx); err != nil || len(jobs) != 0 {
					t.Fatalf("%s jobs = %+v, %v, want none", label, jobs, err)
				}
			}

			rec := env.request(http.MethodPost, "/api/v1/yaml/plan", map[string]any{"yaml": bundle})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("plan status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantError) {
				t.Fatalf("plan error = %s, want %q", rec.Body.String(), tc.wantError)
			}
			assertNoMutation(t, "plan")

			rec = env.request(http.MethodPost, "/api/v1/yaml/apply", map[string]any{"yaml": bundle})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("apply status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantError) {
				t.Fatalf("apply error = %s, want %q", rec.Body.String(), tc.wantError)
			}
			assertNoMutation(t, "apply")
		})
	}
}
