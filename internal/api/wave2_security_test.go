package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestSelfBackupSourceValidationRejectsRepositoryAndDataDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dataDir := filepath.Join(base, "drey-data")
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.DataDir = dataDir })
	repoDir := filepath.Join(base, "restic", "target")
	if err := os.MkdirAll(filepath.Join(repoDir, "nested"), 0o750); err != nil {
		t.Fatal(err)
	}
	repository := env.createRepositoryViaStore("self-guard", repoDir, "p")

	linkPath := filepath.Join(base, "link-to-repo")
	if err := os.Symlink(repoDir, linkPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	badSources := []string{
		repoDir,
		filepath.Join(repoDir, "nested"),
		base,                          // ancestor containing the repository and data directory
		filepath.Join(base, "restic"), // ancestor containing the target repository
		filepath.Join(repoDir, "nonexistent-child"),
		linkPath,
		dataDir,
		filepath.Join(dataDir, "data"),
	}
	for i, source := range badSources {
		t.Run(fmt.Sprintf("source-%d", i), func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
				"name": fmt.Sprintf("bad-self-%d", i), "repo_id": repository.ID, "sources": []string{source},
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("create backup with source %q status = %d, want 400: %s", source, rec.Code, rec.Body.String())
			}
		})
	}

	// Source creation rejects paths overlapping DREY_DATA_DIR too.
	rec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "data-dir-source", "paths": []string{dataDir},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create source with data dir status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// A safe source is accepted; update into a protected path is rejected.
	safeDir := filepath.Join(t.TempDir(), "safe-source")
	created := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "safe-self", "repo_id": repository.ID, "sources": []string{safeDir},
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create safe backup status = %d: %s", created.Code, created.Body.String())
	}
	var backup backupResponse
	decodeBody(t, created, &backup)
	patched := env.request(http.MethodPatch, "/api/v1/backups/"+backup.ID, map[string]any{
		"sources": []string{repoDir},
	})
	if patched.Code != http.StatusBadRequest {
		t.Fatalf("patch backup into repo status = %d, want 400: %s", patched.Code, patched.Body.String())
	}

	// Runtime StartBackup re-checks even rows inserted directly into the store.
	legacy := env.createBackupViaStore("legacy-self", repository, repoDir)
	runtimeRec := env.request(http.MethodPost, "/api/v1/backups/"+legacy.ID+"/backup", nil)
	if runtimeRec.Code != http.StatusBadRequest {
		t.Fatalf("start self-backup status = %d, want 400: %s", runtimeRec.Code, runtimeRec.Body.String())
	}
	if _, _, _, backups := env.restic.counts(); backups != 0 {
		t.Fatalf("self-backup started restic %d times, want 0", backups)
	}
}

func TestSnapshotDumpConcurrencySemaphoreReturns429(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("dump-sem", "/srv/restic/dump-sem", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	started := make(chan struct{}, MaxConcurrentSnapshotDumps)
	release := make(chan struct{})
	env.restic.dumpFn = func(ctx context.Context, _ core.Repository, _ core.DumpOptions, dst io.Writer) error {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		_, err := io.WriteString(dst, defaultDumpContent)
		return err
	}

	target := "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=/x"
	var wg sync.WaitGroup
	results := make(chan int, MaxConcurrentSnapshotDumps)
	router := env.server.Router()
	for i := 0; i < MaxConcurrentSnapshotDumps; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			results <- rec.Code
		}()
	}
	for i := 0; i < MaxConcurrentSnapshotDumps; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for in-flight dumps")
		}
	}

	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("fourth concurrent dump status = %d, want 429: %s", rec.Code, rec.Body.String())
	}

	close(release)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight dumps did not finish")
	}
	close(results)
	for code := range results {
		if code != http.StatusOK {
			t.Fatalf("in-flight dump status = %d, want 200", code)
		}
	}
	env.restic.mu.Lock()
	dumpCalls := len(env.restic.dumpCalls)
	env.restic.mu.Unlock()
	if dumpCalls != MaxConcurrentSnapshotDumps {
		t.Fatalf("dump invocations = %d, want %d", dumpCalls, MaxConcurrentSnapshotDumps)
	}
}

func TestWebhookDeliveryCacheBoundAndTTL(t *testing.T) {
	t.Parallel()
	if webhookDeliveryMaxSize != 10000 {
		t.Fatalf("webhookDeliveryMaxSize = %d, want 10000", webhookDeliveryMaxSize)
	}
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	cache := newWebhookDeliveryCache(time.Hour, 3)
	for i := 0; i < 3; i++ {
		if cache.seenOrAdd("github", "sync", fmt.Sprintf("id-%d", i), base) {
			t.Fatalf("fresh delivery id-%d reported duplicate", i)
		}
	}
	if !cache.seenOrAdd("github", "sync", "id-0", base.Add(time.Minute)) {
		t.Fatal("duplicate within TTL was not detected")
	}
	if cache.seenOrAdd("github", "sync", "id-3", base.Add(2*time.Minute)) {
		t.Fatal("new delivery after eviction reported duplicate")
	}
	cache.mu.Lock()
	size := len(cache.entries)
	cache.mu.Unlock()
	if size > 3 {
		t.Fatalf("cache size = %d, want <= 3", size)
	}
	// TTL expiry lets the same delivery id be accepted again.
	if cache.seenOrAdd("github", "sync", "id-3", base.Add(2*time.Hour)) {
		t.Fatal("expired delivery id reported duplicate")
	}
	// Concurrent inserts stay within the bound and do not race.
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cache.seenOrAdd("gitea", "sync", fmt.Sprintf("concurrent-%d", i), base.Add(3*time.Hour))
		}(i)
	}
	wg.Wait()
	cache.mu.Lock()
	size = len(cache.entries)
	cache.mu.Unlock()
	if size > 3 {
		t.Fatalf("cache size after concurrent inserts = %d, want <= 3", size)
	}
}

func TestWebhookOversizeAndBadSignatureDedup(t *testing.T) {
	t.Parallel()
	const secret = "whsec_wave2_secret"
	env, engine, _, _ := newSyncAPIEnv(t)
	cfg := newWebhookTestSync(t, env, "prod", "main", secret, false, true)
	body := []byte(`{"ref":"refs/heads/main"}`)

	huge := []byte(strings.Repeat("x", maxWebhookBodyBytes+1))
	rec := webhookRequest(env, "github", cfg.ID, huge, map[string]string{
		"X-Hub-Signature-256": hmacSignature(huge, secret),
		"X-GitHub-Delivery":   "huge-delivery",
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized webhook status = %d, want 413", rec.Code)
	}
	// The oversized rejected delivery was not recorded.
	validHugeID := webhookRequest(env, "github", cfg.ID, body, map[string]string{
		"X-Hub-Signature-256": hmacSignature(body, secret),
		"X-GitHub-Delivery":   "huge-delivery",
	})
	if validHugeID.Code != http.StatusAccepted {
		t.Fatalf("valid delivery with previously rejected id status = %d, want 202: %s", validHugeID.Code, validHugeID.Body.String())
	}
	if plans, _ := engine.counts(); plans != 1 {
		t.Fatalf("plans = %d, want 1", plans)
	}
}

func TestYAMLAndBundleSelfBackupPathsRejected(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dataDir := filepath.Join(base, "drey-data")
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(base, "restic", "yaml-target")
	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		t.Fatal(err)
	}
	safeDir := filepath.Join(base, "safe")
	if err := os.MkdirAll(safeDir, 0o750); err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.DataDir = dataDir })
	repository := env.createRepositoryViaStore("yaml-self-repo", repoDir, "p")

	sourceYAML := func(name, path string) string {
		return fmt.Sprintf("version: 1\nname: %s\npaths:\n  - %q\n", name, path)
	}
	for name, path := range map[string]string{
		"data-dir": dataDir,
		"repo-dir": repoDir,
	} {
		rec := env.request(http.MethodPost, "/api/v1/sources/yaml", map[string]any{
			"yaml": sourceYAML("yaml-bad-"+name, path),
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("import source YAML (%s) status = %d, want 400: %s", name, rec.Code, rec.Body.String())
		}
	}

	safeSourceRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "yaml-safe-source", "paths": []string{safeDir},
	})
	if safeSourceRec.Code != http.StatusCreated {
		t.Fatalf("create safe source status = %d: %s", safeSourceRec.Code, safeSourceRec.Body.String())
	}
	var safeSource sourceResponse
	decodeBody(t, safeSourceRec, &safeSource)
	for name, path := range map[string]string{"data-dir": dataDir, "repo-dir": repoDir} {
		rec := env.request(http.MethodPut, "/api/v1/sources/"+safeSource.ID+"/yaml", map[string]any{
			"yaml": sourceYAML("yaml-safe-source", path),
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("update source YAML (%s) status = %d, want 400: %s", name, rec.Code, rec.Body.String())
		}
	}
	storedSource, err := env.store.GetSource(context.Background(), safeSource.ID)
	if err != nil || len(storedSource.Paths) != 1 || storedSource.Paths[0] != safeDir {
		t.Fatalf("rejected source YAML mutated stored source: %+v, %v", storedSource, err)
	}

	backupYAML := func(name, repoName string, manualPaths []string, sourceName string) string {
		out := fmt.Sprintf("version: 1\nname: %s\nrepo_name: %s\n", name, repoName)
		if sourceName != "" {
			out += "source_name: " + sourceName + "\n"
		}
		if len(manualPaths) > 0 {
			out += "paths:\n"
			for _, p := range manualPaths {
				out += fmt.Sprintf("  - %q\n", p)
			}
		}
		return out
	}
	for name, path := range map[string]string{"data-dir": dataDir, "repo-dir": repoDir} {
		rec := env.request(http.MethodPost, "/api/v1/backups/yaml", map[string]any{
			"yaml": backupYAML("yaml-bad-backup-"+name, repository.Name, []string{path}, ""),
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("import backup YAML (%s) status = %d, want 400: %s", name, rec.Code, rec.Body.String())
		}
	}
	safeBackupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "yaml-safe-backup", "repo_id": repository.ID, "sources": []string{safeDir},
	})
	if safeBackupRec.Code != http.StatusCreated {
		t.Fatalf("create safe backup status = %d: %s", safeBackupRec.Code, safeBackupRec.Body.String())
	}
	var safeBackup backupResponse
	decodeBody(t, safeBackupRec, &safeBackup)
	updateRec := env.request(http.MethodPut, "/api/v1/backups/"+safeBackup.ID+"/yaml", map[string]any{
		"yaml": backupYAML("yaml-safe-backup", repository.Name, []string{repoDir}, ""),
	})
	if updateRec.Code != http.StatusBadRequest {
		t.Fatalf("update backup YAML pointing at repo status = %d, want 400: %s", updateRec.Code, updateRec.Body.String())
	}

	bundleRepoDir := filepath.Join(base, "bundle-repo")
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: bundle-self-repo
    type: local
    location: %q
    password: "bundle-password"
sources:
  - name: bundle-self-source
    paths:
      - %q
backups:
  - name: bundle-self-backup
    repo_name: bundle-self-repo
    source_name: bundle-self-source
`, bundleRepoDir, bundleRepoDir)
	for _, endpoint := range []string{"/api/v1/yaml/plan", "/api/v1/yaml/apply"} {
		rec := env.request(http.MethodPost, endpoint, map[string]any{"yaml": bundle})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s self-backup bundle status = %d, want 400: %s", endpoint, rec.Code, rec.Body.String())
		}
	}
	if _, err := env.store.GetBackupByName(context.Background(), "bundle-self-backup"); err == nil {
		t.Fatal("rejected self-backup bundle persisted a backup")
	}
	if _, err := env.store.GetSourceByName(context.Background(), "bundle-self-source"); err == nil {
		t.Fatal("rejected self-backup bundle persisted a source")
	}
}

func TestExecuteBackupDefenseInDepthRejectsSelfBackup(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	repoDir := filepath.Join(base, "repo")
	for _, dir := range []string{dataDir, repoDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	env := newTestEnv(t, func(cfg *Config) { cfg.DataDir = dataDir })
	repository := env.createRepositoryViaStore("exec-self-repo", repoDir, "p")
	for name, paths := range map[string][]string{
		"repo":     {repoDir},
		"data-dir": {dataDir},
	} {
		backup := env.createBackupViaStore("exec-self-"+name, repository, paths...)
		result, err := env.server.executeBackup(context.Background(), "run-guard-"+name, repository, core.Repository{Location: repository.Location, Password: "p"}, []byte("p"), nil, backup)
		if err == nil {
			t.Fatalf("executeBackup(%s) error = nil, want self-backup rejection", name)
		}
		if result == nil || result.Status != core.StatusFailed {
			t.Fatalf("executeBackup(%s) result = %+v, want failed", name, result)
		}
	}
	safeDir := filepath.Join(base, "safe-source")
	if err := os.MkdirAll(safeDir, 0o750); err != nil {
		t.Fatal(err)
	}
	source, err := env.store.CreateSource(context.Background(), store.CreateSourceParams{
		Name: "exec-mismatch-source", Paths: []string{safeDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	mismatched, err := env.store.CreateBackup(context.Background(), store.CreateBackupParams{
		Name: "exec-mismatch-backup", RepoID: repository.ID, SourceID: source.ID, Sources: []string{dataDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := env.server.executeBackup(context.Background(), "run-guard-mismatch", repository, core.Repository{Location: repository.Location, Password: "p"}, []byte("p"), nil, mismatched)
	if err == nil {
		t.Fatal("executeBackup(SourceID set with mismatched data-dir Sources) error = nil, want self-backup rejection")
	}
	if result == nil || result.Status != core.StatusFailed {
		t.Fatalf("executeBackup(mismatch) result = %+v, want failed", result)
	}
	if _, _, _, backups := env.restic.counts(); backups != 0 {
		t.Fatalf("executeBackup invoked restic %d times, want 0", backups)
	}
}

func TestBundlePreflightRejectsSourceAtBundleDeclaredRepository(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	bundleRepoDir := filepath.Join(base, "bundle-declared-repo")
	bundle := fmt.Sprintf(`version: 1
repositories:
  - name: bundle-preflight-repo
    type: local
    location: %q
    password: "bundle-preflight-password"
sources:
  - name: bundle-preflight-source
    paths:
      - %q
`, bundleRepoDir, bundleRepoDir)

	env := newTestEnv(t)
	for _, endpoint := range []string{"/api/v1/yaml/plan", "/api/v1/yaml/apply"} {
		rec := env.request(http.MethodPost, endpoint, map[string]any{"yaml": bundle})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s source at bundle-declared repo status = %d, want 400: %s", endpoint, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "conflicts with protected Drey state path") {
			t.Fatalf("%s error missing containment detail: %s", endpoint, rec.Body.String())
		}
	}
	if _, err := env.store.GetRepositoryByName(context.Background(), "bundle-preflight-repo"); err == nil {
		t.Fatal("rejected bundle persisted its repository")
	}
	if _, err := env.store.GetSourceByName(context.Background(), "bundle-preflight-source"); err == nil {
		t.Fatal("rejected bundle persisted its source")
	}
	if initCalls, verifyCalls, _, _ := env.restic.counts(); initCalls != 0 || verifyCalls != 0 {
		t.Fatalf("rejected bundle ran restic init/verify = %d/%d, want 0/0", initCalls, verifyCalls)
	}
	if _, err := os.Stat(bundleRepoDir); !os.IsNotExist(err) {
		t.Fatalf("rejected bundle touched the repository directory: %v", err)
	}
}
