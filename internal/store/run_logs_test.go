package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunLogCRUD(t *testing.T) {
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

func TestCleanupRunLogsCapsCompletedNoSnapshotRuns(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "completed-nosnapshot-repo")
	backup := createTestBackup(t, s, repo, "completed-nosnapshot-backup")
	otherBackup := createTestBackup(t, s, repo, "completed-nosnapshot-other")
	base := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)

	makeRun := func(backupID *string, status RunStatus, snapshot string, offset time.Duration, content string) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: backupID, Operation: "check",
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

	// A still-running run without a snapshot_id must never be counted or
	// deleted, even if it is the oldest row in the repository.
	running, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: base.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRunLog(ctx, running.ID, "active log"); err != nil {
		t.Fatal(err)
	}

	// 25 completed/completed_with_warnings runs without snapshot_id (e.g.
	// check/forget) share one backup_id group and are capped at latest 20.
	runs := make([]*Run, 0, 25)
	for i := range 25 {
		status := RunStatusCompleted
		if i%2 == 1 {
			status = RunStatusCompletedWithWarnings
		}
		runs = append(runs, makeRun(&backup.ID, status, "", time.Duration(i)*time.Minute, "log-"+string(rune('a'+i))))
	}

	// Another backup_id keeps its own retention window.
	otherRuns := make([]*Run, 0, 3)
	for i := range 3 {
		otherRuns = append(otherRuns, makeRun(&otherBackup.ID, RunStatusCompleted, "", time.Duration(100+i)*time.Minute, "other-log"))
	}

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, nil, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5 (oldest 5 of 25 completed no-snapshot runs)", deleted)
	}
	if _, err := s.GetRunLog(ctx, running.ID); err != nil {
		t.Fatalf("running run log removed: %v", err)
	}
	for i, run := range runs {
		_, err := s.GetRunLog(ctx, run.ID)
		// Offsets increase with i, so indices 0..4 are the oldest and removed.
		if i < 5 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old completed no-snapshot log %d still present: %v", i, err)
		}
		if i >= 5 && err != nil {
			t.Fatalf("recent completed no-snapshot log %d removed: %v", i, err)
		}
	}
	for i, run := range otherRuns {
		if _, err := s.GetRunLog(ctx, run.ID); err != nil {
			t.Fatalf("other backup completed log %d removed: %v", i, err)
		}
	}
}

func TestCleanupRunLogsCapsCompletedNoSnapshotRunsWithoutBackup(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "completed-nil-backup-repo")
	base := time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)

	runs := make([]*Run, 0, 23)
	for i := range 23 {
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

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, nil, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 3 {
		t.Fatalf("deleted = %d, want 3 (nil backup_id group capped at 20)", deleted)
	}
	for i, run := range runs {
		_, err := s.GetRunLog(ctx, run.ID)
		if i < 3 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old nil-backup log %d still present: %v", i, err)
		}
		if i >= 3 && err != nil {
			t.Fatalf("recent nil-backup log %d removed: %v", i, err)
		}
	}
}

func TestCleanupRunLogsForRepo(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "cleanup-repo")
	backup := createTestBackup(t, s, repo, "cleanup-backup")
	base := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)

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
		// Oldest 5 (indices 0..4) are removed; latest 20 (5..24) remain.
		if i < 5 && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old failed run %d log still present: %v", i, err)
		}
		if i >= 5 && err != nil {
			t.Fatalf("recent failed run %d log removed: %v", i, err)
		}
	}
}
