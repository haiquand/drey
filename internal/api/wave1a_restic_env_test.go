package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestWave1AImplRESTAuthEnvAndSanitizationAcrossOperations(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	const (
		repoPass = "rest-env-repo-pass"
		restPass = "rest-env-basic-pass"
	)
	repository, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "rest-env-ops", Type: store.RepoTypeREST, Location: "rest:https://restic.example.com/ops",
		Origin: store.RepoOriginAttach, Password: []byte(repoPass),
		RestUsername: "ops-user", RestPassword: []byte(restPass),
	})
	if err != nil {
		t.Fatal(err)
	}
	hasAuthEnv := func(repo core.Repository) bool {
		return wave1aImplEnvContains(repo.Env, "RESTIC_REST_USERNAME=ops-user") &&
			wave1aImplEnvContains(repo.Env, "RESTIC_REST_PASSWORD="+restPass)
	}
	secretError := func(op string) error {
		return errors.New(op + " failed with " + repoPass + " and " + restPass)
	}

	// Snapshots listing failure: target carries env, response and status are sanitized.
	env.restic.snapshotsErr = secretError("snapshots")
	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("snapshots error status = %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), repoPass) || strings.Contains(rec.Body.String(), restPass) {
		t.Fatalf("snapshots error leaks secrets: %s", rec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.snapshotsCalls) == 0 || !hasAuthEnv(env.restic.snapshotsCalls[len(env.restic.snapshotsCalls)-1]) {
		t.Fatalf("snapshots target missing REST auth env: %+v", env.restic.snapshotsCalls)
	}
	env.restic.mu.Unlock()
	stored, _ := env.store.GetRepository(ctx, repository.ID)
	if strings.Contains(stored.LastError, repoPass) || strings.Contains(stored.LastError, restPass) {
		t.Fatalf("repository status leaks secrets: %+v", stored)
	}

	// Snapshot tree (ls) failure.
	env.restic.lsErr = secretError("ls")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	lsRec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/tree", nil)
	if lsRec.Code != http.StatusBadGateway || strings.Contains(lsRec.Body.String(), restPass) || strings.Contains(lsRec.Body.String(), repoPass) {
		t.Fatalf("ls failure = %d %s", lsRec.Code, lsRec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.lsRepos) == 0 || !hasAuthEnv(env.restic.lsRepos[len(env.restic.lsRepos)-1]) {
		t.Fatalf("ls target missing REST auth env: %+v", env.restic.lsRepos)
	}
	env.restic.mu.Unlock()

	// Dump failure.
	env.restic.dumpFn = func(context.Context, core.Repository, core.DumpOptions, io.Writer) error {
		return secretError("dump")
	}
	dumpRec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/file?path=/data/file.txt", nil)
	if dumpRec.Code != http.StatusBadGateway || strings.Contains(dumpRec.Body.String(), restPass) || strings.Contains(dumpRec.Body.String(), repoPass) {
		t.Fatalf("dump failure = %d %s", dumpRec.Code, dumpRec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.dumpRepos) == 0 || !hasAuthEnv(env.restic.dumpRepos[len(env.restic.dumpRepos)-1]) {
		t.Fatalf("dump target missing REST auth env: %+v", env.restic.dumpRepos)
	}
	env.restic.mu.Unlock()

	// Backup failure and log persistence are sanitized.
	sourceDir := t.TempDir()
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "rest-env-backup", RepoID: repository.ID, Sources: []string{sourceDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationBackup, Status: core.StatusFailed,
			ExitCode: 1, Output: "backup output " + repoPass + " " + restPass,
		}}, secretError("backup")
	}
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start backup status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if strings.Contains(run.ErrorMsg, repoPass) || strings.Contains(run.ErrorMsg, restPass) {
		t.Fatalf("backup run error leaks secrets: %q", run.ErrorMsg)
	}
	logRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/log", nil)
	if strings.Contains(logRec.Body.String(), repoPass) || strings.Contains(logRec.Body.String(), restPass) {
		t.Fatalf("backup run log leaks secrets: %s", logRec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.backupRepos) == 0 || !hasAuthEnv(env.restic.backupRepos[len(env.restic.backupRepos)-1]) {
		t.Fatalf("backup target missing REST auth env: %+v", env.restic.backupRepos)
	}
	env.restic.mu.Unlock()

	// Restore failure is sanitized.
	env.restic.restoreFn = func(_ context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
		return &core.RestoreResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationRestore, Status: core.StatusFailed,
			ExitCode: 1, Output: "restore output " + restPass,
		}}, secretError("restore")
	}
	restoreRec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", map[string]any{
		"snapshot_id": snapshotID, "target": t.TempDir(),
	})
	if restoreRec.Code != http.StatusAccepted {
		t.Fatalf("restore status = %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	var restoreAccepted runResponse
	decodeBody(t, restoreRec, &restoreAccepted)
	restoreRun := env.waitForRunStatus(restoreAccepted.ID, store.RunStatusFailed, 5*time.Second)
	if strings.Contains(restoreRun.ErrorMsg, restPass) {
		t.Fatalf("restore run error leaks REST password: %q", restoreRun.ErrorMsg)
	}
	restoreLog := env.request(http.MethodGet, "/api/v1/runs/"+restoreRun.ID+"/log", nil)
	if strings.Contains(restoreLog.Body.String(), restPass) {
		t.Fatalf("restore log leaks REST password: %s", restoreLog.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.restoreRepos) == 0 || !hasAuthEnv(env.restic.restoreRepos[len(env.restic.restoreRepos)-1]) {
		t.Fatalf("restore target missing REST auth env: %+v", env.restic.restoreRepos)
	}
	env.restic.mu.Unlock()

	// Unlock failure is sanitized.
	env.restic.unlockErr = secretError("unlock")
	unlockRec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
	if unlockRec.Code != http.StatusBadGateway || strings.Contains(unlockRec.Body.String(), restPass) {
		t.Fatalf("unlock failure = %d %s", unlockRec.Code, unlockRec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.unlockRepos) == 0 || !hasAuthEnv(env.restic.unlockRepos[len(env.restic.unlockRepos)-1]) {
		t.Fatalf("unlock target missing REST auth env: %+v", env.restic.unlockRepos)
	}
	env.restic.mu.Unlock()

	// Key passwd failure is sanitized too.
	env.restic.keyPasswdErr = secretError("key passwd")
	keyRec := env.request(http.MethodPatch, "/api/v1/repos/"+repository.ID, map[string]any{"password": "new-master-pass"})
	if keyRec.Code != http.StatusUnprocessableEntity || strings.Contains(keyRec.Body.String(), restPass) {
		t.Fatalf("key passwd failure = %d %s", keyRec.Code, keyRec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.keyPasswdRepo) == 0 || !hasAuthEnv(env.restic.keyPasswdRepo[len(env.restic.keyPasswdRepo)-1]) {
		t.Fatalf("key passwd target missing REST auth env: %+v", env.restic.keyPasswdRepo)
	}
	env.restic.mu.Unlock()
}
