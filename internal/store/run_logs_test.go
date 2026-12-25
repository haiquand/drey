package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunLogCRUD(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "run-log-repo")
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, Operation: "backup"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRunLog(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRunLog(missing) error = %v, want ErrNotFound", err)
	}
	content := strings.Repeat("line\n", 10)
	entry, err := s.PutRunLog(ctx, run.ID, content)
	if err != nil {
		t.Fatalf("PutRunLog() error = %v", err)
	}
	if entry.RunID != run.ID || entry.Content != content || entry.SizeBytes != len(content) || entry.CreatedAt.IsZero() {
		t.Fatalf("PutRunLog() = %+v", entry)
	}
	replaced := "short"
	entry, err = s.PutRunLog(ctx, run.ID, replaced)
	if err != nil || entry.Content != replaced || entry.SizeBytes != len(replaced) {
		t.Fatalf("PutRunLog(replace) = %+v, %v", entry, err)
	}
	logs, err := s.ListRunLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].RunID != run.ID {
		t.Fatalf("ListRunLogs() = %+v, %v", logs, err)
	}
	if err := s.DeleteRunLog(ctx, run.ID); err != nil {
		t.Fatalf("DeleteRunLog() error = %v", err)
	}
	if err := s.DeleteRunLog(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteRunLog(second) error = %v, want ErrNotFound", err)
	}
	if _, err := s.PutRunLog(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PutRunLog(missing run) error = %v, want ErrNotFound", err)
	}
}

func TestFinishRunWithLogPersistsAtomically(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "finish-log-repo")
	backup := createTestBackup(t, s, repo, "finish-log-backup")
	run, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
	})
	if err != nil {
		t.Fatal(err)
	}

	clock = clock.Add(5 * time.Minute)
	exitCode := 0
	content := strings.Repeat("x", RunLogSizeWarnThreshold+1024)
	finished, err := s.FinishRunWithLog(ctx, run.ID, FinishRunParams{
		Status:     RunStatusCompleted,
		ExitCode:   &exitCode,
		SnapshotID: " snap-atomic ",
		Summary:    []byte(`{"restic":{"total_bytes_processed":4096}}`),
	}, content)
	if err != nil {
		t.Fatalf("FinishRunWithLog() error = %v", err)
	}
	if finished.Status != RunStatusCompleted || finished.SnapshotID != "snap-atomic" ||
		finished.FinishedAt == nil || !finished.FinishedAt.Equal(clock) {
		t.Fatalf("finished run = %+v", finished)
	}
	entry, err := s.GetRunLog(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRunLog() error = %v", err)
	}
	if entry.Content != content || entry.SizeBytes != len([]byte(content)) || !entry.CreatedAt.Equal(clock) {
		t.Fatalf("run log = %+v (content len %d)", entry, len(entry.Content))
	}
	updatedBackup, err := s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup() error = %v", err)
	}
	if updatedBackup.LastRunID != run.ID || updatedBackup.LastRunStatus != string(RunStatusCompleted) ||
		updatedBackup.LastSnapshotID != "snap-atomic" || updatedBackup.LastSnapshotSize != 4096 ||
		updatedBackup.LastRunAt == nil || !updatedBackup.LastRunAt.Equal(run.StartedAt) {
		t.Fatalf("updated backup summary = %+v", updatedBackup)
	}
}

func TestFinishRunWithLogRollsBackWhenLogInsertFails(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "finish-log-rollback-repo")
	backup := createTestBackup(t, s, repo, "finish-log-rollback-backup")
	run, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_run_log
		BEFORE INSERT ON run_logs
		BEGIN
			SELECT RAISE(ABORT, 'synthetic run log failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	_, err = s.FinishRunWithLog(ctx, run.ID, FinishRunParams{
		Status:     RunStatusCompleted,
		SnapshotID: "snap-rollback",
		Summary:    []byte(`{"restic":{"total_bytes_processed":123}}`),
	}, "should roll back")
	if err == nil {
		t.Fatal("FinishRunWithLog() error = nil, want log insert failure")
	}

	stored, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if stored.Status != RunStatusRunning || stored.FinishedAt != nil || stored.SnapshotID != "" {
		t.Fatalf("run after failed atomic finish = %+v, want still running", stored)
	}
	if _, err := s.GetRunLog(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRunLog() after rollback error = %v, want ErrNotFound", err)
	}
	unchangedBackup, err := s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup() error = %v", err)
	}
	if unchangedBackup.LastRunID != "" || unchangedBackup.LastRunStatus == string(RunStatusCompleted) ||
		unchangedBackup.LastSnapshotID != "" || unchangedBackup.LastRunAt != nil {
		t.Fatalf("backup summary changed despite rollback: %+v", unchangedBackup)
	}

	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER fail_run_log`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	affected, err := s.MarkInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("MarkInterruptedRuns() error = %v", err)
	}
	if affected != 1 {
		t.Fatalf("MarkInterruptedRuns() affected = %d, want 1", affected)
	}
	recovered, err := s.GetRun(ctx, run.ID)
	if err != nil || recovered.Status != RunStatusInterrupted {
		t.Fatalf("recovered run = %+v, %v", recovered, err)
	}
}

func ageAllRunLogs(t *testing.T, s *Store) {
	t.Helper()
	old := formatTextTimestamp(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if _, err := s.db.ExecContext(context.Background(), `UPDATE run_logs SET created_at = ?`, old); err != nil {
		t.Fatalf("age run logs: %v", err)
	}
	if _, err := s.db.ExecContext(context.Background(), `UPDATE runs SET finished_at = started_at + 1000 WHERE finished_at IS NOT NULL`); err != nil {
		t.Fatalf("age run finish times: %v", err)
	}
}

func TestCleanupRunLogsCapsMaintenancePerRepo(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return base.Add(2 * time.Hour) }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "maintenance-repo")
	otherRepo := createTestRepo(t, s, "other-maintenance-repo")
	backupA := createTestBackup(t, s, repo, "maintenance-backup-a")
	backupB := createTestBackup(t, s, repo, "maintenance-backup-b")

	makeRun := func(repoID string, backupID *string, status RunStatus, operation string, snapshot string, offset time.Duration, content string) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repoID, BackupID: backupID, Operation: operation,
			StartedAt: base.Add(offset),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: status, SnapshotID: snapshot}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutRunLog(ctx, run.ID, content); err != nil {
			t.Fatal(err)
		}
		return run
	}

	running, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backupA.ID, Operation: "check", StartedAt: base.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRunLog(ctx, running.ID, "active log"); err != nil {
		t.Fatal(err)
	}

	// 55 maintenance runs across two backups share one per-repo retention of 50.
	var runs []*Run
	for i := range 30 {
		status := RunStatusCompleted
		if i%2 == 1 {
			status = RunStatusCompletedWithWarnings
		}
		runs = append(runs, makeRun(repo.ID, &backupA.ID, status, "check", "", time.Duration(i)*time.Minute, "log-"+string(rune('a'+i%26))))
	}
	for i := range 25 {
		runs = append(runs, makeRun(repo.ID, &backupB.ID, RunStatusCompleted, "forget", "", time.Duration(30+i)*time.Minute, "forget-log"))
	}
	// Another repository keeps its own retention bucket untouched.
	other := makeRun(otherRepo.ID, nil, RunStatusCompleted, "check", "", 0, "other-repo-log")
	ageAllRunLogs(t, s)

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, nil, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5 (oldest 5 of 55 maintenance runs per repo)", deleted)
	}
	if _, err := s.GetRunLog(ctx, running.ID); err != nil {
		t.Fatalf("running run log removed: %v", err)
	}
	for i, run := range runs {
		_, err := s.GetRunLog(ctx, run.ID)
		if i < 5 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old maintenance log %d still present: %v", i, err)
		}
		if i >= 5 && err != nil {
			t.Fatalf("recent maintenance log %d removed: %v", i, err)
		}
	}
	if _, err := s.GetRunLog(ctx, other.ID); err != nil {
		t.Fatalf("other repository maintenance log removed: %v", err)
	}
}

func TestCleanupRunLogsCapsCompletedNoSnapshotRunsWithoutBackup(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return base.Add(2 * time.Hour) }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "completed-nil-backup-repo")

	runs := make([]*Run, 0, 55)
	for i := range 55 {
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, Operation: "forget", StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutRunLog(ctx, run.ID, "forget log"); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	ageAllRunLogs(t, s)

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, nil, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5 (maintenance repo bucket capped at 50)", deleted)
	}
	for i, run := range runs {
		_, err := s.GetRunLog(ctx, run.ID)
		if i < 5 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old nil-backup log %d still present: %v", i, err)
		}
		if i >= 5 && err != nil {
			t.Fatalf("recent nil-backup log %d removed: %v", i, err)
		}
	}
}

func TestCleanupRunLogsCoversUnlockAsMaintenance(t *testing.T) {
	t.Parallel()
	if !isMaintenanceRunOperation("unlock") {
		t.Fatal("expected unlock to be classified as maintenance run operation")
	}
	base := time.Date(2026, 10, 4, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return base.Add(2 * time.Hour) }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "unlock-cleanup-repo")

	runs := make([]*Run, 0, 52)
	for i := range 52 {
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, Operation: "unlock", StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutRunLog(ctx, run.ID, "unlock log"); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	ageAllRunLogs(t, s)

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, nil, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2 (oldest 2 of 52 unlock maintenance logs)", deleted)
	}
	for i, run := range runs {
		_, err := s.GetRunLog(ctx, run.ID)
		if i < 2 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old unlock log %d still present: %v", i, err)
		}
		if i >= 2 && err != nil {
			t.Fatalf("recent unlock log %d removed: %v", i, err)
		}
	}
}

func TestCleanupRunLogsForRepo(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return base.Add(time.Hour) }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "cleanup-repo")
	backup := createTestBackup(t, s, repo, "cleanup-backup")

	makeRun := func(status RunStatus, snapshot string, offset time.Duration) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
			StartedAt: base.Add(offset),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: status, SnapshotID: snapshot}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutRunLog(ctx, run.ID, "log-"+run.ID); err != nil {
			t.Fatal(err)
		}
		return run
	}
	live := makeRun(RunStatusCompleted, "snap-live", 0)
	dead := makeRun(RunStatusCompleted, "snap-dead", time.Minute)
	warnDead := makeRun(RunStatusCompletedWithWarnings, "snap-warn-dead", 2*time.Minute)
	failedRuns := make([]*Run, 0, 25)
	for i := range 25 {
		failedRuns = append(failedRuns, makeRun(RunStatusFailed, "", time.Duration(i+3)*time.Minute))
	}
	ageAllRunLogs(t, s)

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, []string{"snap-live"}, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 7 {
		t.Fatalf("deleted = %d, want 7 (2 dead snapshots + 5 old failed)", deleted)
	}
	if _, err := s.GetRunLog(ctx, live.ID); err != nil {
		t.Fatalf("live snapshot log removed: %v", err)
	}
	for _, gone := range []*Run{dead, warnDead} {
		if _, err := s.GetRunLog(ctx, gone.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("dead snapshot log still present: %v", err)
		}
	}
	for i, run := range failedRuns {
		_, err := s.GetRunLog(ctx, run.ID)
		if i < 5 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old failed run %d log still present: %v", i, err)
		}
		if i >= 5 && err != nil {
			t.Fatalf("recent failed run %d log removed: %v", i, err)
		}
	}
}

func TestCleanupRunLogsProtectionWindow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return now }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "protection-repo")
	backup := createTestBackup(t, s, repo, "protection-backup")

	makeRun := func(started time.Time, snapshot, content string) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: started,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted, SnapshotID: snapshot}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutRunLog(ctx, run.ID, content); err != nil {
			t.Fatal(err)
		}
		return run
	}
	// Old run, old log: eligible for cleanup.
	oldRun := makeRun(now.Add(-time.Hour), "snap-dead", "old log")
	// Recent run inside the 10-minute protection window: never deleted.
	recentRun := makeRun(now.Add(-5*time.Minute), "snap-dead-recent", "recent log")
	// Old run but freshly written log: protected by log age.
	freshLogRun := makeRun(now.Add(-time.Hour), "snap-dead-fresh-log", "fresh log")
	// Age oldRun and freshLogRun logs, leaving freshLogRun's log timestamp recent.
	oldMillis := now.Add(-time.Hour).UnixMilli()
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ? WHERE id = ?`, oldMillis, oldRun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ? WHERE id = ?`, oldMillis, freshLogRun.ID); err != nil {
		t.Fatal(err)
	}
	oldStamp := formatTextTimestamp(now.Add(-2 * time.Hour))
	if _, err := s.db.ExecContext(ctx, `UPDATE run_logs SET created_at = ? WHERE run_id = ?`, oldStamp, oldRun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE run_logs SET created_at = ? WHERE run_id = ?`, oldStamp, freshLogRun.ID); err != nil {
		t.Fatal(err)
	}
	// Restore freshLogRun log timestamp to inside the window.
	freshStamp := formatTextTimestamp(now.Add(-5 * time.Minute))
	if _, err := s.db.ExecContext(ctx, `UPDATE run_logs SET created_at = ? WHERE run_id = ?`, freshStamp, freshLogRun.ID); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, []string{"snap-live"}, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1 (only old run + old log)", deleted)
	}
	if _, err := s.GetRunLog(ctx, oldRun.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old stale log still present: %v", err)
	}
	for name, run := range map[string]*Run{"recent run": recentRun, "fresh log": freshLogRun} {
		if _, err := s.GetRunLog(ctx, run.ID); err != nil {
			t.Fatalf("%s log removed inside protection window: %v", name, err)
		}
	}
}
