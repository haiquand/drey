package api

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestRecoverRunsMarksInterruptedWithoutRerunning(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("recovery", "/srv/restic/recovery", "p")
	ctx := t.Context()

	running, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	second, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repository.ID, Operation: "check"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	completed, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(ctx, completed.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	recovered, err := RecoverRuns(ctx, env.store, logger)
	if err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	if recovered != 2 {
		t.Fatalf("recovered = %d, want 2", recovered)
	}

	for _, id := range []string{running.ID, second.ID} {
		run, err := env.store.GetRun(ctx, id)
		if err != nil {
			t.Fatalf("GetRun(%q) error = %v", id, err)
		}
		if run.Status != store.RunStatusInterrupted {
			t.Fatalf("run %q status = %q, want interrupted", id, run.Status)
		}
		if run.FinishedAt == nil || run.FinishedAt.Before(time.Now().Add(-time.Minute)) {
			t.Fatalf("run %q finished_at = %v, want a fresh timestamp", id, run.FinishedAt)
		}
		if run.ErrorMsg == "" {
			t.Fatalf("run %q has no recovery note", id)
		}
	}
	if run, err := env.store.GetRun(ctx, completed.ID); err != nil || run.Status != store.RunStatusCompleted {
		t.Fatalf("completed run changed to %q, %v", run.Status, err)
	}

	// Recovery is idempotent and must never re-run a backup or unlock anything.
	again, err := RecoverRuns(ctx, env.store, logger)
	if err != nil || again != 0 {
		t.Fatalf("second RecoverRuns() = %d, %v, want 0, nil", again, err)
	}
	initCalls, verifyCalls, snapshotCalls, backupCalls := env.restic.counts()
	if initCalls+verifyCalls+snapshotCalls+backupCalls != 0 {
		t.Fatalf("recovery invoked restic: init=%d verify=%d snapshots=%d backup=%d",
			initCalls, verifyCalls, snapshotCalls, backupCalls)
	}
}

func TestRecoverRunsWithoutStore(t *testing.T) {
	t.Parallel()
	if _, err := RecoverRuns(t.Context(), nil, nil); err == nil {
		t.Fatal("RecoverRuns(nil) error = nil, want error")
	}
}

func TestRecoverRunsIsAvailableThroughStartupPath(t *testing.T) {
	t.Parallel()
	// The recovery helper is a plain function so cmd/server can call it before
	// serving traffic; this guards against it being wired into a handler instead.
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("startup", "/srv/restic/startup", "p")
	run, err := env.store.CreateRun(t.Context(), store.CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := RecoverRuns(t.Context(), env.store, nil); err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	// The API still serves the recovered run.
	rec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body runResponse
	decodeBody(t, rec, &body)
	if body.Status != string(store.RunStatusInterrupted) {
		t.Fatalf("status = %q, want interrupted", body.Status)
	}
}

func TestRecoverRunsRefreshesBackupSummary(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := t.Context()
	repository := env.createRepositoryViaStore("recovery-summary", "/srv/restic/recovery-summary", "p")
	backup := env.createBackupViaStore("recovery-summary-backup", repository)
	startedAt := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	run, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repository.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: startedAt,
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}

	recovered, err := RecoverRuns(ctx, env.store, nil)
	if err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	gotRun, err := env.store.GetRun(ctx, run.ID)
	if err != nil || gotRun.Status != store.RunStatusInterrupted {
		t.Fatalf("run after recovery = %+v, %v, want interrupted", gotRun, err)
	}
	gotBackup, err := env.store.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup() error = %v", err)
	}
	if gotBackup.LastRunID != run.ID || gotBackup.LastRunStatus != string(store.RunStatusInterrupted) {
		t.Fatalf("backup summary = id=%q status=%q, want id=%q status=interrupted",
			gotBackup.LastRunID, gotBackup.LastRunStatus, run.ID)
	}
	if gotBackup.LastRunAt == nil || !gotBackup.LastRunAt.Equal(startedAt) {
		t.Fatalf("backup last_run_at = %v, want %v", gotBackup.LastRunAt, startedAt)
	}
	if gotBackup.LastSnapshotID != "" || gotBackup.LastSnapshotSize != 0 {
		t.Fatalf("backup snapshot cache = id=%q size=%d, want empty/0", gotBackup.LastSnapshotID, gotBackup.LastSnapshotSize)
	}
}

func TestRecoverRunsOlderInterruptedDoesNotClobberNewerSummary(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := t.Context()
	repository := env.createRepositoryViaStore("recovery-newer", "/srv/restic/recovery-newer", "p")
	backup := env.createBackupViaStore("recovery-newer-backup", repository)
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	newerStarted := base.Add(2 * time.Hour)
	newer, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repository.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: newerStarted,
	})
	if err != nil {
		t.Fatalf("CreateRun(newer) error = %v", err)
	}
	if _, err := env.store.FinishRun(ctx, newer.ID, store.FinishRunParams{
		Status: store.RunStatusCompleted, SnapshotID: "snap-newer",
		Summary: []byte(`{"total_bytes_processed":42}`),
	}); err != nil {
		t.Fatalf("FinishRun(newer) error = %v", err)
	}

	olderStarted := base.Add(time.Hour)
	older, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repository.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: olderStarted,
	})
	if err != nil {
		t.Fatalf("CreateRun(older) error = %v", err)
	}
	recovered, err := RecoverRuns(ctx, env.store, nil)
	if err != nil {
		t.Fatalf("RecoverRuns() error = %v", err)
	}
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	gotOlder, err := env.store.GetRun(ctx, older.ID)
	if err != nil || gotOlder.Status != store.RunStatusInterrupted {
		t.Fatalf("older run after recovery = %+v, %v, want interrupted", gotOlder, err)
	}
	gotBackup, err := env.store.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup() error = %v", err)
	}
	if gotBackup.LastRunID != newer.ID || gotBackup.LastRunStatus != string(store.RunStatusCompleted) {
		t.Fatalf("backup summary = id=%q status=%q, want newer id=%q status=completed",
			gotBackup.LastRunID, gotBackup.LastRunStatus, newer.ID)
	}
	if gotBackup.LastSnapshotID != "snap-newer" || gotBackup.LastSnapshotSize != 42 {
		t.Fatalf("backup snapshot cache = id=%q size=%d, want snap-newer/42",
			gotBackup.LastSnapshotID, gotBackup.LastSnapshotSize)
	}
	if gotBackup.LastRunAt == nil || !gotBackup.LastRunAt.Equal(newerStarted) {
		t.Fatalf("backup last_run_at = %v, want %v", gotBackup.LastRunAt, newerStarted)
	}
}
