package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunCreateAdHoc(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-adhoc")

	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if run.Status != RunStatusRunning {
		t.Fatalf("Status = %q, want running", run.Status)
	}
	if run.BackupID != nil {
		t.Fatalf("BackupID = %v, want nil for an ad-hoc run", *run.BackupID)
	}
	if run.RepoID != repository.ID || run.Operation != "backup" {
		t.Fatalf("run = %+v, want repo %q operation backup", run, repository.ID)
	}
	if run.StartedAt.IsZero() || run.FinishedAt != nil {
		t.Fatalf("timestamps = %v / %v, want started and not finished", run.StartedAt, run.FinishedAt)
	}
	if run.ExitCode != nil || run.SnapshotID != "" || run.ErrorMsg != "" || run.SourceName != "" {
		t.Fatalf("unexpected initial fields: %+v", run)
	}
	if string(run.Summary) != "{}" {
		t.Fatalf("Summary = %s, want {}", run.Summary)
	}
}

func TestRunCreateSourceNameTrimmed(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-source-name")
	backup := createTestBackup(t, s, repository, "run-source-name-backup")

	run, err := s.CreateRun(ctx, CreateRunParams{
		RepoID:     repository.ID,
		BackupID:   &backup.ID,
		SourceName: "  primary-src  ",
		Operation:  "backup",
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if run.SourceName != "primary-src" {
		t.Fatalf("SourceName = %q, want %q", run.SourceName, "primary-src")
	}
	reloaded, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if reloaded.SourceName != "primary-src" {
		t.Fatalf("reloaded SourceName = %q, want %q", reloaded.SourceName, "primary-src")
	}
}

func TestRunCreateWithBackup(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-backup")
	other := createTestRepo(t, s, "run-backup-other")
	backup := createTestBackup(t, s, repository, "run-backup-backup")

	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, BackupID: &backup.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if run.BackupID == nil || *run.BackupID != backup.ID {
		t.Fatalf("BackupID = %v, want %q", run.BackupID, backup.ID)
	}

	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: other.ID, BackupID: &backup.ID, Operation: "backup"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRun(backup of other repo) error = %v, want ErrInvalid", err)
	}
	missingBackup := "missing"
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, BackupID: &missingBackup, Operation: "backup"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CreateRun(missing backup) error = %v, want ErrNotFound", err)
	}
	blankBackup := " "
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, BackupID: &blankBackup, Operation: "backup"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRun(blank backup) error = %v, want ErrInvalid", err)
	}
}

func TestRunCreateValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-validation")

	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: " ", Operation: "backup"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRun(empty repo) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: " "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRun(empty operation) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup", Status: "partial"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRun(bad status) error = %v, want ErrInvalid", err)
	}
	// Runs are born running: a terminal status would leave finished_at NULL.
	for _, status := range []RunStatus{
		RunStatusCompleted,
		RunStatusCompletedWithWarnings,
		RunStatusFailed,
		RunStatusInterrupted,
		RunStatusCanceled,
	} {
		if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup", Status: status}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("CreateRun(status %q) error = %v, want ErrInvalid", status, err)
		}
	}
	// An explicit running status is accepted.
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup", Status: RunStatusRunning})
	if err != nil {
		t.Fatalf("CreateRun(status running) error = %v", err)
	}
	if run.Status != RunStatusRunning || run.FinishedAt != nil {
		t.Fatalf("CreateRun(status running) = %+v, want running without finished_at", run)
	}
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: "missing", Operation: "backup"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRun(unknown repo) error = %v, want ErrConflict", err)
	}
}

func TestRunFinish(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	clock := frozen
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-finish")
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if !run.StartedAt.Equal(frozen) {
		t.Fatalf("StartedAt = %v, want %v", run.StartedAt, frozen)
	}
	clock = frozen.Add(5 * time.Minute)

	exitCode := 3
	summary := json.RawMessage(`{"files_new":3,"bytes_added":1024}`)
	finished, err := s.FinishRun(ctx, run.ID, FinishRunParams{
		Status:     RunStatusCompletedWithWarnings,
		ExitCode:   &exitCode,
		SnapshotID: " abc123 ",
		Summary:    summary,
		ErrorMsg:   "some source files could not be read",
	})
	if err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}
	if finished.Status != RunStatusCompletedWithWarnings {
		t.Fatalf("Status = %q, want completed_with_warnings", finished.Status)
	}
	if finished.ExitCode == nil || *finished.ExitCode != 3 {
		t.Fatalf("ExitCode = %v, want 3", finished.ExitCode)
	}
	if finished.SnapshotID != "abc123" {
		t.Fatalf("SnapshotID = %q, want abc123", finished.SnapshotID)
	}
	if finished.FinishedAt == nil || !finished.FinishedAt.Equal(clock) {
		t.Fatalf("FinishedAt = %v, want %v", finished.FinishedAt, clock)
	}
	if finished.ErrorMsg != "some source files could not be read" {
		t.Fatalf("ErrorMsg = %q", finished.ErrorMsg)
	}
	var parsed map[string]any
	if err := json.Unmarshal(finished.Summary, &parsed); err != nil {
		t.Fatalf("Summary is not JSON: %v", err)
	}
	if parsed["files_new"] != float64(3) {
		t.Fatalf("Summary = %v, want files_new 3", parsed)
	}

	// A finished run cannot be finished again.
	if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted}); !errors.Is(err, ErrConflict) {
		t.Fatalf("FinishRun(second) error = %v, want ErrConflict", err)
	}
	if _, err := s.FinishRun(ctx, "missing", FinishRunParams{Status: RunStatusCompleted}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FinishRun(missing) error = %v, want ErrNotFound", err)
	}

	// Only terminal statuses may close a run.
	second, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "check"})
	if err != nil {
		t.Fatalf("CreateRun(second) error = %v", err)
	}
	for _, status := range []RunStatus{"", RunStatusRunning, "partial"} {
		if _, err := s.FinishRun(ctx, second.ID, FinishRunParams{Status: status}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("FinishRun(status %q) error = %v, want ErrInvalid", status, err)
		}
	}
	if _, err := s.FinishRun(ctx, second.ID, FinishRunParams{Status: RunStatusCompleted, Summary: json.RawMessage(`[]`)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("FinishRun(non-object summary) error = %v, want ErrInvalid", err)
	}
	if _, err := s.FinishRun(ctx, second.ID, FinishRunParams{Status: RunStatusFailed, ErrorMsg: "boom"}); err != nil {
		t.Fatalf("FinishRun(failed) error = %v", err)
	}
}

func TestMarkInterruptedRuns(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-interrupted")

	first, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	second, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "check"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	completed, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "forget"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := s.FinishRun(ctx, completed.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	// A pre-existing error message must survive recovery.
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET error_msg = 'agent disconnected' WHERE id = ?`,
		second.ID); err != nil {
		t.Fatalf("seed error_msg error = %v", err)
	}

	running, err := s.ListRunningRuns(ctx)
	if err != nil {
		t.Fatalf("ListRunningRuns() error = %v", err)
	}
	if len(running) != 2 {
		t.Fatalf("ListRunningRuns() len = %d, want 2", len(running))
	}

	affected, err := s.MarkInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("MarkInterruptedRuns() error = %v", err)
	}
	if affected != 2 {
		t.Fatalf("MarkInterruptedRuns() affected = %d, want 2", affected)
	}

	for _, id := range []string{first.ID, second.ID} {
		run, err := s.GetRun(ctx, id)
		if err != nil {
			t.Fatalf("GetRun(%q) error = %v", id, err)
		}
		if run.Status != RunStatusInterrupted {
			t.Fatalf("run %q status = %q, want interrupted", id, run.Status)
		}
		if run.FinishedAt == nil {
			t.Fatalf("run %q has no FinishedAt", id)
		}
		if run.ErrorMsg == "" {
			t.Fatalf("run %q has no error message", id)
		}
	}
	if got, err := s.GetRun(ctx, second.ID); err != nil || got.ErrorMsg != "agent disconnected" {
		t.Fatalf("existing error_msg = %q, %v, want it preserved", got.ErrorMsg, err)
	}
	if got, err := s.GetRun(ctx, first.ID); err != nil || !strings.Contains(got.ErrorMsg, "interrupted") {
		t.Fatalf("recovered error_msg = %q, %v, want interrupted note", got.ErrorMsg, err)
	}
	if got, err := s.GetRun(ctx, completed.ID); err != nil || got.Status != RunStatusCompleted {
		t.Fatalf("completed run status = %q, %v, want untouched", got.Status, err)
	}

	// Recovery is idempotent.
	if affected, err := s.MarkInterruptedRuns(ctx); err != nil || affected != 0 {
		t.Fatalf("MarkInterruptedRuns() again = %d, %v, want 0, nil", affected, err)
	}
}

func TestRunListOrdering(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-list")
	backup := createTestBackup(t, s, repository, "run-list-backup")
	other := createTestRepo(t, s, "run-list-other")

	for i, op := range []string{"oldest", "middle", "newest"} {
		if _, err := s.CreateRun(ctx, CreateRunParams{
			RepoID:    repository.ID,
			BackupID:  &backup.ID,
			Operation: op,
			StartedAt: base.Add(time.Duration(i) * time.Hour),
		}); err != nil {
			t.Fatalf("CreateRun(%q) error = %v", op, err)
		}
	}
	if _, err := s.CreateRun(ctx, CreateRunParams{RepoID: other.ID, Operation: "unrelated"}); err != nil {
		t.Fatalf("CreateRun(unrelated) error = %v", err)
	}

	byBackup, err := s.ListRunsByBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("ListRunsByBackup() error = %v", err)
	}
	if len(byBackup) != 3 {
		t.Fatalf("ListRunsByBackup() len = %d, want 3", len(byBackup))
	}
	if byBackup[0].Operation != "newest" || byBackup[2].Operation != "oldest" {
		t.Fatalf("ListRunsByBackup() order = %q..%q, want newest..oldest", byBackup[0].Operation, byBackup[2].Operation)
	}

	byRepo, err := s.ListRunsByRepo(ctx, repository.ID)
	if err != nil {
		t.Fatalf("ListRunsByRepo() error = %v", err)
	}
	if len(byRepo) != 3 {
		t.Fatalf("ListRunsByRepo() len = %d, want 3", len(byRepo))
	}

	otherRuns, err := s.ListRunsByRepo(ctx, other.ID)
	if err != nil || len(otherRuns) != 1 || otherRuns[0].Operation != "unrelated" {
		t.Fatalf("ListRunsByRepo(other) = %+v, %v, want the unrelated run", otherRuns, err)
	}

	if _, err := s.GetRun(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun(missing) error = %v, want ErrNotFound", err)
	}
}

func TestRunStatusHelpers(t *testing.T) {
	t.Parallel()
	terminal := []RunStatus{RunStatusCompleted, RunStatusCompletedWithWarnings, RunStatusFailed, RunStatusInterrupted, RunStatusCanceled}
	for _, status := range terminal {
		if !status.valid() || !status.Terminal() {
			t.Fatalf("%q must be valid and terminal", status)
		}
	}
	if !RunStatusRunning.valid() || RunStatusRunning.Terminal() {
		t.Fatal("running must be valid and non-terminal")
	}
	if RunStatus("bogus").valid() || RunStatus("").valid() {
		t.Fatal("unknown statuses must be invalid")
	}
}

func TestRunStatusConstraintIsEnforcedBySchema(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-constraint")
	_, err := s.db.ExecContext(ctx, `INSERT INTO runs (id, repo_id, operation, status, started_at)
		VALUES ('bad', ?, 'backup', 'partial', 0)`, repository.ID)
	if err == nil {
		t.Fatal("insert with invalid status succeeded, want CHECK constraint error")
	}
	if !errors.Is(classifyError(err), ErrConflict) {
		t.Fatalf("classifyError(%v) = %v, want ErrConflict", err, classifyError(err))
	}
}

func TestListRuns(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC)
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "run-list-all")
	other := createTestRepo(t, s, "run-list-all-other")
	first := createTestBackup(t, s, repository, "run-list-all-backup")

	ids := make([]string, 0, 3)
	for i, op := range []string{"oldest", "middle", "newest"} {
		repoID := repository.ID
		var backupID *string
		if i%2 == 0 {
			backupID = &first.ID
		}
		if i == 1 {
			repoID = other.ID
		}
		run, err := s.CreateRun(ctx, CreateRunParams{
			RepoID:    repoID,
			BackupID:  backupID,
			Operation: op,
			StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("CreateRun(%q) error = %v", op, err)
		}
		ids = append(ids, run.ID)
	}
	_ = ids

	all, err := s.ListRuns(ctx, 0)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListRuns() len = %d, want 3", len(all))
	}
	if all[0].Operation != "newest" || all[2].Operation != "oldest" {
		t.Fatalf("ListRuns() order = %q..%q, want newest..oldest", all[0].Operation, all[2].Operation)
	}
	if all[1].RepoID != other.ID {
		t.Fatalf("ListRuns() mixed repositories incorrectly: %+v", all[1])
	}

	limited, err := s.ListRuns(ctx, 2)
	if err != nil {
		t.Fatalf("ListRuns(2) error = %v", err)
	}
	if len(limited) != 2 || limited[0].Operation != "newest" || limited[1].Operation != "middle" {
		t.Fatalf("ListRuns(2) = %v, want newest and middle", limited)
	}

	empty := openTestStore(t)
	none, err := empty.ListRuns(ctx, 10)
	if err != nil {
		t.Fatalf("ListRuns(empty) error = %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("ListRuns(empty) len = %d, want 0", len(none))
	}
	if DefaultRunListLimit <= 0 {
		t.Fatalf("DefaultRunListLimit = %d, want positive", DefaultRunListLimit)
	}
}

func TestCountRuns(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	emptyCounts, err := s.CountRuns(ctx)
	if err != nil {
		t.Fatalf("CountRuns(empty) error = %v", err)
	}
	if emptyCounts != (RunCounts{}) {
		t.Fatalf("CountRuns(empty) = %+v, want all zeros", emptyCounts)
	}

	repository := createTestRepo(t, s, "run-counts")
	createWithStatus := func(status RunStatus) {
		t.Helper()
		run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, Operation: "backup"})
		if err != nil {
			t.Fatalf("CreateRun() error = %v", err)
		}
		if status == RunStatusRunning {
			return
		}
		if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: status}); err != nil {
			t.Fatalf("FinishRun(%s) error = %v", status, err)
		}
	}

	createWithStatus(RunStatusRunning)
	createWithStatus(RunStatusCompleted)
	createWithStatus(RunStatusCompleted)
	createWithStatus(RunStatusCompletedWithWarnings)
	createWithStatus(RunStatusFailed)
	createWithStatus(RunStatusInterrupted)
	createWithStatus(RunStatusInterrupted)
	createWithStatus(RunStatusCanceled)

	got, err := s.CountRuns(ctx)
	if err != nil {
		t.Fatalf("CountRuns() error = %v", err)
	}
	want := RunCounts{
		Total:                 8,
		Running:               1,
		Completed:             2,
		CompletedWithWarnings: 1,
		Failed:                1,
		Interrupted:           2,
		Canceled:              1,
	}
	if got != want {
		t.Fatalf("CountRuns() = %+v, want %+v", got, want)
	}
}
