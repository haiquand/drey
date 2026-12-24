package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestStartBackupCompletes(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-complete", "/srv/restic/run", "run-password")
	firstSource, secondSource := t.TempDir(), t.TempDir()
	backup := env.createBackupViaStore("run-complete-backup", repository, firstSource, secondSource)

	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationBackup,
				Status:    core.StatusCompleted,
				ExitCode:  0,
			},
			SnapshotID: "snapshot-abc",
			Summary:    &core.BackupSummary{FilesNew: 3, TotalFilesProcessed: 3},
		}, nil
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	if accepted.ID == "" || accepted.Status != string(store.RunStatusRunning) || !accepted.Cancelable {
		t.Fatalf("accepted run = %+v", accepted)
	}

	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	if run.SnapshotID != "snapshot-abc" {
		t.Fatalf("snapshot id = %q, want snapshot-abc", run.SnapshotID)
	}
	if run.ExitCode == nil || *run.ExitCode != 0 {
		t.Fatalf("exit code = %v, want 0", run.ExitCode)
	}
	if run.FinishedAt == nil {
		t.Fatal("finished_at must be set")
	}
	var summary map[string]any
	if err := json.Unmarshal(run.Summary, &summary); err != nil {
		t.Fatalf("summary is not JSON: %v", err)
	}
	resticSummary, ok := summary["restic"].(map[string]any)
	if !ok || resticSummary["files_new"] != float64(3) {
		t.Fatalf("summary = %v, want the restic summary", summary)
	}
	if run.ErrorMsg != "" {
		t.Fatalf("error = %q, want empty", run.ErrorMsg)
	}

	env.restic.mu.Lock()
	calls := append([]core.BackupOptions(nil), env.restic.backupCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("backup calls = %d, want 1", len(calls))
	}
	if calls[0].RunID != accepted.ID {
		t.Fatalf("runner run id = %q, want the stored run id %q", calls[0].RunID, accepted.ID)
	}
	if strings.Join(calls[0].Paths, ",") != firstSource+","+secondSource {
		t.Fatalf("paths = %v, want backup sources", calls[0].Paths)
	}

	detail := env.request(http.MethodGet, "/api/v1/runs/"+accepted.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", detail.Code)
	}
	var detailBody runResponse
	decodeBody(t, detail, &detailBody)
	if detailBody.Status != string(store.RunStatusCompleted) || detailBody.Cancelable {
		t.Fatalf("detail = %+v", detailBody)
	}
}

func TestStartBackupWarningsExitCode3(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-warn", "/srv/restic/warn", "p")
	backup := env.createBackupViaStore("run-warn-backup", repository, t.TempDir())

	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationBackup,
				Status:    core.StatusCompletedWithWarnings,
				ExitCode:  3,
				Warnings:  []core.Warning{{Message: "some source files could not be read", Source: "exit_code_3"}},
			},
			SnapshotID: "snapshot-warn",
		}, nil
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)

	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompletedWithWarnings, 5*time.Second)
	if run.ExitCode == nil || *run.ExitCode != 3 {
		t.Fatalf("exit code = %v, want 3 (recorded, not treated as failure)", run.ExitCode)
	}
	if !strings.Contains(string(run.Summary), "warnings") {
		t.Fatalf("summary = %s, want warnings", run.Summary)
	}
}

func TestStartBackupFailureIsSanitized(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const password = "run-failure-password"
	repository := env.createRepositoryViaStore("run-fail", "/srv/restic/fail", password)
	backup := env.createBackupViaStore("run-fail-backup", repository, t.TempDir())

	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID:     opts.RunID,
				Operation: core.OperationBackup,
				Status:    core.StatusFailed,
				ExitCode:  12,
			},
		}, errors.New("restic backup exited with status 12: Fatal: wrong password " + password)
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)

	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if run.ExitCode == nil || *run.ExitCode != 12 {
		t.Fatalf("exit code = %v, want 12", run.ExitCode)
	}
	if strings.Contains(run.ErrorMsg, password) {
		t.Fatalf("stored error leaks the password: %q", run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, maskedPassword) {
		t.Fatalf("stored error = %q, want the password masked", run.ErrorMsg)
	}

	detail := env.request(http.MethodGet, "/api/v1/runs/"+accepted.ID, nil)
	if strings.Contains(detail.Body.String(), password) {
		t.Fatalf("run response leaks the password: %s", detail.Body.String())
	}
}

func TestCancelRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-cancel", "/srv/restic/cancel", "p")
	backup := env.createBackupViaStore("run-cancel-backup", repository, t.TempDir())

	started := make(chan struct{})
	release := make(chan struct{})
	env.restic.backupFn = func(ctx context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		close(started)
		select {
		case <-release:
			return &core.BackupResult{CommandResult: core.CommandResult{RunID: opts.RunID, Status: core.StatusCompleted}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backup did not start")
	}

	cancelRec := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil)
	if cancelRec.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d, want 202: %s", cancelRec.Code, cancelRec.Body.String())
	}
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCanceled, 5*time.Second)
	if run.ErrorMsg != "run canceled" {
		t.Fatalf("error = %q, want run canceled", run.ErrorMsg)
	}
	if run.FinishedAt == nil {
		t.Fatal("canceled run must have finished_at")
	}
	close(release)

	// Canceling again is a conflict: the run is no longer running.
	if got := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil).Code; got != http.StatusConflict {
		t.Fatalf("second cancel status = %d, want 409", got)
	}
}

func TestCancelRunConflicts(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-conflict", "/srv/restic/conflict", "p")

	// A run that exists but is not owned by this server process cannot be canceled.
	unmanaged, err := env.store.CreateRun(t.Context(), store.CreateRunParams{
		RepoID:    repository.ID,
		Operation: "backup",
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if got := env.request(http.MethodPost, "/api/v1/runs/"+unmanaged.ID+"/cancel", nil).Code; got != http.StatusConflict {
		t.Fatalf("unmanaged cancel status = %d, want 409", got)
	}

	finished, err := env.store.CreateRun(t.Context(), store.CreateRunParams{
		RepoID:    repository.ID,
		Operation: "backup",
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(t.Context(), finished.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}
	if got := env.request(http.MethodPost, "/api/v1/runs/"+finished.ID+"/cancel", nil).Code; got != http.StatusConflict {
		t.Fatalf("finished cancel status = %d, want 409", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/runs/missing/cancel", nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing cancel status = %d, want 404", got)
	}
}

func TestStartBackupValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-validation", "/srv/restic/rv", "p")
	emptyBackup, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{Name: "empty-backup", RepoID: repository.ID})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}

	if got := env.request(http.MethodPost, "/api/v1/backups/"+emptyBackup.ID+"/backup", nil).Code; got != http.StatusBadRequest {
		t.Fatalf("empty backup status = %d, want 400", got)
	}
	if got := env.request(http.MethodPost, "/api/v1/backups/missing/backup", nil).Code; got != http.StatusNotFound {
		t.Fatalf("missing backup status = %d, want 404", got)
	}
	_, _, _, backups := env.restic.counts()
	if backups != 0 {
		t.Fatalf("backup calls = %d, want 0 for rejected requests", backups)
	}
}

func TestStartBackupAfterShutdown(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-shutdown", "/srv/restic/shutdown", "p")
	backup := env.createBackupViaStore("run-shutdown-backup", repository, t.TempDir())
	env.server.Close()

	if got := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil).Code; got != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", got)
	}
}

func TestListRuns(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	first := env.createRepositoryViaStore("run-list-a", "/srv/restic/la", "p")
	second := env.createRepositoryViaStore("run-list-b", "/srv/restic/lb", "p")
	backup := env.createBackupViaStore("run-list-backup", first, "/data")

	base := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
	statuses := []store.RunStatus{store.RunStatusCompleted, store.RunStatusFailed, store.RunStatusRunning}
	for i, status := range statuses {
		repoID := first.ID
		if i == 1 {
			repoID = second.ID
		}
		run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{
			RepoID:    repoID,
			Operation: "backup",
			StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("CreateRun() error = %v", err)
		}
		if status != store.RunStatusRunning {
			if _, err := env.store.FinishRun(t.Context(), run.ID, store.FinishRunParams{Status: status}); err != nil {
				t.Fatalf("FinishRun() error = %v", err)
			}
		}
	}
	if _, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: first.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: base.Add(time.Hour)}); err != nil {
		t.Fatalf("CreateRun(backup) error = %v", err)
	}

	all := env.request(http.MethodGet, "/api/v1/runs", nil)
	if all.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", all.Code)
	}
	var body runListResponse
	decodeBody(t, all, &body)
	if len(body.Runs) != 4 {
		t.Fatalf("runs = %d, want 4", len(body.Runs))
	}

	byBackup := env.request(http.MethodGet, "/api/v1/runs?backup_id="+backup.ID, nil)
	var backupRuns runListResponse
	decodeBody(t, byBackup, &backupRuns)
	if len(backupRuns.Runs) != 1 || backupRuns.Runs[0].BackupID == nil || *backupRuns.Runs[0].BackupID != backup.ID {
		t.Fatalf("backup runs = %+v", backupRuns.Runs)
	}

	byRepo := env.request(http.MethodGet, "/api/v1/runs?repo_id="+second.ID, nil)
	var repoRuns runListResponse
	decodeBody(t, byRepo, &repoRuns)
	if len(repoRuns.Runs) != 1 || repoRuns.Runs[0].RepoID != second.ID {
		t.Fatalf("repo runs = %+v", repoRuns.Runs)
	}

	byStatus := env.request(http.MethodGet, "/api/v1/runs?status=failed", nil)
	var statusRuns runListResponse
	decodeBody(t, byStatus, &statusRuns)
	if len(statusRuns.Runs) != 1 || statusRuns.Runs[0].Status != string(store.RunStatusFailed) {
		t.Fatalf("status runs = %+v", statusRuns.Runs)
	}

	limited := env.request(http.MethodGet, "/api/v1/runs?limit=2", nil)
	var limitedRuns runListResponse
	decodeBody(t, limited, &limitedRuns)
	if len(limitedRuns.Runs) != 2 {
		t.Fatalf("limited runs = %d, want 2", len(limitedRuns.Runs))
	}

	for _, bad := range []string{"/api/v1/runs?limit=abc", "/api/v1/runs?limit=0", "/api/v1/runs?limit=1000"} {
		if got := env.request(http.MethodGet, bad, nil).Code; got != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, got)
		}
	}
}

func TestGetRunNotFound(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	if got := env.request(http.MethodGet, "/api/v1/runs/missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", got)
	}
}

func TestConcurrentStartBackupAndClose(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-close-race", "/srv/restic/close-race", "p")
	backup := env.createBackupViaStore("run-close-race-backup", repository, t.TempDir())

	started := make(chan struct{}, 16)
	env.restic.backupFn = func(ctx context.Context, _ core.Repository, _ core.BackupOptions) (*core.BackupResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	const workers = 12
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			// Build the request inline: t.Fatalf must not be called from here.
			req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
			rec := httptest.NewRecorder()
			env.server.Router().ServeHTTP(rec, req)
			codes[i] = rec.Code
		}(i)
	}
	close(start)

	// Wait until at least one request registered a run, then race Close against
	// the remaining starts. This exercises both outcomes: runs that Close must
	// cancel and requests that see the closed server and get 503.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no backup started; the race cannot be exercised")
	}

	closeDone := make(chan struct{})
	go func() {
		env.server.Close()
		close(closeDone)
	}()
	wg.Wait()
	<-closeDone

	accepted := 0
	for i, code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusServiceUnavailable:
		default:
			t.Fatalf("worker %d status = %d, want 202 or 503", i, code)
		}
	}
	if accepted == 0 {
		t.Fatal("no backup was accepted, so the registered-run path was not exercised")
	}

	// Close waits for every accepted run, so no run may be left running: either
	// the request was rejected, or its run was canceled and persisted.
	runs, err := env.store.ListRuns(t.Context(), 100)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	terminated := 0
	for _, run := range runs {
		if run.Status == store.RunStatusRunning {
			t.Fatalf("run %q left in running state after Server.Close()", run.ID)
		}
		terminated++
	}
	if terminated == 0 {
		t.Fatal("no run rows were persisted; the accepted run was not stored")
	}
}

func TestBackupPanicDoesNotLeakPasswordToLogs(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	const password = "panic-repository-password"
	repository := env.createRepositoryViaStore("run-panic", "/srv/restic/panic", password)
	backup := env.createBackupViaStore("run-panic-backup", repository, t.TempDir())

	env.restic.backupFn = func(_ context.Context, _ core.Repository, _ core.BackupOptions) (*core.BackupResult, error) {
		panic("restic crashed while using " + password)
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)

	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if strings.Contains(run.ErrorMsg, password) {
		t.Fatalf("persisted error leaks the password: %q", run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, maskedPassword) {
		t.Fatalf("persisted error = %q, want the password masked", run.ErrorMsg)
	}

	logged := logs.String()
	if strings.Contains(logged, password) {
		t.Fatalf("log output leaks the password: %s", logged)
	}
	if !strings.Contains(logged, "panicked") || !strings.Contains(logged, maskedPassword) {
		t.Fatalf("log output = %s, want a sanitized panic entry", logged)
	}
}

func TestStartBackupRejectsInvalidStoredBackup(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("run-invalid-backup", "/srv/restic/invalid-backup", "p")

	badSources, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name:    "stored-bad-sources",
		RepoID:  repository.ID,
		Sources: []string{"../etc"},
	})
	if err != nil {
		t.Fatalf("CreateBackup(bad sources) error = %v", err)
	}
	rec := env.request(http.MethodPost, "/api/v1/backups/"+badSources.ID+"/backup", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad sources status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "stored backup has invalid sources") {
		t.Fatalf("body = %s, want the stored-backup error", rec.Body.String())
	}

	badExcludes, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name:     "stored-bad-excludes",
		RepoID:   repository.ID,
		Sources:  []string{"/data"},
		Excludes: []string{"../secret"},
	})
	if err != nil {
		t.Fatalf("CreateBackup(bad excludes) error = %v", err)
	}
	rec = env.request(http.MethodPost, "/api/v1/backups/"+badExcludes.ID+"/backup", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad excludes status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "stored backup has invalid excludes") {
		t.Fatalf("body = %s, want the stored-backup error", rec.Body.String())
	}

	// Nothing ran and no run row was created.
	if _, _, _, backups := env.restic.counts(); backups != 0 {
		t.Fatalf("backup calls = %d, want 0", backups)
	}
	runs, err := env.store.ListRuns(t.Context(), 100)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("runs = %d, want none for rejected stored backups", len(runs))
	}
}
