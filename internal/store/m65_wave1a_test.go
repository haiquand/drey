package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunLast24hStatsTopLevelOnly(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return now }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "stats-repo")
	backup := createTestBackup(t, s, repo, "stats-backup")
	job := createTestJob(t, s, "stats-job")

	makeRun := func(status RunStatus, started time.Time) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
			StartedAt: started,
		})
		if err != nil {
			t.Fatal(err)
		}
		if status != RunStatusRunning {
			if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: status}); err != nil {
				t.Fatal(err)
			}
		}
		return run
	}
	makeRun(RunStatusCompleted, now.Add(-time.Hour))
	makeRun(RunStatusCompletedWithWarnings, now.Add(-2*time.Hour))
	makeRun(RunStatusFailed, now.Add(-3*time.Hour))
	makeRun(RunStatusCanceled, now.Add(-4*time.Hour))
	makeRun(RunStatusRunning, now.Add(-5*time.Hour))
	makeRun(RunStatusCompleted, now.Add(-25*time.Hour)) // outside window

	completed := JobRunCompleted
	jobRun, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, StartedAt: now.Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateJobRun(ctx, jobRun.ID, UpdateJobRunParams{Status: &completed}); err != nil {
		t.Fatal(err)
	}
	failed := JobRunFailed
	failedJobRun, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, StartedAt: now.Add(-20 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishJobRun(ctx, failedJobRun.ID, FinishJobRunParams{Status: failed}); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, StartedAt: now.Add(-10 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	waitingStatus := JobRunWaitingApproval
	if _, err := s.UpdateJobRun(ctx, waiting.ID, UpdateJobRunParams{Status: &waitingStatus}); err != nil {
		t.Fatal(err)
	}

	// A child run referenced by job_step_runs must be excluded from top-level stats.
	child := makeRun(RunStatusCompleted, now.Add(-15*time.Minute))
	step, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: waiting.ID, StepID: "backup", Action: JobStepBackup,
		Status: JobStepCompleted, RunID: &child.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if step.RunID == nil || *step.RunID != child.ID {
		t.Fatalf("step run_id = %v, want %q", step.RunID, child.ID)
	}

	stats, err := s.RunLast24hStats(ctx)
	if err != nil {
		t.Fatalf("RunLast24hStats() error = %v", err)
	}
	// Top-level: 5 recent runs + 3 job runs = 8 total.
	// succeeded: 1 run + 1 job = 2; warnings: 1; failed: 1 run + 1 job = 2.
	if stats.Total != 8 || stats.Succeeded != 2 || stats.Warnings != 1 || stats.Failed != 2 {
		t.Fatalf("stats = %+v, want total=8 succeeded=2 warnings=1 failed=2", stats)
	}
}

func TestActivityRunsTopLevelMergeAndFilters(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return now }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "activity-repo")
	backup := createTestBackup(t, s, repo, "Nightly Backup")
	job := createTestJob(t, s, "Nightly Job")

	backupRun, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: now.Add(-4 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, backupRun.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRunLog(ctx, backupRun.ID, "backup log"); err != nil {
		t.Fatal(err)
	}
	checkRun, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, Operation: "check", StartedAt: now.Add(-3 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, checkRun.ID, FinishRunParams{Status: RunStatusFailed, ErrorMsg: "check failed"}); err != nil {
		t.Fatal(err)
	}
	restoreRun, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, Operation: "restore", StartedAt: now.Add(-2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	jobRun, err := s.CreateJobRun(ctx, CreateJobRunParams{
		JobID: &job.ID, Trigger: JobTriggerManual, StartedAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting := JobRunWaitingApproval
	if _, err := s.UpdateJobRun(ctx, jobRun.ID, UpdateJobRunParams{Status: &waiting}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		id, action string
		status     JobStepStatus
	}{
		{"backup", string(JobStepBackup), JobStepCompleted},
		{"approval", string(JobStepApproval), JobStepWaitingApproval},
		{"check", string(JobStepCheck), JobStepPending},
	} {
		if _, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
			JobRunID: jobRun.ID, StepID: step.id, Action: JobStepAction(step.action), Status: step.status,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Child run linked to the job step must be excluded from the top level.
	childRun, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: now.Add(-30 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	step, err := s.GetJobStepRunByStep(ctx, jobRun.ID, "backup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateJobStepRun(ctx, step.ID, UpdateJobStepRunParams{RunID: &childRun.ID}); err != nil {
		t.Fatal(err)
	}

	items, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{})
	if err != nil {
		t.Fatalf("ListActivityRuns() error = %v", err)
	}
	if total != 4 || len(items) != 4 {
		t.Fatalf("all activity total=%d len=%d, want 4 top-level rows: %+v", total, len(items), items)
	}
	if items[0].ID != jobRun.ID || items[1].ID != restoreRun.ID || items[2].ID != checkRun.ID || items[3].ID != backupRun.ID {
		t.Fatalf("activity order = %+v, want started_at DESC", items)
	}
	jobItem := items[0]
	if jobItem.Kind != "job" || jobItem.RunNumber == nil || *jobItem.RunNumber != 1 ||
		jobItem.StepsCount != 3 || strings.Join(jobItem.StepOperations, ",") != "backup,approval,check" ||
		jobItem.JobID == nil || *jobItem.JobID != job.ID || jobItem.TargetName != "Nightly Job" {
		t.Fatalf("job item = %+v, want step summary and run_number", jobItem)
	}
	backupItem := items[3]
	if backupItem.Kind != "backup" || backupItem.TargetType != "backup" ||
		backupItem.TargetID != backup.ID || backupItem.TargetName != "Nightly Backup" ||
		!backupItem.HasLog || backupItem.BackupID == nil || *backupItem.BackupID != backup.ID {
		t.Fatalf("backup item = %+v", backupItem)
	}
	checkItem := items[2]
	if checkItem.Kind != "check" || checkItem.TargetType != "repository" ||
		checkItem.TargetName != "activity-repo" || checkItem.HasLog {
		t.Fatalf("check item = %+v", checkItem)
	}

	// Kind filters: backups includes backup+restore, maintenance includes check.
	backups, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Kind: ActivityKindBackups})
	if err != nil || total != 2 || len(backups) != 2 {
		t.Fatalf("backups filter = %+v total=%d err=%v", backups, total, err)
	}
	maint, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Kind: ActivityKindMaintenance})
	if err != nil || total != 1 || len(maint) != 1 || maint[0].Kind != "check" {
		t.Fatalf("maintenance filter = %+v total=%d err=%v", maint, total, err)
	}
	// running filter includes waiting_approval.
	running, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Status: ActivityStatusRunning})
	if err != nil || total != 2 || len(running) != 2 {
		t.Fatalf("running filter = %+v total=%d err=%v", running, total, err)
	}
	// warnings/failed filters.
	failed, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Status: ActivityStatusFailed})
	if err != nil || total != 1 || len(failed) != 1 || failed[0].ID != checkRun.ID {
		t.Fatalf("failed filter = %+v total=%d err=%v", failed, total, err)
	}
	// Case-insensitive q search by target name.
	searched, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Query: "nightly b"})
	if err != nil || total != 1 || len(searched) != 1 || searched[0].ID != backupRun.ID {
		t.Fatalf("q filter = %+v total=%d err=%v", searched, total, err)
	}
	// Pagination + total.
	page2, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Page: 2, PageSize: 2})
	if err != nil || total != 4 || len(page2) != 2 || page2[0].ID != checkRun.ID {
		t.Fatalf("page 2 = %+v total=%d err=%v", page2, total, err)
	}
	if _, _, err := s.ListActivityRuns(ctx, ActivityRunFilter{Kind: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid kind error = %v, want ErrInvalid", err)
	}
}

func TestRunParentJobRun(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "parent-repo")
	backup := createTestBackup(t, s, repo, "parent-backup")
	job := createTestJob(t, s, "parent-job")

	jobRun, err := s.CreateJobRun(ctx, CreateJobRunParams{JobID: &job.ID, Trigger: JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
	})
	if err != nil {
		t.Fatal(err)
	}
	if parent, err := s.GetRunParentJobRun(ctx, run.ID); err != nil || parent != nil {
		t.Fatalf("parent before link = %+v, %v; want nil", parent, err)
	}
	if _, err := s.CreateJobStepRun(ctx, CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: JobStepBackup,
		Status: JobStepRunning, RunID: &run.ID,
	}); err != nil {
		t.Fatal(err)
	}
	parent, err := s.GetRunParentJobRun(ctx, run.ID)
	if err != nil || parent == nil {
		t.Fatalf("GetRunParentJobRun() = %+v, %v", parent, err)
	}
	if parent.JobID == nil || *parent.JobID != job.ID || parent.JobName != "parent-job" ||
		parent.JobRunID != jobRun.ID || parent.RunNumber != 1 {
		t.Fatalf("parent = %+v", parent)
	}
	batch, err := s.ListRunParentJobRuns(ctx, []string{run.ID, "missing"})
	if err != nil || len(batch) != 1 || batch[run.ID].JobRunID != jobRun.ID {
		t.Fatalf("batch parent = %+v, %v", batch, err)
	}
}

func TestAgentBoundResourcesAndTransactionalDelete(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "bound-repo")
	agent, _, err := s.CreateAgent(ctx, CreateAgentParams{Name: "bound-agent"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.CreateSource(ctx, CreateSourceParams{
		Name: "bound-source", Paths: []string{"/data/a", "/data/b", "/data/c"},
		AgentID: agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name: "bound-backup", RepoID: repo.ID, SourceID: source.ID,
		AgentID: agent.ID, Sources: []string{"/data/a", "/data/b", "/data/c"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sources, backups, err := s.GetAgentBoundResources(ctx, agent.ID)
	if err != nil {
		t.Fatalf("GetAgentBoundResources() error = %v", err)
	}
	if len(sources) != 1 || sources[0].ID != source.ID || sources[0].Name != "bound-source" || sources[0].PathCount != 3 {
		t.Fatalf("bound sources = %+v", sources)
	}
	if len(backups) != 1 || backups[0].ID != backup.ID || backups[0].Name != "bound-backup" ||
		backups[0].LastStatus != BackupLastRunNever {
		t.Fatalf("bound backups = %+v", backups)
	}
	err = s.DeleteAgent(ctx, agent.ID)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteAgent(bound) error = %v, want ErrConflict", err)
	}
	if !strings.Contains(err.Error(), "bound-source") || !strings.Contains(err.Error(), "bound-backup") {
		t.Fatalf("conflict error = %q, want referenced source and backup names", err.Error())
	}
	if _, err := s.GetAgentByID(ctx, agent.ID); err != nil {
		t.Fatalf("agent missing after conflict: %v", err)
	}
}

func TestCleanupRunLogsNonSnapshotMaxAgeFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return now }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "max-age-repo")
	backup := createTestBackup(t, s, repo, "max-age-backup")

	makeRun := func(operation string, started time.Time, snapshot string, status RunStatus) *Run {
		t.Helper()
		var backupID *string
		if operation == "backup" {
			backupID = &backup.ID
		}
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: backupID, Operation: operation, StartedAt: started,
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
	oldTime := now.Add(-31 * 24 * time.Hour)
	recentTime := now.Add(-time.Hour)
	oldFailed := makeRun("backup", oldTime, "", RunStatusFailed)
	oldCheck := makeRun("check", oldTime.Add(time.Minute), "", RunStatusCompleted)
	oldForget := makeRun("forget", oldTime.Add(2*time.Minute), "", RunStatusFailed)
	oldRestore := makeRun("restore", oldTime.Add(3*time.Minute), "", RunStatusCompleted)
	recentCheck := makeRun("check", recentTime, "", RunStatusCompleted)
	oldSnapshot := makeRun("backup", oldTime.Add(4*time.Minute), "snap-old", RunStatusCompleted)
	// Age log timestamps for old runs; recentCheck keeps its recent timestamp.
	oldStamp := formatTextTimestamp(oldTime.Add(5 * time.Minute))
	oldMillis := oldTime.Add(5 * time.Minute).UnixMilli()
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ? WHERE id IN (?, ?, ?, ?, ?)`,
		oldMillis, oldFailed.ID, oldCheck.ID, oldForget.ID, oldRestore.ID, oldSnapshot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE run_logs SET created_at = ? WHERE run_id IN (?, ?, ?, ?, ?)`,
		oldStamp, oldFailed.ID, oldCheck.ID, oldForget.ID, oldRestore.ID, oldSnapshot.ID); err != nil {
		t.Fatal(err)
	}

	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, []string{"snap-live"}, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() error = %v", err)
	}
	if deleted != 5 {
		t.Fatalf("deleted = %d, want 5 (4 old non-snapshot + 1 dead snapshot)", deleted)
	}
	for name, run := range map[string]*Run{
		"failed": oldFailed, "check": oldCheck, "forget": oldForget, "restore": oldRestore, "dead snapshot": oldSnapshot,
	} {
		if _, err := s.GetRunLog(ctx, run.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old %s log still present: %v", name, err)
		}
	}
	if _, err := s.GetRunLog(ctx, recentCheck.ID); err != nil {
		t.Fatalf("recent check log removed: %v", err)
	}
}

func TestCleanupRunLogsRestoreWithSnapshotUsesThirtyDayFallback(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()
	repo := createTestRepo(t, s, "restore-snapshot-max-age-repo")
	backup := createTestBackup(t, s, repo, "restore-snapshot-max-age-backup")

	makeRun := func(operation string, backupID *string, status RunStatus, snapshot string, started time.Time) *Run {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID: repo.ID, BackupID: backupID, Operation: operation, StartedAt: started,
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
	oldTime := clock.Add(-29 * 24 * time.Hour)
	restoreLive := makeRun("restore", nil, RunStatusCompleted, "snap-live", oldTime)
	restoreDead := makeRun("restore", nil, RunStatusCompleted, "snap-dead", oldTime.Add(time.Minute))
	failedBackup := makeRun("backup", &backup.ID, RunStatusFailed, "snap-dead", oldTime.Add(2*time.Minute))

	oldMillis := oldTime.Add(5 * time.Minute).UnixMilli()
	oldStamp := formatTextTimestamp(oldTime.Add(5 * time.Minute))
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET finished_at = ? WHERE id IN (?, ?, ?)`,
		oldMillis, restoreLive.ID, restoreDead.ID, failedBackup.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE run_logs SET created_at = ? WHERE run_id IN (?, ?, ?)`,
		oldStamp, restoreLive.ID, restoreDead.ID, failedBackup.ID); err != nil {
		t.Fatal(err)
	}

	// Before 30 days: restore logs with live and dead snapshot IDs are retained,
	// and the failed backup with a snapshot_id is kept by no-snapshot retention.
	deleted, err := s.CleanupRunLogsForRepo(ctx, repo.ID, []string{"snap-live"}, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() before 30d error = %v", err)
	}
	if deleted != 0 {
		t.Fatalf("deleted before 30d = %d, want 0", deleted)
	}
	for name, run := range map[string]*Run{
		"restore live": restoreLive, "restore dead": restoreDead, "failed backup": failedBackup,
	} {
		if _, err := s.GetRunLog(ctx, run.ID); err != nil {
			t.Fatalf("%s log removed before 30 days: %v", name, err)
		}
	}

	// After 30 days: all non-snapshot-producing logs fall back to 30-day cleanup.
	clock = clock.Add(2 * 24 * time.Hour)
	deleted, err = s.CleanupRunLogsForRepo(ctx, repo.ID, []string{"snap-live"}, DefaultNoSnapshotRunLogRetention)
	if err != nil {
		t.Fatalf("CleanupRunLogsForRepo() after 30d error = %v", err)
	}
	if deleted != 3 {
		t.Fatalf("deleted after 30d = %d, want 3", deleted)
	}
	for name, run := range map[string]*Run{
		"restore live": restoreLive, "restore dead": restoreDead, "failed backup": failedBackup,
	} {
		if _, err := s.GetRunLog(ctx, run.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s log still present after 30 days: %v", name, err)
		}
	}
}

func TestActivityMaintenanceIncludesUnlock(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "unlock-activity-repo")
	unlockRun, err := s.CreateRun(ctx, CreateRunParams{
		RepoID: repo.ID, Operation: "unlock",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, unlockRun.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRunLog(ctx, unlockRun.ID, "restic unlock completed"); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.ListActivityRuns(ctx, ActivityRunFilter{Kind: ActivityKindMaintenance})
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("maintenance activity = %+v, total=%d, err=%v", items, total, err)
	}
	if items[0].ID != unlockRun.ID || items[0].Operation != "unlock" || items[0].Kind != "unlock" || !items[0].HasLog {
		t.Fatalf("unlock activity item = %+v", items[0])
	}
}
